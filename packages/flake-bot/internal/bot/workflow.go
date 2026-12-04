// Package bot is the flake-bot: Temporal workflows that keep dev current
// with `nix flake update` (FlakeLockUpdate) and publish each dev commit's builds
// for hosts to pull (DevBuild), with the activities they run on wabbajack.
package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// TaskQueue is the worker's task queue, in Temporal namespace flake-bot.
const TaskQueue = "flake-bot"

// Schedule IDs; their runs get workflow IDs starting with them.
const (
	FlakeLockScheduleID = "flake-lock-update"
	DevScheduleID       = "dev-build"
)

// Error types of failed runs.
const (
	ErrTypeBuildFailed = "BuildFailed"
	ErrTypeConflict    = "PatchConflict"
)

// Short steps: git and S3. Retried a few times over a few minutes.
var stepOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 15 * time.Minute,
	RetryPolicy: &temporal.RetryPolicy{InitialInterval: 30 * time.Second, BackoffCoefficient: 2,
		MaximumInterval: 5 * time.Minute, MaximumAttempts: 5},
}

// Long steps: flake update, builds and celler pushes, which heartbeat. A
// rebuild of everything after a nixpkgs bump takes hours on wabbajack.
var buildOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 10 * time.Hour,
	HeartbeatTimeout:    10 * time.Minute,
	RetryPolicy: &temporal.RetryPolicy{InitialInterval: time.Minute, BackoffCoefficient: 2,
		MaximumInterval: 15 * time.Minute, MaximumAttempts: 3,
		NonRetryableErrorTypes: []string{"WorktreeMoved"}},
}

// Fix attempts: the fixer may rebuild as much as a full build to check its
// fix, so it gets the builds' 10 hours (the VM stops itself then); the
// heartbeat, sent while the worker waits, catches a worker that died. A
// failed unit is a result, not an error; a retry is only for the worker's
// own steps.
var fixOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 11 * time.Hour,
	HeartbeatTimeout:    10 * time.Minute,
	RetryPolicy: &temporal.RetryPolicy{InitialInterval: time.Minute, MaximumAttempts: 2,
		NonRetryableErrorTypes: []string{ErrTypeBudget, ErrTypeFixerUnavailable}},
}

// ErrTypeFixFailed is the error type of a run whose fixer attempts did not
// make it build.
const ErrTypeFixFailed = "FixFailed"

// UpdateResult is what an FlakeLockUpdate did, shown in the Temporal UI.
type UpdateResult struct {
	Prepare PrepareResult
	// Build is the newest build: of Prepare.Head, or of the last fix.
	Build *BuildResult `json:",omitempty"`
	Fixes []FixResult  `json:",omitempty"`
	Land  *LandResult  `json:",omitempty"`
	// PR is the pull request for an update with commits besides the lock
	// update.
	PR *PRResult `json:",omitempty"`
	// Issues are the escalations this run opened or updated; Closed how many
	// open ones it closed because an update got through.
	Issues []IssueRef `json:",omitempty"`
	Closed int        `json:",omitempty"`
}

// FlakeLockUpdate rebuilds flake-update (dev + a fresh lock update + the carried
// patches; a branch on the worker's host only), builds every target and
// pushes what built to celler. When everything built and dev would get only
// the lock update, it fast-forwards dev on GitHub; with any other commit on
// top (the fixer's, or patches carried from an earlier run) it opens or
// updates a pull request into dev instead, and the user decides. A failed
// run pushes nothing to GitHub.
//
// When the update does not build, or a carried patch no longer applies, the
// fixer gets up to MaxFixAttempts tries, each followed by a full build. A
// fix that builds moves flake-update. A break the fixer may not fix (its
// rules, in RenderTask) is escalated as a GitHub issue: the fixes it did make
// are carried on flake-update, nothing lands, and the run ends; it is not a
// failure of the bot. When every try fails without that, the run fails and
// flake-update stays as PrepareUpdate left it.
func FlakeLockUpdate(ctx workflow.Context) (UpdateResult, error) {
	step := workflow.WithActivityOptions(ctx, stepOptions)
	long := workflow.WithActivityOptions(ctx, buildOptions)
	fixCtx := workflow.WithActivityOptions(ctx, fixOptions)
	var a *Activities
	var res UpdateResult
	var firstBuild *BuildResult

	if err := workflow.ExecuteActivity(long, a.PrepareUpdate).Get(ctx, &res.Prepare); err != nil {
		return res, err
	}
	p := res.Prepare
	if p.Conflict == "" && p.Head == p.Base {
		// Nothing new: no input moved and dev has every patch.
		return res, nil
	}

	head := p.Head
	var problem Problem
	if p.Conflict != "" {
		problem = Problem{Conflict: p.Conflict, Unapplied: p.Unapplied}
	} else {
		b, err := buildAndPush(ctx, long, UpdateWorktree, head)
		if err != nil {
			return res, err
		}
		res.Build = &b
		if b.OK() {
			return finish(ctx, step, res, nil, p.Base, head)
		}
		firstBuild = &b
		problem = Problem{Build: &b}
	}

	for attempt := 1; attempt <= MaxFixAttempts; attempt++ {
		var fr FixResult
		err := workflow.ExecuteActivity(fixCtx, a.Fix, FixRequest{
			Attempt: attempt, Base: p.Base, Rev: head, Inputs: p.Inputs, Problem: problem,
		}).Get(ctx, &fr)
		var ae *temporal.ApplicationError
		if errors.As(err, &ae) && (ae.Type() == ErrTypeBudget || ae.Type() == ErrTypeFixerUnavailable) {
			return res, temporal.NewNonRetryableApplicationError(ae.Error(), ae.Type(), nil, res)
		}
		if err != nil {
			return res, err
		}
		res.Fixes = append(res.Fixes, fr)
		if fr.Disabled {
			return res, unfixed(res, problem)
		}
		if len(fr.Escalations) > 0 {
			return escalate(ctx, step, res, fr)
		}
		if fr.Head == head {
			break // no commit: the fixer found nothing it trusts
		}
		head = fr.Head
		b, err := buildAndPush(ctx, long, FixWorktree, head)
		if err != nil {
			return res, err
		}
		res.Build = &b
		if b.OK() {
			if err := workflow.ExecuteActivity(step, a.SetBranch, head).Get(ctx, nil); err != nil {
				return res, err
			}
			return finish(ctx, step, res, firstBuild, p.Base, head)
		}
		problem = Problem{Build: &b}
	}
	return res, temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("the fixer did not make it build after %d attempts: %s", len(res.Fixes), describe(problem)),
		ErrTypeFixFailed, nil, res)
}

// escalate hands the user what the fixer may not fix: the allowed fixes made
// so far are carried on flake-update for the next run, and an issue per
// escalation is opened or updated.
func escalate(ctx, step workflow.Context, res UpdateResult, last FixResult) (UpdateResult, error) {
	var a *Activities
	p := res.Prepare
	if last.Head != p.Head {
		if err := workflow.ExecuteActivity(step, a.SetBranch, last.Head).Get(ctx, nil); err != nil {
			return res, err
		}
	}
	var allowed []Commit
	for _, f := range res.Fixes {
		allowed = append(allowed, f.Commits...)
	}
	var refs []IssueRef
	if err := workflow.ExecuteActivity(step, a.Escalate, EscalateRequest{
		Base: p.Base, Head: last.Head, Inputs: p.Inputs, Escalations: last.Escalations, Allowed: allowed,
	}).Get(ctx, &refs); err != nil {
		return res, err
	}
	res.Issues = refs
	return res, nil
}

// closeEscalations closes the open escalation issues once an update gets
// through. A failure to do so does not fail the run: the update did land.
func closeEscalations(ctx, step workflow.Context, res UpdateResult, comment string) UpdateResult {
	var a *Activities
	var n int
	if err := workflow.ExecuteActivity(step, a.CloseEscalations, comment).Get(ctx, &n); err != nil {
		workflow.GetLogger(ctx).Warn("Closing escalation issues", "error", err)
	}
	res.Closed = n
	return res
}

func buildAndPush(ctx, long workflow.Context, worktree, rev string) (BuildResult, error) {
	var a *Activities
	var b BuildResult
	if err := workflow.ExecuteActivity(long, a.Build, BuildRequest{Worktree: worktree, Rev: rev}).Get(ctx, &b); err != nil {
		return b, err
	}
	err := workflow.ExecuteActivity(long, a.PushCeller, b.Built()).Get(ctx, nil)
	return b, err
}

// finish deals with a head that built. Only the lock update lands on its
// own; anything else (the fixer's commits, patches carried from an earlier
// run) goes up as a pull request for the user to merge or close.
func finish(ctx, step workflow.Context, res UpdateResult, firstBuild *BuildResult, base, head string) (UpdateResult, error) {
	var a *Activities
	var review Review
	if err := workflow.ExecuteActivity(step, a.MakeReview, ReviewRequest{Base: base, Head: head}).Get(ctx, &review); err != nil {
		return res, err
	}
	if len(review.Commits) == 0 {
		res, err := land(ctx, step, res, base, head)
		if err == nil && res.Land != nil && res.Land.Landed {
			res = closeEscalations(ctx, step, res, fmt.Sprintf("An update landed on `dev` at %s, so this is resolved.", short(head)))
		}
		return res, err
	}
	var pr PRResult
	if err := workflow.ExecuteActivity(step, a.PublishPR, PRRequest{
		Base: base, Head: head, Inputs: res.Prepare.Inputs, Review: review,
		FirstBuild: firstBuild, Fixes: res.Fixes,
	}).Get(ctx, &pr); err != nil {
		return res, err
	}
	res.PR = &pr
	return closeEscalations(ctx, step, res, fmt.Sprintf("The update builds now and is up for review in #%d.", pr.Number)), nil
}

func land(ctx, step workflow.Context, res UpdateResult, base, head string) (UpdateResult, error) {
	var a *Activities
	var l LandResult
	if err := workflow.ExecuteActivity(step, a.Land, LandRequest{Base: base, Head: head}).Get(ctx, &l); err != nil {
		return res, err
	}
	res.Land = &l
	return res, nil
}

// unfixed is the error of a run without a fixer.
func unfixed(res UpdateResult, p Problem) error {
	if p.Build == nil {
		return temporal.NewNonRetryableApplicationError(p.Conflict, ErrTypeConflict, nil, res)
	}
	return temporal.NewNonRetryableApplicationError(failedSummary(*p.Build), ErrTypeBuildFailed, nil, res)
}

func describe(p Problem) string {
	if p.Build != nil {
		return failedSummary(*p.Build)
	}
	return p.Conflict
}

// DevResultSummary is what a DevBuild did.
type DevBuildResult struct {
	Dev DevResult
	// Skipped is set when the manifest already covers Dev.Rev.
	Skipped  bool
	Build    *BuildResult `json:",omitempty"`
	Manifest *Manifest    `json:",omitempty"`
}

// DevBuild builds origin/dev's head, if the manifest does not already cover
// it, pushes what built to celler and publishes it in the manifest. Hosts
// that failed keep their previous entry; the run then fails, so the failure
// shows.
func DevBuild(ctx workflow.Context) (DevBuildResult, error) {
	step := workflow.WithActivityOptions(ctx, stepOptions)
	long := workflow.WithActivityOptions(ctx, buildOptions)
	var a *Activities
	var res DevBuildResult

	if err := workflow.ExecuteActivity(step, a.PrepareDev).Get(ctx, &res.Dev); err != nil {
		return res, err
	}
	var m Manifest
	if err := workflow.ExecuteActivity(step, a.ReadManifest).Get(ctx, &m); err != nil {
		return res, err
	}
	if m.Commit == res.Dev.Rev {
		res.Skipped = true
		return res, nil
	}
	var b BuildResult
	if err := workflow.ExecuteActivity(long, a.Build, BuildRequest{Worktree: DevWorktree, Rev: res.Dev.Rev}).Get(ctx, &b); err != nil {
		return res, err
	}
	res.Build = &b
	if err := workflow.ExecuteActivity(long, a.PushCeller, b.Built()).Get(ctx, nil); err != nil {
		return res, err
	}
	if err := workflow.ExecuteActivity(step, a.Publish, PublishRequest{Dev: res.Dev, Build: b}).Get(ctx, &m); err != nil {
		return res, err
	}
	res.Manifest = &m
	if !b.OK() {
		return res, temporal.NewNonRetryableApplicationError(failedSummary(b), ErrTypeBuildFailed, nil, res)
	}
	return res, nil
}

func failedSummary(b BuildResult) string {
	var names []string
	for _, t := range b.Failed() {
		names = append(names, fmt.Sprintf("%s %s", t.Kind, t.Name))
	}
	return fmt.Sprintf("%d of %d targets failed at %s: %s", len(names), len(b.Targets), short(b.Rev), strings.Join(names, ", "))
}

// EnsureSchedules creates the Schedules if they do not exist: WowAddonUpdate
// daily at 09:00 UTC, FlakeLockUpdate daily at 10:00 UTC, DevBuild every 15
// minutes. Existing ones are left as they are. Each one's Note says what it
// does, for the Temporal UI. The worker calls it at start.
func EnsureSchedules(ctx context.Context, c client.ScheduleClient) error {
	if err := deleteRenamedSchedules(ctx, c); err != nil {
		return err
	}
	for _, s := range []client.ScheduleOptions{
		{
			ID:   WowAddonScheduleID,
			Note: "Daily 09:00 UTC: re-pin outdated WoW Forever addons (update-wow-addons), build everything, land on dev.",
			Spec: client.ScheduleSpec{
				Calendars:    []client.ScheduleCalendarSpec{{Hour: []client.ScheduleRange{{Start: 9}}}},
				TimeZoneName: "UTC",
			},
			Action: &client.ScheduleWorkflowAction{ID: WowAddonScheduleID, Workflow: WowAddonUpdate,
				TaskQueue: TaskQueue, WorkflowExecutionTimeout: 20 * time.Hour},
		},
		{
			ID:   FlakeLockScheduleID,
			Note: "Daily 10:00 UTC: nix flake update on dev, build everything, land on dev (or open a PR with fixes); the fixer runs if it does not build.",
			Spec: client.ScheduleSpec{
				Calendars:    []client.ScheduleCalendarSpec{{Hour: []client.ScheduleRange{{Start: 10}}}},
				TimeZoneName: "UTC",
			},
			Action: &client.ScheduleWorkflowAction{ID: FlakeLockScheduleID, Workflow: FlakeLockUpdate,
				TaskQueue: TaskQueue, WorkflowExecutionTimeout: 20 * time.Hour},
		},
		{
			ID:   DevScheduleID,
			Note: "Every 15 minutes: build dev's head, push it to celler and publish it in manifest.json for hosts to pull.",
			Spec: client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: 15 * time.Minute}}},
			Action: &client.ScheduleWorkflowAction{ID: DevScheduleID, Workflow: DevBuild,
				TaskQueue: TaskQueue, WorkflowExecutionTimeout: 20 * time.Hour},
		},
	} {
		s.Overlap = enumspb.SCHEDULE_OVERLAP_POLICY_SKIP
		if _, err := c.Create(ctx, s); err != nil && !errors.Is(err, temporal.ErrScheduleAlreadyRunning) {
			return fmt.Errorf("schedule %s: %w", s.ID, err)
		}
	}
	return nil
}

// deleteRenamedSchedules deletes the Schedules under their old names
// (flake-bot-updaters, flake-bot-update, flake-bot-dev), which would otherwise
// keep starting the old workflow types beside the renamed ones.
func deleteRenamedSchedules(ctx context.Context, c client.ScheduleClient) error {
	for _, id := range []string{"flake-bot-updaters", "flake-bot-update", "flake-bot-dev"} {
		err := c.GetHandle(ctx, id).Delete(ctx)
		var nf *serviceerror.NotFound
		if err != nil && !errors.As(err, &nf) {
			return fmt.Errorf("delete schedule %s: %w", id, err)
		}
	}
	return nil
}

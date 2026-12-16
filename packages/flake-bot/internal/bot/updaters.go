package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// Updaters are flake apps named update-<something>: programs that keep pins
// in the repo current themselves, such as modules/desktop/wow/addons.json.
// WowAddonUpdate runs every one on dev daily and lands what they changed. The bot
// knows nothing about what they update; an updater's contract is:
//
//   - it runs with the repo's top as its working directory and edits files;
//   - it prints the commit subject on its first line, then the body;
//   - it exits 0 (done), 1 (done, but something has been stuck long enough
//     to need a person, e.g. a pin that failed to update for a week; the
//     updater decides when) or anything else (failed: nothing of its changes
//     is kept). It keeps its own record of what fails; a failure that has not
//     been going on long enough is exit 0.
const UpdaterPrefix = "update-"

// WowAddonScheduleID is WowAddonUpdate's Schedule, daily at 09:00 UTC.
const WowAddonScheduleID = "wow-addon-update"

// UpdaterWorktree is where the updaters run and their commits are built.
const UpdaterWorktree = "updaters"

// UpdaterTrailer marks the commits WowAddonUpdate makes for an updater.
const UpdaterTrailer = "Flake-Bot: updater"

// Error types of failed WowAddonUpdate runs.
const (
	ErrTypeStuck    = "UpdaterStuck"
	ErrTypeDevMoved = "DevMoved"
)

// updaterOptions: an updater downloads and checks what it pins, minutes at
// most; it heartbeats while it runs.
var updaterOptions = workflow.ActivityOptions{
	StartToCloseTimeout: time.Hour,
	HeartbeatTimeout:    10 * time.Minute,
	RetryPolicy: &temporal.RetryPolicy{InitialInterval: time.Minute, BackoffCoefficient: 2,
		MaximumInterval: 10 * time.Minute, MaximumAttempts: 3,
		NonRetryableErrorTypes: []string{"WorktreeMoved"}},
}

// UpdatersPrep is origin/dev in the updaters worktree and the updaters its
// flake has.
type UpdatersPrep struct {
	Base string
	Apps []string
}

// PrepareUpdaters checks out origin/dev in the updaters worktree and lists
// its updater apps.
func (a *Activities) PrepareUpdaters(ctx context.Context) (UpdatersPrep, error) {
	g := a.Git
	if err := g.Fetch(ctx); err != nil {
		return UpdatersPrep{}, err
	}
	base, err := g.RevParse(ctx, "", "refs/remotes/origin/"+DevBranch)
	if err != nil || base == "" {
		return UpdatersPrep{}, fmt.Errorf("origin/%s: %v", DevBranch, err)
	}
	wt, err := g.Checkout(ctx, UpdaterWorktree, base, "")
	if err != nil {
		return UpdatersPrep{}, err
	}
	apps, err := a.Nix.Updaters(ctx, wt)
	if err != nil {
		return UpdatersPrep{}, err
	}
	return UpdatersPrep{Base: base, Apps: apps}, nil
}

// Updaters lists the flake's apps for n.System named UpdaterPrefix*.
func (n *Nix) Updaters(ctx context.Context, dir string) ([]string, error) {
	out, err := n.nix(ctx, dir, "eval", "--json", ".#apps", "--apply",
		fmt.Sprintf("a: builtins.attrNames (a.%q or {})", n.System))
	if err != nil {
		if strings.Contains(err.Error(), "does not provide attribute") {
			return nil, nil // a flake without apps has no updaters
		}
		return nil, fmt.Errorf("list apps: %w", err)
	}
	var names []string
	if err := json.Unmarshal(out, &names); err != nil {
		return nil, fmt.Errorf("list apps: %w", err)
	}
	var res []string
	for _, name := range names {
		if strings.HasPrefix(name, UpdaterPrefix) {
			res = append(res, name)
		}
	}
	return res, nil
}

// UpdaterRequest runs App in the updaters worktree, which must be at Rev.
type UpdaterRequest struct {
	App string
	Rev string
}

// UpdaterResult is what one updater did.
type UpdaterResult struct {
	App string
	// Commit is the commit made of its changes, "" if it changed nothing.
	Commit string `json:",omitempty"`
	// Stuck: it exited 1, something needs a person.
	Stuck bool `json:",omitempty"`
	// Output is its stdout: the commit message it asked for.
	Output  string `json:",omitempty"`
	LogFile string `json:",omitempty"`
}

// RunUpdater runs one updater and commits what it changed.
func (a *Activities) RunUpdater(ctx context.Context, req UpdaterRequest) (UpdaterResult, error) {
	g := a.Git
	res := UpdaterResult{App: req.App}
	wt := g.Worktree(UpdaterWorktree)
	head, err := g.RevParse(ctx, wt, "HEAD")
	if err != nil {
		return res, err
	}
	if head != req.Rev {
		return res, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("worktree %s is at %s, not %s", UpdaterWorktree, short(head), short(req.Rev)), "WorktreeMoved", nil)
	}
	// What a failed attempt left behind.
	if _, err := g.git(ctx, wt, "reset", "--quiet", "--hard", req.Rev); err != nil {
		return res, err
	}
	if _, err := g.git(ctx, wt, "clean", "--quiet", "-fdx"); err != nil {
		return res, err
	}

	if err := os.MkdirAll(a.Nix.LogDir, 0o755); err != nil {
		return res, err
	}
	res.LogFile = filepath.Join(a.Nix.LogDir, fmt.Sprintf("%s-%s.log", req.App, short(req.Rev)))
	f, err := os.Create(res.LogFile)
	if err != nil {
		return res, err
	}
	env := a.Nix.Env
	if a.Nix.GitHub != nil {
		// For updaters that ask GitHub's API: its unauthenticated limit is
		// shared by everything behind the router's NAT64 address.
		tok, err := a.Nix.GitHub.Token(ctx)
		if err != nil {
			f.Close()
			return res, err
		}
		env = append(append([]string{}, env...), "GITHUB_TOKEN="+tok)
	}
	stop := heartbeatEvery(ctx, time.Minute)
	out, runErr := a.Nix.Run.Run(ctx, Cmd{Dir: wt, Name: a.Nix.Bin, Args: []string{"run", ".#" + req.App}, Env: env, Stderr: f})
	stop()
	f.Close()
	res.Output = strings.TrimSpace(string(out))
	if runErr != nil {
		if exitCode(runErr) != 1 {
			return res, runErr
		}
		res.Stuck = true
	}

	status, err := g.git(ctx, wt, "status", "--porcelain")
	if err != nil {
		return res, err
	}
	if status == "" {
		return res, nil
	}
	if _, err := g.git(ctx, wt, "add", "--all"); err != nil {
		return res, err
	}
	if _, err := g.git(ctx, wt, "commit", "--quiet", "-m", UpdaterCommitMessage(req.App, res.Output)); err != nil {
		return res, err
	}
	if res.Commit, err = g.RevParse(ctx, wt, "HEAD"); err != nil {
		return res, err
	}
	return res, nil
}

// exitCode is the exit status of a command that ran and failed, or -1.
func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	var ec interface{ ExitCode() int }
	if errors.As(err, &ec) {
		return ec.ExitCode()
	}
	return -1
}

// UpdaterCommitMessage is the commit for an updater's changes, in the repo's
// commit shape (AGENTS.md, "Commit messages"): its first output line as the
// subject, the rest as the body.
func UpdaterCommitMessage(app, output string) string {
	subject, body, _ := strings.Cut(strings.TrimSpace(output), "\n")
	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = "Update from " + app
	}
	if len(subject) > 200 {
		subject = subject[:197] + "..."
	}
	return subject + "\n\nHuman Text:\nNone\n\nLLM Text:\n" + strings.TrimSpace(body) + "\n\n" + UpdaterTrailer + "\n"
}

// WowAddonUpdateResult is what an WowAddonUpdate did, shown in the Temporal UI.
type WowAddonUpdateResult struct {
	Prepare  UpdatersPrep
	Updaters []UpdaterResult `json:",omitempty"`
	// Build is of every target at the updaters' last commit.
	Build *BuildResult `json:",omitempty"`
	Land  *LandResult  `json:",omitempty"`
}

// updaterAttempts: a run whose dev moved under it starts again once on the
// new dev.
const updaterAttempts = 2

// WowAddonUpdate runs every updater on origin/dev, each committing what it
// changed, builds every target (what the commits did not change is already
// built, so only theirs cost anything), pushes them to celler and
// fast-forwards dev. A build failure lands nothing. An updater that says
// something is stuck (exit 1) still lands what it did change; the run then
// fails with UpdaterStuck, so it shows.
func WowAddonUpdate(ctx workflow.Context) (WowAddonUpdateResult, error) {
	var res WowAddonUpdateResult
	var err error
	for attempt := 1; attempt <= updaterAttempts; attempt++ {
		res, err = updaterAttempt(ctx)
		if err != nil || res.Land == nil || res.Land.Landed || res.Land.Reason == "nothing to land" {
			break
		}
		if attempt == updaterAttempts {
			return res, temporal.NewNonRetryableApplicationError(res.Land.Reason, ErrTypeDevMoved, nil, res)
		}
	}
	if err != nil {
		return res, err
	}
	var stuck []string
	for _, u := range res.Updaters {
		if u.Stuck {
			stuck = append(stuck, u.App)
		}
	}
	if len(stuck) > 0 {
		return res, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("stuck, by %s (see each one's output)", strings.Join(stuck, ", ")), ErrTypeStuck, nil, res)
	}
	return res, nil
}

func updaterAttempt(ctx workflow.Context) (WowAddonUpdateResult, error) {
	step := workflow.WithActivityOptions(ctx, stepOptions)
	long := workflow.WithActivityOptions(ctx, buildOptions)
	upd := workflow.WithActivityOptions(ctx, updaterOptions)
	var a *Activities
	var res WowAddonUpdateResult

	if err := workflow.ExecuteActivity(step, a.PrepareUpdaters).Get(ctx, &res.Prepare); err != nil {
		return res, err
	}
	head := res.Prepare.Base
	for _, app := range res.Prepare.Apps {
		var u UpdaterResult
		if err := workflow.ExecuteActivity(upd, a.RunUpdater, UpdaterRequest{App: app, Rev: head}).Get(ctx, &u); err != nil {
			return res, err
		}
		res.Updaters = append(res.Updaters, u)
		if u.Commit != "" {
			head = u.Commit
		}
	}
	if head == res.Prepare.Base {
		return res, nil
	}

	b, err := buildAndPush(ctx, long, UpdaterWorktree, head)
	if err != nil {
		return res, err
	}
	res.Build = &b
	if !b.OK() {
		return res, temporal.NewNonRetryableApplicationError(failedSummary(b), ErrTypeBuildFailed, nil, res)
	}
	var l LandResult
	if err := workflow.ExecuteActivity(step, a.Land, LandRequest{Base: res.Prepare.Base, Head: head}).Get(ctx, &l); err != nil {
		return res, err
	}
	res.Land = &l
	return res, nil
}

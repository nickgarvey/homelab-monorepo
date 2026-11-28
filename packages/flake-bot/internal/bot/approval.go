package bot

import (
	"context"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// An UpdateRun that would put anything on dev besides its own lock update
// (fixer commits, or patches carried from earlier runs) waits for the user:
// they send SignalApproval with an Approval. QueryStatus shows what waits.
const (
	SignalApproval = "approval"
	QueryStatus    = "status"
)

// ApprovalTimeout is how long a run waits. Daily runs are skipped meanwhile
// (the Schedule's overlap policy), so dev gets no update until it ends.
const ApprovalTimeout = 7 * 24 * time.Hour

// ErrTypeApprovalTimeout is the error type of a run nobody answered.
const ErrTypeApprovalTimeout = "ApprovalTimeout"

// maxReviewDiff caps the diff shown for review.
const maxReviewDiff = 200 << 10

// Approval is the user's answer.
type Approval struct {
	Approve bool
	// Note is shown in the run's result.
	Note string `json:",omitempty"`
}

// Review is what waits for approval: the commits that would land besides
// the lock update, and their diff.
type Review struct {
	Base    string
	Head    string
	Commits []Commit
	// Diff is `git log -p` of those commits, the lock update left out.
	Diff      string
	Truncated bool `json:",omitempty"`
}

// Status is QueryStatus's answer.
type Status struct {
	AwaitingApproval bool
	Review           *Review `json:",omitempty"`
}

// ReviewRequest names the range to review.
type ReviewRequest struct {
	Base string
	Head string
}

// MakeReview lists the commits from Base to Head other than the bot's lock
// update, with their diff. Empty when there are none: such a run needs no
// approval.
func (a *Activities) MakeReview(ctx context.Context, req ReviewRequest) (Review, error) {
	g := a.Git
	r := Review{Base: req.Base, Head: req.Head}
	if req.Base == req.Head {
		return r, nil
	}
	log, err := g.Patches(ctx, req.Base, req.Head)
	if err != nil {
		return r, err
	}
	r.Commits = log
	if len(log) == 0 {
		return r, nil
	}
	diff, err := g.git(ctx, "", "log", "--reverse", "--patch", "--stat", "--no-merges",
		"--invert-grep", "--grep=^"+LockTrailer+"$", req.Base+".."+req.Head)
	if err != nil {
		return r, err
	}
	if len(diff) > maxReviewDiff {
		diff, r.Truncated = diff[:maxReviewDiff], true
	}
	r.Diff = diff
	return r, nil
}

// awaitApproval waits for the user's answer to review, for up to
// ApprovalTimeout. It reports the answer; ok is false on a timeout.
func awaitApproval(ctx workflow.Context, review Review, status *Status) (Approval, bool) {
	status.AwaitingApproval, status.Review = true, &review
	defer func() { status.AwaitingApproval = false }()
	workflow.GetLogger(ctx).Info("Awaiting approval", "commits", len(review.Commits))

	ch := workflow.GetSignalChannel(ctx, SignalApproval)
	timer := workflow.NewTimer(ctx, ApprovalTimeout)
	var ans Approval
	got := false
	sel := workflow.NewSelector(ctx)
	sel.AddReceive(ch, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, &ans); got = true })
	sel.AddFuture(timer, func(workflow.Future) {})
	sel.Select(ctx)
	return ans, got
}

func approvalTimedOut(res UpdateResult) error {
	return temporal.NewNonRetryableApplicationError(
		"nobody approved or rejected the run's commits within "+ApprovalTimeout.String(),
		ErrTypeApprovalTimeout, nil, res)
}

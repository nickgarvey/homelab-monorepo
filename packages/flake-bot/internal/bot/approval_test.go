package bot

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
)

// A run whose head carries a patch from an earlier run builds, then waits.
func approvalEnv(t *testing.T) (*testsuite.TestWorkflowEnvironment, Review) {
	env := newEnv(t)
	review := Review{Base: "base", Head: "head", Commits: []Commit{{"p1", "talos: drop foo"}}, Diff: "diff --git a/x b/x"}
	env.OnActivity(a.PrepareUpdate, mock.Anything).Return(PrepareResult{Base: "base", Head: "head", Patches: review.Commits}, nil)
	env.OnActivity(a.Build, mock.Anything, mock.Anything).Return(okBuild("head"), nil)
	env.OnActivity(a.PushCeller, mock.Anything, mock.Anything).Return(nil)
	env.OnActivity(a.MakeReview, mock.Anything, ReviewRequest{Base: "base", Head: "head"}).Return(review, nil)
	return env, review
}

func TestApprovalApproved(t *testing.T) {
	env, review := approvalEnv(t)
	env.OnActivity(a.Land, mock.Anything, LandRequest{Base: "base", Head: "head"}).Return(LandResult{Landed: true}, nil)
	env.RegisterDelayedCallback(func() {
		v, err := env.QueryWorkflow(QueryStatus)
		require.NoError(t, err)
		var s Status
		require.NoError(t, v.Get(&s))
		require.True(t, s.AwaitingApproval)
		require.Equal(t, review.Diff, s.Review.Diff)
		env.SignalWorkflow(SignalApproval, Approval{Approve: true, Note: "looks right"})
	}, 2*time.Hour)
	env.ExecuteWorkflow(UpdateRun)
	require.NoError(t, env.GetWorkflowError())
	var res UpdateResult
	require.NoError(t, env.GetWorkflowResult(&res))
	require.True(t, res.Land.Landed)
	require.Equal(t, "looks right", res.Approval.Note)
	require.Len(t, res.Reviewed, 1)
}

func TestApprovalRejected(t *testing.T) {
	env, _ := approvalEnv(t)
	env.OnActivity(a.SetBranch, mock.Anything, "base").Return(nil)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(SignalApproval, Approval{Approve: false}) }, time.Hour)
	env.ExecuteWorkflow(UpdateRun)
	require.NoError(t, env.GetWorkflowError())
	env.AssertNotCalled(t, "Land", mock.Anything, mock.Anything)
	env.AssertCalled(t, "SetBranch", mock.Anything, "base")
}

func TestApprovalTimesOut(t *testing.T) {
	env, _ := approvalEnv(t)
	env.ExecuteWorkflow(UpdateRun)
	require.Equal(t, ErrTypeApprovalTimeout, appErrType(t, env.GetWorkflowError()))
	env.AssertNotCalled(t, "Land", mock.Anything, mock.Anything)
}

// TestMakeReview: the lock update is not reviewed; other commits are, with
// their diff.
func TestMakeReview(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	gitT(t, root, "init", "--quiet", "--initial-branch=dev", repo)
	writeFile(t, filepath.Join(repo, "a"), "1\n")
	gitT(t, repo, "add", ".")
	gitT(t, repo, "commit", "--quiet", "-m", "base")
	base := gitT(t, repo, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(repo, "flake.lock"), "{}\n")
	gitT(t, repo, "add", ".")
	gitT(t, repo, "commit", "--quiet", "-m", LockCommitMessage([]string{"nixpkgs"}))
	lockOnly := gitT(t, repo, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(repo, "a"), "fixed\n")
	gitT(t, repo, "commit", "--quiet", "-am", "talos: fix a")
	head := gitT(t, repo, "rev-parse", "HEAD")

	acts := &Activities{Git: &Git{Run: ExecRunner{}, Bin: "git", Dir: repo, GitHub: staticToken("t"), Committer: Identity{Name: "b", Email: "b@x"}}}
	ctx := context.Background()
	r, err := acts.MakeReview(ctx, ReviewRequest{Base: base, Head: lockOnly})
	require.NoError(t, err)
	require.Empty(t, r.Commits, "a lock update alone needs no approval")

	r, err = acts.MakeReview(ctx, ReviewRequest{Base: base, Head: head})
	require.NoError(t, err)
	require.Equal(t, []string{"talos: fix a"}, subjects(r.Commits))
	require.Contains(t, r.Diff, "+fixed")
	require.NotContains(t, r.Diff, "flake.lock")
}

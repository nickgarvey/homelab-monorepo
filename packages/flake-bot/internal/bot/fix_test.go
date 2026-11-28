package bot

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"
)

func failedBuild(rev string) BuildResult {
	return BuildResult{Rev: rev, LogTail: "error: option foo removed", Targets: []TargetResult{
		{Kind: KindHost, Name: "talos", Error: "build failed"},
		{Kind: KindHost, Name: "lydia", OutPath: "/nix/store/l"},
	}}
}

func TestUpdateRunFixerFixes(t *testing.T) {
	env := newEnv(t)
	env.OnActivity(a.PrepareUpdate, mock.Anything).Return(PrepareResult{Base: "base", Head: "head", Inputs: []string{"nixpkgs"}}, nil)
	env.OnActivity(a.Build, mock.Anything, BuildRequest{Worktree: UpdateWorktree, Rev: "head"}).Return(failedBuild("head"), nil)
	env.OnActivity(a.PushCeller, mock.Anything, mock.Anything).Return(nil)
	env.OnActivity(a.Fix, mock.Anything, mock.MatchedBy(func(r FixRequest) bool {
		return r.Attempt == 1 && r.Rev == "head" && r.Problem.Build != nil && r.Inputs[0] == "nixpkgs"
	})).Return(FixResult{Head: "fixed", Commits: []Commit{{"fixed", "talos: drop foo"}}}, nil)
	env.OnActivity(a.Build, mock.Anything, BuildRequest{Worktree: FixWorktree, Rev: "fixed"}).Return(okBuild("fixed"), nil)
	env.OnActivity(a.SetBranch, mock.Anything, "fixed").Return(nil)
	env.OnActivity(a.Land, mock.Anything, LandRequest{Base: "base", Head: "fixed"}).Return(LandResult{Landed: true}, nil)
	env.ExecuteWorkflow(UpdateRun)
	require.NoError(t, env.GetWorkflowError())
	var res UpdateResult
	require.NoError(t, env.GetWorkflowResult(&res))
	require.True(t, res.Land.Landed)
	require.Len(t, res.Fixes, 1)
}

func TestUpdateRunFixerGivesUp(t *testing.T) {
	env := newEnv(t)
	env.OnActivity(a.PrepareUpdate, mock.Anything).Return(PrepareResult{Base: "base", Head: "h0"}, nil)
	env.OnActivity(a.Build, mock.Anything, mock.Anything).Return(
		func(_ context.Context, r BuildRequest) (BuildResult, error) { return failedBuild(r.Rev), nil })
	env.OnActivity(a.PushCeller, mock.Anything, mock.Anything).Return(nil)
	env.OnActivity(a.Fix, mock.Anything, mock.Anything).Return(
		func(_ context.Context, r FixRequest) (FixResult, error) {
			return FixResult{Head: fmt.Sprintf("h%d", r.Attempt)}, nil
		})
	env.ExecuteWorkflow(UpdateRun)
	err := env.GetWorkflowError()
	require.Equal(t, ErrTypeFixFailed, appErrType(t, err))
	require.Contains(t, err.Error(), "after 3 attempts")
	env.AssertNotCalled(t, "SetBranch", mock.Anything, mock.Anything)
	env.AssertNotCalled(t, "Land", mock.Anything, mock.Anything)
}

func TestUpdateRunFixerMakesNoCommit(t *testing.T) {
	env := newEnv(t)
	env.OnActivity(a.PrepareUpdate, mock.Anything).Return(PrepareResult{Base: "base", Head: "head"}, nil)
	env.OnActivity(a.Build, mock.Anything, mock.Anything).Return(failedBuild("head"), nil)
	env.OnActivity(a.PushCeller, mock.Anything, mock.Anything).Return(nil)
	env.OnActivity(a.Fix, mock.Anything, mock.Anything).Return(FixResult{Head: "head", Output: "not confident"}, nil).Once()
	env.ExecuteWorkflow(UpdateRun)
	err := env.GetWorkflowError()
	require.Equal(t, ErrTypeFixFailed, appErrType(t, err))
	require.Contains(t, err.Error(), "after 1 attempts")
}

func TestUpdateRunFixerBudget(t *testing.T) {
	env := newEnv(t)
	env.OnActivity(a.PrepareUpdate, mock.Anything).Return(PrepareResult{Base: "base", Head: "head"}, nil)
	env.OnActivity(a.Build, mock.Anything, mock.Anything).Return(failedBuild("head"), nil)
	env.OnActivity(a.PushCeller, mock.Anything, mock.Anything).Return(nil)
	env.OnActivity(a.Fix, mock.Anything, mock.Anything).Return(FixResult{},
		temporal.NewNonRetryableApplicationError("budget spent", ErrTypeBudget, nil))
	env.ExecuteWorkflow(UpdateRun)
	require.Equal(t, ErrTypeBudget, appErrType(t, env.GetWorkflowError()))
}

func TestUpdateRunFixerRedoesConflict(t *testing.T) {
	env := newEnv(t)
	unapplied := []Commit{{"abc", "fix a"}}
	env.OnActivity(a.PrepareUpdate, mock.Anything).Return(PrepareResult{Base: "base", Head: "partial",
		Conflict: "patch does not apply: abc fix a", Unapplied: unapplied}, nil)
	env.OnActivity(a.Fix, mock.Anything, mock.MatchedBy(func(r FixRequest) bool {
		return r.Rev == "partial" && r.Problem.Build == nil && len(r.Problem.Unapplied) == 1
	})).Return(FixResult{Head: "redone"}, nil)
	env.OnActivity(a.Build, mock.Anything, BuildRequest{Worktree: FixWorktree, Rev: "redone"}).Return(okBuild("redone"), nil)
	env.OnActivity(a.PushCeller, mock.Anything, mock.Anything).Return(nil)
	env.OnActivity(a.SetBranch, mock.Anything, "redone").Return(nil)
	env.OnActivity(a.Land, mock.Anything, LandRequest{Base: "base", Head: "redone"}).Return(LandResult{Landed: true}, nil)
	env.ExecuteWorkflow(UpdateRun)
	require.NoError(t, env.GetWorkflowError())
}

func TestRenderTask(t *testing.T) {
	b := failedBuild("0123456789abcdef")
	b.LogFile = "/var/lib/flake-bot/logs/build-0123456789ab.log"
	task := RenderTask(FixRequest{Attempt: 2, Base: "base0123456789", Rev: "0123456789abcdef", Inputs: []string{"nixpkgs"},
		Problem: Problem{Build: &b}}, "/var/lib/flake-bot/work/fix", "Claude Sonnet 5.5", nil)
	for _, want := range []string{
		"attempt 2 of 3", "moved nixpkgs", "host `talos`: build failed", "error: option foo removed",
		b.LogFile, "Do not touch flake.lock", "Written by Claude Sonnet 5.5 (flake-bot fixer)", "commit nothing",
	} {
		require.Contains(t, task, want)
	}
	require.NotContains(t, task, "`lydia`", "only failed targets are listed")
}

// TestFix runs the Fix activity with real git and a fake systemctl that
// plays the fixer: it commits in the fix worktree and writes its output.
func TestFix(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	src := filepath.Join(root, "src")
	gitT(t, root, "init", "--quiet", "--bare", "--initial-branch=dev", remote)
	gitT(t, root, "clone", "--quiet", remote, src)
	writeFile(t, filepath.Join(src, "a"), "1\n")
	gitT(t, src, "add", ".")
	gitT(t, src, "commit", "--quiet", "-m", "base")
	gitT(t, src, "push", "--quiet", "origin", "HEAD:dev")

	g := &Git{Run: ExecRunner{}, Bin: "git", Dir: filepath.Join(root, "state", "repo"), RemoteURL: remote,
		GitHub: staticToken("tok"), Committer: Identity{Name: "bot", Email: "bot@example"}}
	ctx := context.Background()
	require.NoError(t, g.Fetch(ctx))
	base, _ := g.RevParse(ctx, "", "refs/remotes/origin/dev")
	fixDir := filepath.Join(root, "fixer")

	var play func(wt string) string // what the fake fixer does; returns its output
	fake := &fakeRunner{fn: func(c Cmd) (string, error) {
		require.Equal(t, []string{"start", "flake-bot-fixer.service"}, c.Args)
		task, err := os.ReadFile(filepath.Join(fixDir, "task.md"))
		require.NoError(t, err)
		require.Contains(t, string(task), "attempt 1 of 3")
		return "", os.WriteFile(filepath.Join(fixDir, "output.txt"), []byte(play(g.Worktree(FixWorktree))), 0o644)
	}}
	acts := &Activities{Git: g, Fixer: &Fixer{Run: fake, Systemctl: "systemctl", Unit: "flake-bot-fixer.service", Dir: fixDir, Model: "M"}}
	b := failedBuild(base)
	req := FixRequest{Attempt: 1, Base: base, Rev: base, Problem: Problem{Build: &b}}

	play = func(wt string) string {
		writeFile(t, filepath.Join(wt, "a"), "fixed\n")
		gitT(t, wt, "commit", "--quiet", "-am", "talos: fix a")
		writeFile(t, filepath.Join(wt, "stray"), "x\n")
		return "Cause: ...\nFixed it."
	}
	res, err := acts.Fix(ctx, req)
	require.NoError(t, err)
	require.NotEqual(t, base, res.Head)
	require.Equal(t, []string{"talos: fix a"}, subjects(res.Commits))
	require.Contains(t, res.Output, "Fixed it.")
	require.Contains(t, res.Note, "uncommitted")

	// A fixer that rewrites history is ignored.
	play = func(wt string) string {
		gitT(t, wt, "checkout", "--quiet", "--orphan", "elsewhere")
		gitT(t, wt, "commit", "--quiet", "-m", "unrelated")
		return "done"
	}
	res, err = acts.Fix(ctx, req)
	require.NoError(t, err)
	require.Equal(t, base, res.Head)
	require.Empty(t, res.Commits)
	require.Contains(t, res.Note, "moved off")

	// litellm's budget refusal stops the run.
	play = func(string) string {
		return `Error: 400 {"error":{"message":"Budget has been exceeded! Current cost: 20.01, Max budget: 20.0"}}`
	}
	_, err = acts.Fix(ctx, req)
	var ae *temporal.ApplicationError
	require.ErrorAs(t, err, &ae)
	require.Equal(t, ErrTypeBudget, ae.Type())
	require.True(t, strings.Contains(ae.Error(), "budget"))
}

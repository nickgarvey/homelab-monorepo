package bot

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"homelab/flake-bot/internal/ghapp"
)

// fakePulls is GitHub's pull requests for one branch.
type fakePulls struct {
	prs     []ghapp.PR // oldest first
	created []string   // titles
	updated []int
	bodies  []string
}

func (f *fakePulls) Newest(_ context.Context, branch string) (*ghapp.PR, error) {
	if len(f.prs) == 0 {
		return nil, nil
	}
	pr := f.prs[len(f.prs)-1]
	return &pr, nil
}

func (f *fakePulls) Create(_ context.Context, head, base, title, body string) (ghapp.PR, error) {
	pr := ghapp.PR{Number: len(f.prs) + 1, State: "open"}
	f.prs = append(f.prs, pr)
	f.created = append(f.created, title)
	f.bodies = append(f.bodies, body)
	return pr, nil
}

func (f *fakePulls) Update(_ context.Context, number int, title, body string) (ghapp.PR, error) {
	f.updated = append(f.updated, number)
	f.bodies = append(f.bodies, body)
	return f.prs[number-1], nil
}

func TestFlakeLockUpdateCarriedPatchesOpenPR(t *testing.T) {
	env := newEnv(t)
	carried := []Commit{{"p1", "talos: drop foo"}}
	env.OnActivity(a.PrepareUpdate, mock.Anything).Return(PrepareResult{Base: "base", Head: "head", Patches: carried, Inputs: []string{"nixpkgs"}}, nil)
	env.OnActivity(a.Build, mock.Anything, mock.Anything).Return(okBuild("head"), nil)
	env.OnActivity(a.PushCeller, mock.Anything, mock.Anything).Return(nil)
	env.OnActivity(a.MakeReview, mock.Anything, ReviewRequest{Base: "base", Head: "head"}).Return(Review{Base: "base", Head: "head", Commits: carried}, nil)
	env.OnActivity(a.PublishPR, mock.Anything, mock.MatchedBy(func(r PRRequest) bool {
		return r.Head == "head" && r.FirstBuild == nil && len(r.Fixes) == 0 && r.Inputs[0] == "nixpkgs"
	})).Return(PRResult{Number: 3}, nil)
	env.ExecuteWorkflow(FlakeLockUpdate)
	require.NoError(t, env.GetWorkflowError())
	env.AssertNotCalled(t, "Land", mock.Anything, mock.Anything)
}

// prRepo is a local "GitHub" with dev, and the bot's clone of it.
func prRepo(t *testing.T) (root, remote string, g *Git, base string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	root = t.TempDir()
	remote = filepath.Join(root, "remote.git")
	src := filepath.Join(root, "src")
	gitT(t, root, "init", "--quiet", "--bare", "--initial-branch=dev", remote)
	gitT(t, root, "clone", "--quiet", remote, src)
	writeFile(t, filepath.Join(src, "flake.lock"), lockFor("n1"))
	writeFile(t, filepath.Join(src, "a"), "1\n")
	gitT(t, src, "add", ".")
	gitT(t, src, "commit", "--quiet", "-m", "base")
	gitT(t, src, "push", "--quiet", "origin", "HEAD:dev")
	g = &Git{Run: ExecRunner{}, Bin: "git", Dir: filepath.Join(root, "state", "repo"), RemoteURL: remote,
		GitHub: staticToken("tok"), Committer: Identity{Name: "bot", Email: "bot@example"}}
	require.NoError(t, g.Fetch(context.Background()))
	base, _ = g.RevParse(context.Background(), "", "refs/remotes/origin/dev")
	return root, remote, g, base
}

func TestPublishPR(t *testing.T) {
	root, remote, g, base := prRepo(t)
	ctx := context.Background()
	wt, err := g.Checkout(ctx, FixWorktree, base, "")
	require.NoError(t, err)
	writeFile(t, filepath.Join(wt, "a"), "fixed\n")
	_, err = g.git(ctx, wt, "commit", "--quiet", "-am", "talos: fix a")
	require.NoError(t, err)
	head := gitT(t, wt, "rev-parse", "HEAD")

	pulls := &fakePulls{}
	acts := &Activities{Git: g, Pulls: pulls, Fixer: &Fixer{Model: "Claude Sonnet 5.5"}}
	req := PRRequest{Base: base, Head: head, Inputs: []string{"nixpkgs"},
		Review: Review{Commits: []Commit{{head, "talos: fix a"}}},
		Fixes:  []FixResult{{Head: head, Output: "Cause: x. Fixed."}}}

	res, err := acts.PublishPR(ctx, req)
	require.NoError(t, err)
	require.True(t, res.Created)
	require.Equal(t, head, gitT(t, root, "--git-dir", remote, "rev-parse", "refs/heads/"+PRBranch))
	require.Equal(t, []string{"Flake update: nixpkgs (with fixes)"}, pulls.created)
	require.Contains(t, pulls.bodies[0], "talos: fix a")
	require.Contains(t, pulls.bodies[0], "Fixer, attempt 1 (Claude Sonnet 5.5)")
	require.Contains(t, pulls.bodies[0], "Cause: x. Fixed.")

	// While it is open, the next run updates it.
	_, err = acts.PublishPR(ctx, req)
	require.NoError(t, err)
	require.Equal(t, []int{1}, pulls.updated)
	require.Len(t, pulls.created, 1)

	// Once closed, a new one is opened.
	pulls.prs[0].State = "closed"
	res, err = acts.PublishPR(ctx, req)
	require.NoError(t, err)
	require.True(t, res.Created)
	require.Equal(t, 2, res.Number)
}

// TestPrepareUpdateDropsRejected: a pull request closed without merging, for
// exactly the local flake-update, drops its commits; a merged one, or one for
// an older head, does not.
func TestPrepareUpdateDropsRejected(t *testing.T) {
	_, _, g, base := prRepo(t)
	ctx := context.Background()
	rev := "n2"
	pulls := &fakePulls{}
	acts := &Activities{Git: g, Nix: &Nix{Run: fakeFlakeUpdate(&rev), Bin: "nix"}, Pulls: pulls}

	r1, err := acts.PrepareUpdate(ctx)
	require.NoError(t, err)
	wt := g.Worktree(UpdateWorktree)
	gitT(t, wt, "checkout", "--quiet", UpdateBranch)
	writeFile(t, filepath.Join(wt, "a"), "fixed\n")
	_, err = g.git(ctx, wt, "commit", "--quiet", "-am", "talos: fix a")
	require.NoError(t, err)
	branch := gitT(t, wt, "rev-parse", "HEAD")
	require.NotEqual(t, r1.Head, branch)

	// Merged: the patch is kept (dev will have it, and it drops as empty).
	pulls.prs = []ghapp.PR{{Number: 1, State: "closed", Merged: true, HeadSHA: branch}}
	r2, err := acts.PrepareUpdate(ctx)
	require.NoError(t, err)
	require.Zero(t, r2.Rejected)
	require.Equal(t, []string{"talos: fix a"}, subjects(r2.Patches))
	branch, _ = g.RevParse(ctx, "", "refs/heads/"+UpdateBranch)

	// Closed unmerged, but for an older head: kept.
	pulls.prs = []ghapp.PR{{Number: 2, State: "closed", HeadSHA: base}}
	r3, err := acts.PrepareUpdate(ctx)
	require.NoError(t, err)
	require.Zero(t, r3.Rejected)
	require.Len(t, r3.Patches, 1)
	branch, _ = g.RevParse(ctx, "", "refs/heads/"+UpdateBranch)

	// Closed unmerged for this head: dropped.
	pulls.prs = []ghapp.PR{{Number: 3, State: "closed", HeadSHA: branch}}
	r4, err := acts.PrepareUpdate(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, r4.Rejected)
	require.Empty(t, r4.Patches)
	require.True(t, strings.HasPrefix(gitT(t, g.Dir, "log", "-1", "--format=%s", UpdateBranch), "Flake update"))
}

func TestRenderPRCarried(t *testing.T) {
	title, body := renderPR(PRRequest{Base: "0123456789abcdef", Inputs: []string{"nixpkgs", "home-manager"},
		Review: Review{Commits: []Commit{{"aaaaaaaaaaaaaaaa", "fix x"}}}})
	require.Equal(t, "Flake update: nixpkgs, home-manager", title)
	require.Contains(t, body, "patches carried from an earlier run")
	require.Contains(t, body, "Close without merging to reject")
	require.NotContains(t, body, "Fixer, attempt")
}

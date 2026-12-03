package bot

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestUpdaterRunNoUpdaters(t *testing.T) {
	env := newEnv(t)
	env.OnActivity(a.PrepareUpdaters, mock.Anything).Return(UpdatersPrep{Base: "base"}, nil)
	env.ExecuteWorkflow(UpdaterRun)
	require.NoError(t, env.GetWorkflowError())
	env.AssertNotCalled(t, "BuildChanged", mock.Anything, mock.Anything)
	env.AssertNotCalled(t, "Land", mock.Anything, mock.Anything)
}

func TestUpdaterRunLands(t *testing.T) {
	env := newEnv(t)
	env.OnActivity(a.PrepareUpdaters, mock.Anything).Return(UpdatersPrep{Base: "base", Apps: []string{"update-a", "update-b"}}, nil)
	env.OnActivity(a.RunUpdater, mock.Anything, UpdaterRequest{App: "update-a", Rev: "base"}).Return(UpdaterResult{App: "update-a", Commit: "c1"}, nil)
	env.OnActivity(a.RunUpdater, mock.Anything, UpdaterRequest{App: "update-b", Rev: "c1"}).Return(UpdaterResult{App: "update-b"}, nil)
	env.OnActivity(a.BuildChanged, mock.Anything, ChangedBuildRequest{Base: "base", Head: "c1"}).Return(okBuild("c1"), nil)
	env.OnActivity(a.PushCeller, mock.Anything, []string{"/nix/store/t"}).Return(nil)
	env.OnActivity(a.Land, mock.Anything, LandRequest{Base: "base", Head: "c1"}).Return(LandResult{Landed: true}, nil)
	env.ExecuteWorkflow(UpdaterRun)
	require.NoError(t, env.GetWorkflowError())
	var res UpdaterRunResult
	require.NoError(t, env.GetWorkflowResult(&res))
	require.True(t, res.Land.Landed)
	require.Len(t, res.Updaters, 2)
}

func TestUpdaterRunNothingChangedLandsNothing(t *testing.T) {
	env := newEnv(t)
	env.OnActivity(a.PrepareUpdaters, mock.Anything).Return(UpdatersPrep{Base: "base", Apps: []string{"update-a"}}, nil)
	env.OnActivity(a.RunUpdater, mock.Anything, mock.Anything).Return(UpdaterResult{App: "update-a"}, nil)
	env.ExecuteWorkflow(UpdaterRun)
	require.NoError(t, env.GetWorkflowError())
	env.AssertNotCalled(t, "BuildChanged", mock.Anything, mock.Anything)
	env.AssertNotCalled(t, "Land", mock.Anything, mock.Anything)
}

func TestUpdaterRunBuildFailureLandsNothing(t *testing.T) {
	env := newEnv(t)
	b := BuildResult{Rev: "c1", Targets: []TargetResult{{Kind: KindHost, Name: "talos", Error: "build failed"}}}
	env.OnActivity(a.PrepareUpdaters, mock.Anything).Return(UpdatersPrep{Base: "base", Apps: []string{"update-a"}}, nil)
	env.OnActivity(a.RunUpdater, mock.Anything, mock.Anything).Return(UpdaterResult{App: "update-a", Commit: "c1"}, nil)
	env.OnActivity(a.BuildChanged, mock.Anything, mock.Anything).Return(b, nil)
	env.OnActivity(a.PushCeller, mock.Anything, mock.Anything).Return(nil)
	env.ExecuteWorkflow(UpdaterRun)
	err := env.GetWorkflowError()
	require.Equal(t, ErrTypeBuildFailed, appErrType(t, err))
	env.AssertNotCalled(t, "Land", mock.Anything, mock.Anything)
}

func TestUpdaterRunHeldBackLandsThenFails(t *testing.T) {
	env := newEnv(t)
	env.OnActivity(a.PrepareUpdaters, mock.Anything).Return(UpdatersPrep{Base: "base", Apps: []string{"update-a"}}, nil)
	env.OnActivity(a.RunUpdater, mock.Anything, mock.Anything).Return(UpdaterResult{App: "update-a", Commit: "c1", HeldBack: true}, nil)
	// The commit touches no target: nothing to build or push.
	env.OnActivity(a.BuildChanged, mock.Anything, mock.Anything).Return(BuildResult{Rev: "c1"}, nil)
	env.OnActivity(a.Land, mock.Anything, LandRequest{Base: "base", Head: "c1"}).Return(LandResult{Landed: true}, nil)
	env.ExecuteWorkflow(UpdaterRun)
	err := env.GetWorkflowError()
	require.Equal(t, ErrTypeHeldBack, appErrType(t, err))
	require.Contains(t, err.Error(), "update-a")
	env.AssertNotCalled(t, "PushCeller", mock.Anything, mock.Anything)
	env.AssertCalled(t, "Land", mock.Anything, LandRequest{Base: "base", Head: "c1"})
}

func TestUpdaterRunRetriesOnceWhenDevMoves(t *testing.T) {
	env := newEnv(t)
	env.OnActivity(a.PrepareUpdaters, mock.Anything).Return(UpdatersPrep{Base: "base", Apps: []string{"update-a"}}, nil)
	env.OnActivity(a.RunUpdater, mock.Anything, mock.Anything).Return(UpdaterResult{App: "update-a", Commit: "c1"}, nil)
	env.OnActivity(a.BuildChanged, mock.Anything, mock.Anything).Return(okBuild("c1"), nil)
	env.OnActivity(a.PushCeller, mock.Anything, mock.Anything).Return(nil)
	env.OnActivity(a.Land, mock.Anything, mock.Anything).Return(LandResult{Reason: "dev moved to abc during the run"}, nil)
	env.ExecuteWorkflow(UpdaterRun)
	err := env.GetWorkflowError()
	require.Equal(t, ErrTypeDevMoved, appErrType(t, err))
	env.AssertNumberOfCalls(t, "Land", updaterAttempts)
}

func TestUpdaterCommitMessage(t *testing.T) {
	msg := UpdaterCommitMessage("update-wow-addons", "wow: update questie v12.18.0\n\nupdated questie: v12.15.0 -> v12.18.0\n")
	require.True(t, strings.HasPrefix(msg, "wow: update questie v12.18.0\n\nHuman Text:\nNone\n\nLLM Text:\nupdated questie"))
	require.True(t, hasLine(msg, UpdaterTrailer))
	require.True(t, strings.HasPrefix(UpdaterCommitMessage("update-x", ""), "Update from update-x\n"))
}

// exitStatus is a fake command's failure with an exit code.
type exitStatus int

func (e exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitStatus) ExitCode() int { return int(e) }

func TestNixBuildChangedBuildsOnlyChangedTargets(t *testing.T) {
	drv := map[string]string{"talos": "/nix/store/talos-new.drv", "lydia": "/nix/store/lydia.drv", "new": "/nix/store/new.drv"}
	var built string
	f := &fakeRunner{fn: func(c Cmd) (string, error) {
		args := strings.Join(c.Args, " ")
		switch {
		case strings.HasPrefix(args, "eval --json .#nixosConfigurations --apply"):
			return `["lydia","new","talos"]`, nil
		case strings.HasPrefix(args, "eval --json .#checks.x86_64-linux --apply"):
			return `[]`, nil
		case strings.HasPrefix(args, "eval --json "):
			name := strings.Split(c.Args[2], ".")[2]
			return fmt.Sprintf(`{"drv":%q,"out":"/nix/store/%s"}`, drv[name], name), nil
		case strings.HasPrefix(args, "build "):
			built = args
			return "", nil
		case strings.HasPrefix(args, "path-info "):
			return "", nil
		}
		return "", fmt.Errorf("unexpected %s", args)
	}}
	n := &Nix{Run: f, Bin: "nix", System: "x86_64-linux", EvalJobs: 2, LogDir: t.TempDir()}
	base := BuildResult{Targets: []TargetResult{
		{Kind: KindHost, Name: "talos", DrvPath: "/nix/store/talos-old.drv"},
		{Kind: KindHost, Name: "lydia", DrvPath: "/nix/store/lydia.drv"},
	}}
	res, err := n.BuildChanged(context.Background(), "/wt", "0123456789ab", base, func(string) {})
	require.NoError(t, err)
	var names []string
	for _, r := range res.Targets {
		names = append(names, r.Name)
		require.True(t, r.OK())
	}
	require.ElementsMatch(t, []string{"talos", "new"}, names, "lydia's derivation did not change")
	require.Contains(t, built, "talos-new.drv")
	require.NotContains(t, built, "lydia")

	// Nothing changed: nothing built.
	built = ""
	same := BuildResult{Targets: []TargetResult{
		{Kind: KindHost, Name: "talos", DrvPath: drv["talos"]},
		{Kind: KindHost, Name: "lydia", DrvPath: drv["lydia"]},
		{Kind: KindHost, Name: "new", DrvPath: drv["new"]},
	}}
	res, err = n.BuildChanged(context.Background(), "/wt", "0123456789ab", same, func(string) {})
	require.NoError(t, err)
	require.Empty(t, res.Targets)
	require.Empty(t, built)
}

// TestRunUpdater runs the real git against a local "GitHub" with a fake nix:
// the updaters are listed, an updater's edits become a commit in the repo's
// shape, exit 1 still commits but reports held back, and any other failure
// commits nothing and is cleaned up before the next run.
func TestRunUpdater(t *testing.T) {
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
	writeFile(t, filepath.Join(src, "pins"), "v1\n")
	gitT(t, src, "add", ".")
	gitT(t, src, "commit", "--quiet", "-m", "base")
	gitT(t, src, "push", "--quiet", "origin", "HEAD:dev")

	// The fake updater writes what `next` says and exits with `code`.
	next, code := "v2\n", 0
	f := &fakeRunner{fn: func(c Cmd) (string, error) {
		args := strings.Join(c.Args, " ")
		switch {
		case strings.HasPrefix(args, "eval --json .#apps --apply"):
			return `["other","update-pins"]`, nil
		case args == "run .#update-pins":
			require.Contains(t, c.Env, "GITHUB_TOKEN=tok", "updaters get the App token for GitHub's API")
			writeFile(t, filepath.Join(c.Dir, "pins"), next)
			out := "pins: update to " + strings.TrimSpace(next) + "\n\nupdated pins\n"
			if code != 0 {
				return out, exitStatus(code)
			}
			return out, nil
		}
		return "", fmt.Errorf("unexpected %s", args)
	}}
	g := &Git{Run: ExecRunner{}, Bin: "git", Dir: filepath.Join(root, "state", "repo"), RemoteURL: remote,
		GitHub: staticToken("tok"), Committer: Identity{Name: "bot", Email: "bot@example"}}
	acts := &Activities{Git: g, Nix: &Nix{Run: f, Bin: "nix", System: "x86_64-linux", GitHub: staticToken("tok"),
		LogDir: filepath.Join(root, "logs")}, Run: ExecRunner{}}
	ctx := context.Background()

	prep, err := acts.PrepareUpdaters(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"update-pins"}, prep.Apps)

	res, err := acts.RunUpdater(ctx, UpdaterRequest{App: "update-pins", Rev: prep.Base})
	require.NoError(t, err)
	require.False(t, res.HeldBack)
	require.NotEmpty(t, res.Commit)
	wt := g.Worktree(UpdaterWorktree)
	require.Equal(t, "pins: update to v2", gitT(t, wt, "log", "-1", "--format=%s"))
	require.Contains(t, gitT(t, wt, "log", "-1", "--format=%B"), UpdaterTrailer)
	require.Equal(t, "bot", gitT(t, wt, "log", "-1", "--format=%an"))

	// Unchanged: no commit.
	same, err := acts.RunUpdater(ctx, UpdaterRequest{App: "update-pins", Rev: res.Commit})
	require.NoError(t, err)
	require.Empty(t, same.Commit)

	// Exit 1: committed, held back.
	next, code = "v3\n", 1
	held, err := acts.RunUpdater(ctx, UpdaterRequest{App: "update-pins", Rev: res.Commit})
	require.NoError(t, err)
	require.True(t, held.HeldBack)
	require.NotEmpty(t, held.Commit)

	// Exit 2: an error, the edit not committed; the next run starts clean.
	next, code = "v4\n", 2
	_, err = acts.RunUpdater(ctx, UpdaterRequest{App: "update-pins", Rev: held.Commit})
	require.Error(t, err)
	head, _ := g.RevParse(ctx, wt, "HEAD")
	require.Equal(t, held.Commit, head)
	next, code = "v3\n", 0
	clean, err := acts.RunUpdater(ctx, UpdaterRequest{App: "update-pins", Rev: held.Commit})
	require.NoError(t, err)
	require.Empty(t, clean.Commit, "the failed run's v4 was reset away; v3 is what HEAD has")

	// A worktree moved by someone else is not run in.
	_, err = acts.RunUpdater(ctx, UpdaterRequest{App: "update-pins", Rev: prep.Base})
	require.Error(t, err)
	require.Equal(t, "WorktreeMoved", appErrType(t, err))

	// The commits land on the remote's dev.
	l, err := acts.Land(ctx, LandRequest{Base: prep.Base, Head: held.Commit})
	require.NoError(t, err)
	require.True(t, l.Landed)
	content := gitT(t, root, "--git-dir", remote, "show", "dev:pins")
	require.Equal(t, "v3", content)
}

package bot

import (
	"context"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"homelab/flake-bot/internal/ghapp"
)

type fakeIssues struct {
	open    []ghapp.Issue
	created []ghapp.Issue
	updated []int
	closed  []int
	labels  int
}

func (f *fakeIssues) OpenWithLabel(context.Context, string) ([]ghapp.Issue, error) {
	return f.open, nil
}
func (f *fakeIssues) EnsureLabel(context.Context, string, string, string) error {
	f.labels++
	return nil
}
func (f *fakeIssues) Create(_ context.Context, title, body, label string) (ghapp.Issue, error) {
	is := ghapp.Issue{Number: 100 + len(f.created), Title: title, Body: body, State: "open"}
	f.created = append(f.created, is)
	return is, nil
}
func (f *fakeIssues) Update(_ context.Context, n int, title, body string) (ghapp.Issue, error) {
	f.updated = append(f.updated, n)
	return ghapp.Issue{Number: n}, nil
}
func (f *fakeIssues) Close(_ context.Context, n int, _ string) error {
	f.closed = append(f.closed, n)
	return nil
}

func TestFlakeLockUpdateEscalates(t *testing.T) {
	env := newEnv(t)
	esc := Escalation{Key: "openscad-unstable-tests", Title: "openscad-unstable fails its tests", Rule: "disabling tests"}
	env.OnActivity(a.PrepareUpdate, mock.Anything).Return(PrepareResult{Base: "base", Head: "head", Inputs: []string{"nixpkgs"}}, nil)
	env.OnActivity(a.Build, mock.Anything, mock.Anything).Return(failedBuild("head"), nil)
	env.OnActivity(a.PushCeller, mock.Anything, mock.Anything).Return(nil)
	// The fixer fixes one break and escalates the other.
	env.OnActivity(a.Fix, mock.Anything, mock.Anything).Return(FixResult{Head: "fixed",
		Commits: []Commit{{"fixed", "talos: rename foo"}}, Escalations: []Escalation{esc}}, nil).Once()
	env.OnActivity(a.SetBranch, mock.Anything, "fixed", mock.Anything).Return(nil)
	env.OnActivity(a.Escalate, mock.Anything, mock.MatchedBy(func(r EscalateRequest) bool {
		return len(r.Escalations) == 1 && len(r.Allowed) == 1 && r.Allowed[0].Subject == "talos: rename foo"
	})).Return([]IssueRef{{Key: esc.Key, Number: 12, Created: true}}, nil)
	env.ExecuteWorkflow(FlakeLockUpdate)
	require.NoError(t, env.GetWorkflowError(), "an escalation is not a failure of the bot")
	var res UpdateResult
	require.NoError(t, env.GetWorkflowResult(&res))
	require.Equal(t, 12, res.Issues[0].Number)
	env.AssertNotCalled(t, "PublishPR", mock.Anything, mock.Anything)
	env.AssertNotCalled(t, "Land", mock.Anything, mock.Anything)
	env.AssertNumberOfCalls(t, "Build", 1)
}

func TestLandClosesEscalations(t *testing.T) {
	env := newEnv(t)
	env.OnActivity(a.PrepareUpdate, mock.Anything).Return(PrepareResult{Base: "base", Head: "head"}, nil)
	env.OnActivity(a.Build, mock.Anything, mock.Anything).Return(okBuild("head"), nil)
	env.OnActivity(a.PushCeller, mock.Anything, mock.Anything).Return(nil)
	env.OnActivity(a.MakeReview, mock.Anything, mock.Anything).Return(Review{}, nil)
	env.OnActivity(a.Land, mock.Anything, mock.Anything).Return(LandResult{Landed: true}, nil)
	env.OnActivity(a.CloseEscalations, mock.Anything, mock.Anything).Return(2, nil)
	env.ExecuteWorkflow(FlakeLockUpdate)
	require.NoError(t, env.GetWorkflowError())
	var res UpdateResult
	require.NoError(t, env.GetWorkflowResult(&res))
	require.Equal(t, 2, res.Closed)
}

func TestEscalateUpdatesSameProblem(t *testing.T) {
	issues := &fakeIssues{open: []ghapp.Issue{{Number: 7, Body: "x " + keyMarker("openscad-unstable-tests") + " y"}}}
	acts := &Activities{Issues: issues}
	refs, err := acts.Escalate(context.Background(), EscalateRequest{Base: "0123456789abcdef", Inputs: []string{"nixpkgs"},
		Escalations: []Escalation{
			{Key: "openscad-unstable-tests", Title: "openscad fails its tests"},
			{Key: "incus-qemuimage-guard", Title: "incus guard breaks evaluation", ProposedChange: "disabledModules = [ ... ];",
				UpstreamDraft: "mkRemovedOptionModule under system.build fails"},
		},
		Allowed: []Commit{{"aaaaaaaaaaaa1", "talos: rename foo"}}, Model: "Claude Sonnet 5.5"})
	require.NoError(t, err)
	require.Equal(t, []int{7}, issues.updated, "the open issue for the same problem is updated")
	require.Len(t, issues.created, 1)
	require.True(t, refs[1].Created)
	body := issues.created[0].Body
	require.Contains(t, body, keyMarker("incus-qemuimage-guard"))
	require.Contains(t, body, "disabledModules = [ ... ];")
	require.Contains(t, body, "the bot never files upstream")
	require.Contains(t, body, "talos: rename foo")
	require.Equal(t, "Flake update needs you: incus guard breaks evaluation", issues.created[0].Title)

	n, err := acts.CloseEscalations(context.Background(), "resolved")
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, []int{7}, issues.closed)
}

func TestParseEscalations(t *testing.T) {
	list, err := parseEscalations(`{"title":"Openscad: tests fail!"}`)
	require.NoError(t, err)
	require.Equal(t, "openscad-tests-fail", list[0].Key)
	_, err = parseEscalations(`not json`)
	require.Error(t, err)
	list, err = parseEscalations("  ")
	require.NoError(t, err)
	require.Empty(t, list)
}

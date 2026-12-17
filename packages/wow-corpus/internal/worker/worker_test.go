package worker

import (
	"encoding/json"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/fake"
)

func TestWorkflow(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()
	st := blob.NewMemory()
	web := fake.GameWeb()
	// The forum and Warcraft Tavern answer nothing (404): empty sources.
	a := &Activities{Store: st, Limits: Limits{WagoMax: 100, ForumsMax: 10, TavernMax: 10}, Transport: web,
		Now: func() time.Time { return time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC) }, Status: NewStatus(nil)}
	env.RegisterActivity(a)
	env.ExecuteWorkflow(WowCorpusUpdate)
	if !env.IsWorkflowCompleted() {
		t.Fatal("not completed")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var res Result
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatal(err)
	}
	var snap SnapshotResult
	json.Unmarshal(res.Results["snapshot"], &snap)
	var idx IndexResult
	json.Unmarshal(res.Results["index"], &idx)
	if len(snap.Taken) != 3 || len(idx.Built) != 2 || len(res.Errors) != 0 {
		t.Fatalf("snapshot %+v index %+v errors %v", snap, idx, res.Errors)
	}
	if s := a.Status.Stages["tag"]; s.LastSuccess.IsZero() || s.Error != "" {
		t.Fatalf("status %+v", s)
	}
	if ok, _ := st.Exists(t.Context(), statusKey); !ok {
		t.Fatal("no status.json")
	}
}

func TestWorkflowStageFailure(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()
	web := fake.New() // wago.tools answers 404: detect fails, the rest run
	a := &Activities{Store: blob.NewMemory(), Limits: Limits{WagoMax: 10}, Transport: web, Status: NewStatus(nil)}
	env.RegisterActivity(a)
	env.ExecuteWorkflow(WowCorpusUpdate)
	if env.GetWorkflowError() == nil {
		t.Fatal("want a failed run")
	}
	if s := a.Status.Stages["detect"]; s.Error == "" {
		t.Fatalf("detect status %+v", s)
	}
	if s := a.Status.Stages["tag"]; s.LastSuccess.IsZero() {
		t.Fatalf("tag did not run after detect failed: %+v", s)
	}
}

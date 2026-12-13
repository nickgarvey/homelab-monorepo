package browsemcp

import (
	"context"
	"errors"
	"fmt"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	"homelab/agents/internal/browse"
)

// TaskQueue is agents-worker's main queue, where BrowseTask runs.
const TaskQueue = "agents"

// runTimeout bounds a BrowseTask: an hour of waiting for a run slot, the
// longest run, and the sandbox around it.
const runTimeout = 2 * time.Hour

// Temporal runs tasks as BrowseTask workflows.
type Temporal struct {
	Client client.Client
}

func (t *Temporal) Start(ctx context.Context, id string, in browse.Input) error {
	_, err := t.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:                       browse.WorkflowID(id),
		TaskQueue:                TaskQueue,
		WorkflowExecutionTimeout: runTimeout,
		WorkflowIDReusePolicy:    enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
	}, "BrowseTask", in)
	return err
}

func (t *Temporal) Wait(ctx context.Context, id string, wait time.Duration) (Status, error) {
	wid := browse.WorkflowID(id)
	wctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var res browse.Result
	err := t.Client.GetWorkflow(wctx, wid, "").Get(wctx, &res)
	if err != nil && wctx.Err() != nil && ctx.Err() == nil {
		// Still going: say whether it runs or waits for a slot.
		return t.describe(ctx, id)
	}
	st, derr := t.describe(ctx, id)
	if derr != nil {
		return Status{}, derr
	}
	if err == nil {
		st.State, st.Result = Done, &res
		return st, nil
	}
	var nf *serviceerror.NotFound
	var app *temporal.ApplicationError
	var canceled *temporal.CanceledError
	var timeout *temporal.TimeoutError
	switch {
	case errors.As(err, &nf):
		return Status{}, fmt.Errorf("no task %s", id)
	case errors.As(err, &canceled):
		st.State = Cancelled
	case errors.As(err, &app) && app.Type() == browse.ErrTypeTimedOut:
		st.State, st.Error = TimedOut, app.Error()
	case errors.As(err, &timeout):
		st.State, st.Error = TimedOut, "the task as a whole ran out of time (it may have waited long for a free browser)"
	case errors.As(err, &app):
		st.State, st.Error = Failed, app.Error()
	default:
		st.State, st.Error = Failed, err.Error()
	}
	return st, nil
}

// describe returns the task's start time and, while it runs, whether
// BrowseRun has started (running) or waits for a slot (queued).
func (t *Temporal) describe(ctx context.Context, id string) (Status, error) {
	d, err := t.Client.DescribeWorkflowExecution(ctx, browse.WorkflowID(id), "")
	var nf *serviceerror.NotFound
	if errors.As(err, &nf) {
		return Status{}, fmt.Errorf("no task %s", id)
	}
	if err != nil {
		return Status{}, err
	}
	info := d.GetWorkflowExecutionInfo()
	st := Status{State: Running, Started: info.GetStartTime().AsTime()}
	for _, pa := range d.GetPendingActivities() {
		if pa.GetActivityType().GetName() == "BrowseRun" &&
			pa.GetState() == enumspb.PENDING_ACTIVITY_STATE_SCHEDULED && pa.GetAttempt() <= 1 {
			st.State = Queued
		}
	}
	return st, nil
}

func (t *Temporal) Cancel(ctx context.Context, id string) error {
	err := t.Client.CancelWorkflow(ctx, browse.WorkflowID(id), "")
	var nf *serviceerror.NotFound
	if errors.As(err, &nf) {
		return fmt.Errorf("no task %s", id)
	}
	return err
}

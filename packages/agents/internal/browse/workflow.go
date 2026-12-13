package browse

import (
	"context"
	"errors"
	"fmt"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// RunQueue is the task queue of BrowseRun alone, polled by a worker that
// runs at most MaxRunning at once: the browser-sessions MCP allows 10
// sessions in all (fewer when lydia is short of memory or disk), shared with
// every other client, so 2 are left for them. Tasks over that wait
// their turn. Everything else runs on the worker's main queue.
const (
	RunQueue   = "browse-run"
	MaxRunning = 8
)

// queueWait bounds how long a task waits for a free run slot.
const queueWait = time.Hour

// BrowseTask runs one browse task and returns its Result. The workflow ID is
// WorkflowID(id). BrowseRun is tried twice, so a worker restart mid-run
// starts the task again in a new sandbox; pi failing or timing out is not
// retried. Whatever happens, cancellation included, BrowseCleanup then
// deletes the task's sandboxes.
func BrowseTask(ctx workflow.Context, in Input) (res Result, err error) {
	id := IDFromWorkflowID(workflow.GetInfo(ctx).WorkflowExecution.ID)
	if id == "" {
		return res, temporal.NewNonRetryableApplicationError(
			"the workflow ID is not browse/<task id>", ErrTypeInvalid, nil)
	}
	if err := in.Validate(); err != nil {
		return res, temporal.NewNonRetryableApplicationError(err.Error(), ErrTypeInvalid, nil)
	}
	defer func() {
		// Outside the workflow's context, so a cancelled task still cleans up.
		dctx, cancel := workflow.NewDisconnectedContext(ctx)
		defer cancel()
		cctx := workflow.WithActivityOptions(dctx, workflow.ActivityOptions{
			StartToCloseTimeout: 3 * time.Minute,
			RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 10,
				NonRetryableErrorTypes: []string{ErrTypeInvalid}},
		})
		var deleted []string
		if cerr := workflow.ExecuteActivity(cctx, (*Activities).BrowseCleanup, id).Get(cctx, &deleted); cerr != nil {
			workflow.GetLogger(ctx).Error("Deleting the task's sandboxes failed; SandboxReaper will", "error", cerr)
		}
	}()

	rctx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		TaskQueue:              RunQueue,
		ScheduleToStartTimeout: queueWait,
		// Creating the sandbox (up to its ready timeout, 5 min), pi, and
		// uploading what it left (a gigabyte or two over the LAN).
		StartToCloseTimeout: in.Timeout() + 40*time.Minute,
		HeartbeatTimeout:    time.Minute,
		WaitForCancellation: true,
		RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 2,
			NonRetryableErrorTypes: []string{ErrTypeInvalid, ErrTypePiFailed, ErrTypeTimedOut}},
	})
	err = workflow.ExecuteActivity(rctx, (*Activities).BrowseRun, RunInput{ID: id, Input: in}).Get(rctx, &res)
	if ctx.Err() != nil {
		// Cancelled: end as cancelled, not with the activity's error.
		return res, ctx.Err()
	}
	return res, err
}

// BrowseOrphans deletes browse-task sandboxes whose BrowseTask is not
// running: left by a workflow whose cleanup failed, or that was terminated.
// SandboxReaper calls it every hour.
func (a *Activities) BrowseOrphans(ctx context.Context) ([]string, error) {
	g := a.Session.Gateway
	sbs, err := g.List(ctx, ManagedByLabel+"="+ManagedBy)
	if err != nil {
		return nil, fmt.Errorf("listing browse-task sandboxes: %w", err)
	}
	running := map[string]bool{}
	var deleted []string
	for _, sb := range sbs {
		id := sb.Labels[TaskLabel]
		live, seen := running[id]
		if !seen && ValidID(id) == nil {
			live, err = a.taskRunning(ctx, id)
			if err != nil {
				return deleted, err
			}
			running[id] = live
		}
		if live {
			continue
		}
		if err := g.Delete(ctx, sb.Name); err != nil {
			return deleted, fmt.Errorf("deleting %s: %w", sb.Name, err)
		}
		deleted = append(deleted, sb.Name)
	}
	return deleted, nil
}

func (a *Activities) taskRunning(ctx context.Context, id string) (bool, error) {
	if a.Client == nil {
		return true, nil
	}
	d, err := a.Client.DescribeWorkflowExecution(ctx, WorkflowID(id), "")
	var nf *serviceerror.NotFound
	if errors.As(err, &nf) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("describing %s: %w", WorkflowID(id), err)
	}
	return d.GetWorkflowExecutionInfo().GetStatus() == enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, nil
}

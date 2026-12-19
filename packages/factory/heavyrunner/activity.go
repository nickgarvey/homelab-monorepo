package heavyrunner

import (
	"context"
	"errors"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

// TaskQueue is the heavy runner's Temporal task queue, shared by every host
// that runs a heavy-runner worker.
const TaskQueue = "factory-heavy"

// ErrTypeBadRequest is the error type of a request no retry can fix.
const ErrTypeBadRequest = "FactoryHeavyBadRequest"

// Activities are the heavy runner's Temporal activities. Stage execution
// (ait nix-eWI6l.3.7) calls HeavyStage with a heartbeat timeout of a few
// minutes, so a stage whose worker died is retried; RunStage is safe to
// rerun.
type Activities struct {
	Runner *Runner
}

// HeavyStage runs one stage attempt in the VM.
func (a *Activities) HeavyStage(ctx context.Context, req StageRequest) (StageResult, error) {
	res, err := a.Runner.RunStage(ctx, req, func(d any) { activity.RecordHeartbeat(ctx, d) })
	if errors.Is(err, ErrBadRequest) {
		return res, temporal.NewNonRetryableApplicationError(err.Error(), ErrTypeBadRequest, err)
	}
	return res, err
}

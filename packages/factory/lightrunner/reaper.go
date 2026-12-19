package lightrunner

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// DefaultReapGrace: how old a sandbox whose run is unknown must be before
// Reap deletes it.
const DefaultReapGrace = 15 * time.Minute

// RunState is what Reap needs to know about a run.
type RunState int

const (
	// RunUnknown: there is no record of the run.
	RunUnknown RunState = iota
	// RunActive: the run has not ended; its sandboxes are kept.
	RunActive
	// RunFinished: the run ended (landed, dropped, cancelled or failed).
	RunFinished
)

func (s RunState) String() string {
	switch s {
	case RunActive:
		return "active"
	case RunFinished:
		return "finished"
	}
	return "unknown"
}

// RunLookup tells Reap whether a run is still going, such as from its
// FactoryRun workflow.
type RunLookup interface {
	RunState(ctx context.Context, run string) (RunState, error)
}

// Reaped is one sandbox Reap deleted.
type Reaped struct {
	Sandbox string
	Run     string
	// Why: the run's state, or "no run label".
	Why string
}

// Reap is the backstop for EndRun: it deletes the runner's sandboxes whose
// run has finished, and those whose run is unknown or that name no valid
// run once they are older than the reap grace. A run whose state cannot be
// read keeps its sandboxes this time; the error is returned after the rest
// are done.
func (r *Runner) Reap(ctx context.Context, runs RunLookup) ([]Reaped, error) {
	sbs, err := r.Gateway.List(ctx, ManagedByLabel+"="+ManagedBy)
	if err != nil {
		return nil, fmt.Errorf("listing the runner's sandboxes: %w", err)
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	grace := r.ReapGrace
	if grace <= 0 {
		grace = DefaultReapGrace
	}

	states := map[string]RunState{}
	var reaped []Reaped
	var errs []error
	for _, sb := range sbs {
		run := sb.Labels[RunLabel]
		why := "no run label"
		if ValidRunID(run) == nil {
			st, seen := states[run]
			if !seen {
				st, err = runs.RunState(ctx, run)
				if err != nil {
					errs = append(errs, fmt.Errorf("run %s: %w", run, err))
					continue
				}
				states[run] = st
			}
			if st == RunActive {
				continue
			}
			why = "run " + st.String()
			if st == RunFinished {
				if err := r.reap(ctx, sb, run, why, &reaped); err != nil {
					errs = append(errs, err)
				}
				continue
			}
		}
		if now().Sub(sb.CreatedAt) < grace {
			continue
		}
		if err := r.reap(ctx, sb, run, why, &reaped); err != nil {
			errs = append(errs, err)
		}
	}
	return reaped, errors.Join(errs...)
}

func (r *Runner) reap(ctx context.Context, sb Sandbox, run, why string, reaped *[]Reaped) error {
	if err := r.Gateway.Delete(ctx, sb.Name); err != nil {
		return fmt.Errorf("deleting %s: %w", sb.Name, err)
	}
	*reaped = append(*reaped, Reaped{Sandbox: sb.Name, Run: run, Why: why})
	return nil
}

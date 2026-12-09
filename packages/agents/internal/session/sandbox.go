package session

import (
	"context"
	"errors"
	"fmt"
	"time"

	"homelab/agents/internal/desired"
	"homelab/agents/internal/gateway"
	"homelab/agents/internal/store"
)

type EnsureInput struct {
	Conversation
}

type EnsureResult struct {
	Sandbox string
	// Created is true when the sandbox is new, so the next turn is primed.
	Created bool
	// IdleTimeoutSeconds is the type's session.idleTimeoutSeconds, after
	// which the workflow stops the sandbox.
	IdleTimeoutSeconds int
	// Wakeups: the type has wake-ups, so each turn is followed by
	// CollectOutbox.
	Wakeups bool
}

// EnsureSandbox makes the conversation's sandbox ready for a turn, deciding
// from its session row:
//   - running, same type version, and Ready on the gateway: nothing to do;
//   - stopped (or running but found stopped), same type version: start it;
//     pi resumes its own session, so the turn is not primed;
//   - anything else (no row, a different type version, a sandbox that is
//     gone or in phase Error, a failed start, a start that is not usable
//     within the ready timeout): delete the old sandbox, record a new
//     generation as creating, create it; the turn is primed.
//
// A row left in creating or starting by a failed attempt is carried on with.
func (a *Activities) EnsureSandbox(ctx context.Context, in EnsureInput) (EnsureResult, error) {
	if err := in.validate(); err != nil {
		return EnsureResult{}, err
	}
	t, err := a.AgentType(in.Type)
	if err != nil {
		return EnsureResult{}, err
	}
	res, err := a.ensure(ctx, in, t)
	res.IdleTimeoutSeconds = t.Session.IdleTimeoutSeconds
	res.Wakeups = t.Session.DefaultWakeupSeconds > 0
	return res, err
}

func (a *Activities) ensure(ctx context.Context, in EnsureInput, t desired.Type) (EnsureResult, error) {
	row, err := a.Store.Session(ctx, in.Type, in.Conversation.Conversation)
	if err != nil {
		return EnsureResult{}, err
	}
	if row != nil && row.TypeVersion == t.Version {
		switch row.State {
		case store.Running, store.Stopped, store.Starting:
			ok, err := a.resume(ctx, row)
			if err != nil {
				return EnsureResult{}, err
			}
			if ok {
				return EnsureResult{Sandbox: row.Sandbox}, nil
			}
		case store.Creating:
			return a.create(ctx, in.Conversation, row)
		}
	}
	if err := a.retire(ctx, row); err != nil {
		return EnsureResult{}, err
	}
	row, err = a.Store.NewGeneration(ctx, in.Type, in.Conversation.Conversation, t.Version)
	if err != nil {
		return EnsureResult{}, err
	}
	return a.create(ctx, in.Conversation, row)
}

// resume makes the row's existing sandbox ready, starting it if it is
// stopped. It returns false when the sandbox cannot be used (gone, in phase
// Error, not usable within the ready timeout, or the row was claimed by the
// reaper), so a new one is needed.
func (a *Activities) resume(ctx context.Context, row *store.Session) (bool, error) {
	sb, err := a.Gateway.Get(ctx, row.Sandbox)
	if errors.Is(err, gateway.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch sb.Phase {
	case gateway.PhaseError, gateway.PhaseDeleting:
		return false, nil
	case gateway.PhaseReady:
		if row.State != store.Running {
			// Started by an earlier attempt that failed before recording it.
			if ok, err := a.Store.Transition(ctx, row.Type, row.Conversation, row.Sandbox,
				[]store.State{store.Stopped, store.Starting}, store.Running); err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	}

	// Claim the row first: the reaper deletes only rows still stopped.
	ok, err := a.Store.Transition(ctx, row.Type, row.Conversation, row.Sandbox,
		[]store.State{store.Running, store.Stopped, store.Starting}, store.Starting)
	if err != nil || !ok {
		return false, err
	}
	if sb.Phase == gateway.PhaseStopped || sb.Phase == gateway.PhaseStopping {
		if err := a.Gateway.Start(ctx, row.Sandbox); errors.Is(err, gateway.ErrNotFound) {
			return false, nil
		} else if err != nil {
			return false, err
		}
	}
	if err := a.waitUsable(ctx, row.Sandbox); unusable(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return a.Store.Transition(ctx, row.Type, row.Conversation, row.Sandbox,
		[]store.State{store.Starting}, store.Running)
}

// create creates the row's sandbox (it may already exist, from an earlier
// attempt) and waits until it takes commands.
func (a *Activities) create(ctx context.Context, c Conversation, row *store.Session) (EnsureResult, error) {
	t, err := a.AgentType(c.Type)
	if err != nil {
		return EnsureResult{}, err
	}
	err = a.Gateway.Create(ctx, row.Sandbox, TypeSpec(c.Type, t, map[string]string{
		ManagedByLabel:    ManagedBy,
		ConversationLabel: store.ConversationHash(c.Type, c.Conversation),
	}))
	if err != nil {
		return EnsureResult{}, fmt.Errorf("creating %s: %w", row.Sandbox, err)
	}
	if err := a.waitUsable(ctx, row.Sandbox); err != nil {
		// A sandbox that fails as it starts, or does not become usable in
		// time, is deleted and fails the activity; the retry finds the row
		// deleted and makes another.
		if errors.Is(err, gateway.ErrLost) || errors.Is(err, errNotUsable) {
			if rerr := a.retire(ctx, row); rerr != nil {
				return EnsureResult{}, rerr
			}
		}
		return EnsureResult{}, fmt.Errorf("waiting for %s: %w", row.Sandbox, err)
	}
	ok, err := a.Store.Transition(ctx, row.Type, row.Conversation, row.Sandbox,
		[]store.State{store.Creating}, store.Running)
	if err != nil {
		return EnsureResult{}, err
	}
	if !ok {
		return EnsureResult{}, fmt.Errorf("session row for %s changed while it was created", row.Sandbox)
	}
	return EnsureResult{Sandbox: row.Sandbox, Created: true}, nil
}

// TypeSpec is the spec of a sandbox of agent type name: the type's image,
// policy, providers, env and resources, the given gateway labels, and the
// type on its pod (TypePodLabel), which gives it its SPIFFE ID.
func TypeSpec(name string, t desired.Type, labels map[string]string) gateway.Spec {
	return gateway.Spec{
		Image:     t.Image.Ref,
		Command:   t.Image.Cmd,
		Policy:    t.Policy.Spec,
		Providers: t.Providers,
		Env:       t.Env,
		CPU:       t.Resources.CPU,
		Memory:    t.Resources.Memory,
		Labels:    labels,
		PodLabels: map[string]string{TypePodLabel: name},
	}
}

// WaitUsable waits up to the ready timeout for the sandbox to be Ready and
// to run a command. Not getting there in time is an error wrapping
// gateway.ErrLost.
func (a *Activities) WaitUsable(ctx context.Context, name string) error {
	err := a.waitUsable(ctx, name)
	if errors.Is(err, errNotUsable) {
		return fmt.Errorf("%w: %w", gateway.ErrLost, err)
	}
	return err
}

// errNotUsable: the sandbox did not take commands within the ready timeout.
// It counts as lost, so a sandbox that never comes up is replaced instead of
// being waited on again by every later message.
var errNotUsable = errors.New("not usable within the ready timeout")

// unusable reports whether waitUsable's error means the sandbox has to be
// replaced.
func unusable(err error) bool {
	return errors.Is(err, gateway.ErrNotFound) || errors.Is(err, gateway.ErrLost) || errors.Is(err, errNotUsable)
}

// waitUsable waits for the sandbox to be Ready and then to run a command:
// exec can be refused for a moment after the phase turns Ready. Running out
// of the ready timeout, while the caller's own context is still live, is
// errNotUsable.
func (a *Activities) waitUsable(parent context.Context, name string) error {
	err := a.waitUsableWithin(parent, name)
	if err != nil && errors.Is(err, context.DeadlineExceeded) && parent.Err() == nil {
		return fmt.Errorf("%w: %w", errNotUsable, err)
	}
	return err
}

func (a *Activities) waitUsableWithin(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, a.readyTimeout())
	defer cancel()
	if err := a.Gateway.WaitReady(ctx, name); err != nil {
		return err
	}
	for {
		res, err := a.Gateway.Exec(ctx, name, []string{"true"})
		if err == nil && res.ExitCode == 0 {
			return nil
		}
		if errors.Is(err, gateway.ErrNotFound) || errors.Is(err, gateway.ErrLost) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s is Ready but exec fails (%v): %w", name, err, ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

// retire deletes the row's sandbox, if it has one that is not deleted yet,
// and marks the row deleted. The row is moved to deleting first, so a crash
// in between leaves it for the reaper's stuck-deletion sweep.
func (a *Activities) retire(ctx context.Context, row *store.Session) error {
	if row == nil || row.State == store.Deleted {
		return nil
	}
	ok, err := a.Store.Transition(ctx, row.Type, row.Conversation, row.Sandbox,
		[]store.State{row.State}, store.Deleting)
	if err != nil {
		return err
	}
	if !ok {
		// Moved under us (the reaper): read it again and go from there.
		fresh, err := a.Store.Session(ctx, row.Type, row.Conversation)
		if err != nil {
			return err
		}
		if fresh == nil || fresh.Sandbox != row.Sandbox || fresh.State == store.Deleted {
			return nil
		}
		if fresh.State != store.Deleting {
			return a.retire(ctx, fresh)
		}
	}
	return a.DeleteSandbox(ctx, SandboxRef{Conversation: Conversation{row.Type, row.Conversation}, Sandbox: row.Sandbox})
}

// SandboxRef names one sandbox of a conversation.
type SandboxRef struct {
	Conversation
	Sandbox string
}

// DeleteSandbox deletes the sandbox, and so its PVC, and marks its row
// deleted if the row is in deleting and still names it. Callers move the row
// to deleting first; an orphan has no row.
func (a *Activities) DeleteSandbox(ctx context.Context, in SandboxRef) error {
	if err := a.Gateway.Delete(ctx, in.Sandbox); err != nil {
		return fmt.Errorf("deleting %s: %w", in.Sandbox, err)
	}
	_, err := a.Store.Transition(ctx, in.Type, in.Conversation.Conversation, in.Sandbox,
		[]store.State{store.Deleting}, store.Deleted)
	return err
}

// StopSandbox marks the row stopped and stops the sandbox, keeping its PVC.
// A row that has moved on (deleting, deleted, a newer generation) is left
// alone.
func (a *Activities) StopSandbox(ctx context.Context, in SandboxRef) error {
	ok, err := a.Store.Transition(ctx, in.Type, in.Conversation.Conversation, in.Sandbox,
		[]store.State{store.Running, store.Starting, store.Creating}, store.Stopped)
	if err != nil {
		return err
	}
	if !ok {
		row, err := a.Store.Session(ctx, in.Type, in.Conversation.Conversation)
		if err != nil {
			return err
		}
		if row == nil || row.Sandbox != in.Sandbox || row.State != store.Stopped {
			return nil
		}
	}
	if err := a.Gateway.Stop(ctx, in.Sandbox); err != nil {
		return fmt.Errorf("stopping %s: %w", in.Sandbox, err)
	}
	return nil
}

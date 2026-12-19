package lightrunner

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"homelab/factory/harness"
)

// Labels on every sandbox the runner creates. Reap and EndRun select on
// them; agents-worker's reaper leaves sandboxes without its own managed-by
// alone.
const (
	ManagedByLabel = "managed-by"
	ManagedBy      = "factory-light-runner"
	RunLabel       = "factory-run"
	WorkerLabel    = "factory-worker"
	// FreshLabel is "true" on a sandbox made for a single stage.
	FreshLabel = "factory-fresh"
)

// TypePodLabel carries the agent type on the sandbox's pod, which gives the
// sandbox its SPIFFE ID, spiffe://home.garvey.sh/agent/<type>/<sandbox-id>
// (k8s/vendor/spire/values.yaml), and so its litellm key.
const TypePodLabel = "agents.garvey.sh/type"

const (
	// DefaultReadyTimeout bounds waiting for a created or started sandbox
	// to take commands (a cold volume attach and an image pull included).
	DefaultReadyTimeout = 5 * time.Minute
	// DefaultDeleteTimeout bounds waiting for a deleted sandbox to be gone
	// before one of the same name is made again (about 20s in practice).
	DefaultDeleteTimeout = 2 * time.Minute
)

var (
	// A run ID is also a gateway label value.
	runIDRe  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,61}[A-Za-z0-9])?$`)
	workerRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

// ValidRunID checks a run ID: 1-63 of [A-Za-z0-9._-], starting and ending
// with a letter or digit, so it can be a label value.
func ValidRunID(run string) error {
	if !runIDRe.MatchString(run) {
		return fmt.Errorf("run ID %q: want 1-63 of [A-Za-z0-9._-], starting and ending with a letter or digit", run)
	}
	return nil
}

// Stage names the sandbox one stage runs in.
type Stage struct {
	Run string
	// Worker is the definition's worker name (factory/workers/<name>), whose
	// agent type is TypeName(Worker).
	Worker string
	// Image is the exact image from the run's resolved definition; empty
	// uses the agent type's published image.
	Image string
	// Fresh: the stage gets a sandbox of its own, deleted by End, instead of
	// the worker's sandbox for the run (x-homelab.freshSandbox).
	Fresh bool
	// Key tells a fresh stage's sandbox apart from the worker's others in the
	// run, such as "cold_read/2" for the second visit. Required with Fresh.
	// Beginning the same key again replaces its sandbox.
	Key string
}

func (s Stage) validate() error {
	if err := ValidRunID(s.Run); err != nil {
		return err
	}
	if !workerRe.MatchString(s.Worker) {
		return fmt.Errorf("worker %q: want lowercase kebab-case", s.Worker)
	}
	if s.Fresh && s.Key == "" {
		return errors.New("a fresh stage needs a key")
	}
	if !s.Fresh && s.Key != "" {
		return errors.New("only a fresh stage takes a key")
	}
	return nil
}

// SandboxName is the stage's sandbox: fw-<hash of run and worker> for a
// worker's run sandbox, ff-<hash of run, worker and key> for a fresh one.
// 15 characters, within the gateway's 19.
func SandboxName(s Stage) string {
	in, prefix := s.Run+"\x00"+s.Worker, "fw-"
	if s.Fresh {
		in, prefix = in+"\x00"+s.Key, "ff-"
	}
	sum := sha256.Sum256([]byte(in))
	return prefix + strings.ToLower(base32.StdEncoding.EncodeToString(sum[:])[:12])
}

// Lease is a sandbox ready for a stage.
type Lease struct {
	Sandbox string
	// New: the sandbox was made for this stage, so /sandbox holds only what
	// the image seeds: no workspace and no pi session. A worker's run
	// sandbox is new at its first stage, and again if the old one was lost.
	New bool
}

// Runner manages the light runner's sandboxes in one gateway workspace.
// Its methods are safe to repeat, so they can be Temporal activities. Stages
// of one worker in one run must not overlap.
type Runner struct {
	Gateway Gateway
	Types   TypeSource
	// ReadyTimeout and DeleteTimeout: the defaults if zero.
	ReadyTimeout  time.Duration
	DeleteTimeout time.Duration
	// PollInterval is how often the runner polls the gateway while it waits;
	// one second if zero.
	PollInterval time.Duration
	// ReapGrace keeps a sandbox whose run is unknown until it is this old,
	// in case the run's record is not visible yet; DefaultReapGrace if zero.
	ReapGrace time.Duration
	// Now is the clock Reap uses; time.Now if nil.
	Now func() time.Time

	// Paths are where stages work in the sandbox; harness.LightPaths if
	// zero.
	Paths harness.Paths
	// Pi is pi's executable in the sandbox; "pi" if empty.
	Pi string
	// HeartbeatEvery is how often ExecStage's heartbeat is called while pi
	// runs; 30 seconds if zero.
	HeartbeatEvery time.Duration
}

// Begin makes the stage's sandbox ready to run commands.
//
// For a worker's run sandbox: create it if it does not exist, start it if
// it is stopped, use it if it is running. A sandbox that is lost (phase
// Error, being deleted, or not taking commands within the ready timeout) is
// deleted and made again, and the lease says New.
//
// For a fresh stage: delete any sandbox an earlier attempt at the same key
// left, and create a new one.
func (r *Runner) Begin(ctx context.Context, s Stage) (Lease, error) {
	if err := s.validate(); err != nil {
		return Lease{}, err
	}
	name := SandboxName(s)
	if s.Fresh {
		if err := r.remove(ctx, name); err != nil {
			return Lease{}, err
		}
		return r.create(ctx, name, s)
	}

	sb, err := r.Gateway.Get(ctx, name)
	if errors.Is(err, ErrNotFound) {
		return r.create(ctx, name, s)
	}
	if err != nil {
		return Lease{}, err
	}
	if sb.Labels[RunLabel] != s.Run || sb.Labels[WorkerLabel] != s.Worker {
		return Lease{}, fmt.Errorf("sandbox %s belongs to run %q worker %q, not run %q worker %q",
			name, sb.Labels[RunLabel], sb.Labels[WorkerLabel], s.Run, s.Worker)
	}
	err = r.resume(ctx, sb)
	if lost(err) {
		if err := r.remove(ctx, name); err != nil {
			return Lease{}, err
		}
		return r.create(ctx, name, s)
	}
	if err != nil {
		return Lease{}, err
	}
	return Lease{Sandbox: name}, nil
}

// resume starts a stopped sandbox and waits until it takes commands.
func (r *Runner) resume(ctx context.Context, sb *Sandbox) error {
	switch sb.Phase {
	case PhaseError, PhaseDeleting:
		return fmt.Errorf("%s: phase %s: %w", sb.Name, sb.Phase, ErrLost)
	case PhaseStopping:
		// The gateway refuses to start a sandbox until it has stopped.
		if err := r.waitPhase(ctx, sb.Name, PhaseStopped); err != nil {
			return err
		}
		fallthrough
	case PhaseStopped:
		if err := r.Gateway.Start(ctx, sb.Name); err != nil {
			return fmt.Errorf("starting %s: %w", sb.Name, err)
		}
	}
	return r.waitUsable(ctx, sb.Name)
}

// create creates the stage's sandbox (it may exist already, from an
// earlier attempt) and waits until it takes commands. One that does not is
// deleted, so the next attempt starts clean.
func (r *Runner) create(ctx context.Context, name string, s Stage) (Lease, error) {
	typ := TypeName(s.Worker)
	t, err := r.Types.AgentType(typ)
	if err != nil {
		return Lease{}, err
	}
	image := s.Image
	if image == "" {
		image = t.Image
	}
	labels := map[string]string{ManagedByLabel: ManagedBy, RunLabel: s.Run, WorkerLabel: s.Worker}
	if s.Fresh {
		labels[FreshLabel] = "true"
	}
	err = r.Gateway.Create(ctx, name, Spec{
		Image:     image,
		Command:   t.Cmd,
		Policy:    t.Policy,
		Providers: t.Providers,
		Env:       t.Env,
		CPU:       t.CPU,
		Memory:    t.Memory,
		Labels:    labels,
		PodLabels: map[string]string{TypePodLabel: typ},
	})
	if err != nil {
		return Lease{}, fmt.Errorf("creating %s: %w", name, err)
	}
	if err := r.waitUsable(ctx, name); err != nil {
		if lost(err) && ctx.Err() == nil {
			if rerr := r.Gateway.Delete(ctx, name); rerr != nil {
				err = errors.Join(err, fmt.Errorf("deleting it: %w", rerr))
			}
		}
		return Lease{}, fmt.Errorf("waiting for %s: %w", name, err)
	}
	return Lease{Sandbox: name, New: true}, nil
}

// End is the end of the stage: the worker's run sandbox is stopped, which
// keeps /sandbox and releases its compute; a fresh stage's is deleted.
func (r *Runner) End(ctx context.Context, s Stage) error {
	if err := s.validate(); err != nil {
		return err
	}
	name := SandboxName(s)
	if s.Fresh {
		if err := r.Gateway.Delete(ctx, name); err != nil {
			return fmt.Errorf("deleting %s: %w", name, err)
		}
		return nil
	}
	if err := r.Gateway.Stop(ctx, name); err != nil {
		return fmt.Errorf("stopping %s: %w", name, err)
	}
	return nil
}

// EndRun deletes every sandbox of the run, and so their volumes, and
// returns their names.
func (r *Runner) EndRun(ctx context.Context, run string) ([]string, error) {
	if err := ValidRunID(run); err != nil {
		return nil, err
	}
	sbs, err := r.Gateway.List(ctx, ManagedByLabel+"="+ManagedBy+","+RunLabel+"="+run)
	if err != nil {
		return nil, fmt.Errorf("listing run %s's sandboxes: %w", run, err)
	}
	var deleted []string
	for _, sb := range sbs {
		if err := r.Gateway.Delete(ctx, sb.Name); err != nil {
			return deleted, fmt.Errorf("deleting %s: %w", sb.Name, err)
		}
		deleted = append(deleted, sb.Name)
	}
	return deleted, nil
}

// errNotUsable: the sandbox did not take commands within the ready timeout.
var errNotUsable = errors.New("not usable within the ready timeout")

// lost reports whether the sandbox has to be replaced.
func lost(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, ErrLost) || errors.Is(err, errNotUsable)
}

// waitUsable waits for the sandbox to be Ready and then to run a command:
// exec can be refused for a moment after the phase turns Ready. Running out
// of the ready timeout while the caller's context is live is errNotUsable.
func (r *Runner) waitUsable(parent context.Context, name string) error {
	ctx, cancel := context.WithTimeout(parent, r.readyTimeout())
	defer cancel()
	err := r.waitUsableWithin(ctx, name)
	if err != nil && errors.Is(err, context.DeadlineExceeded) && parent.Err() == nil {
		return fmt.Errorf("%w: %w", errNotUsable, err)
	}
	return err
}

func (r *Runner) waitUsableWithin(ctx context.Context, name string) error {
	if err := r.Gateway.WaitReady(ctx, name); err != nil {
		return err
	}
	for {
		res, err := r.Gateway.Exec(ctx, name, []string{"true"})
		if err == nil && res.ExitCode == 0 {
			return nil
		}
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrLost) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s is Ready but exec fails (%v): %w", name, err, ctx.Err())
		case <-time.After(r.pollInterval()):
		}
	}
}

// waitPhase waits, within the ready timeout, for the sandbox to reach
// phase. Leaving for Error or Deleting is ErrLost.
func (r *Runner) waitPhase(parent context.Context, name, phase string) error {
	ctx, cancel := context.WithTimeout(parent, r.readyTimeout())
	defer cancel()
	for {
		sb, err := r.Gateway.Get(ctx, name)
		if err != nil {
			return err
		}
		switch sb.Phase {
		case phase:
			return nil
		case PhaseError, PhaseDeleting:
			return fmt.Errorf("%s: phase %s: %w", name, sb.Phase, ErrLost)
		}
		select {
		case <-ctx.Done():
			if parent.Err() == nil {
				return fmt.Errorf("%w: %s still in phase %s", errNotUsable, name, sb.Phase)
			}
			return ctx.Err()
		case <-time.After(r.pollInterval()):
		}
	}
}

// remove deletes the sandbox and waits until it is gone, so one of the same
// name can be made.
func (r *Runner) remove(parent context.Context, name string) error {
	if err := r.Gateway.Delete(parent, name); err != nil {
		return fmt.Errorf("deleting %s: %w", name, err)
	}
	ctx, cancel := context.WithTimeout(parent, r.deleteTimeout())
	defer cancel()
	for {
		_, err := r.Gateway.Get(ctx, name)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s to be deleted: %w", name, ctx.Err())
		case <-time.After(r.pollInterval()):
		}
	}
}

func (r *Runner) readyTimeout() time.Duration {
	if r.ReadyTimeout > 0 {
		return r.ReadyTimeout
	}
	return DefaultReadyTimeout
}

func (r *Runner) deleteTimeout() time.Duration {
	if r.DeleteTimeout > 0 {
		return r.DeleteTimeout
	}
	return DefaultDeleteTimeout
}

func (r *Runner) pollInterval() time.Duration {
	if r.PollInterval > 0 {
		return r.PollInterval
	}
	return time.Second
}

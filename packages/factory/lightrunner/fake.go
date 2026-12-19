package lightrunner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// Fake is an in-memory Gateway for tests. Sandboxes change phase at once:
// Create and Start make them Ready, Stop makes them Stopped, Delete removes
// them. Tests set a sandbox's phase with SetPhase to play a lost one, Stuck
// to play one that never comes up, and Fail to make a call fail.
type Fake struct {
	mu        sync.Mutex
	Sandboxes map[string]*FakeSandbox
	// Calls records each mutating call and exec as "<method> <name>".
	Calls []string
	// Fail, keyed "<method> <name>", makes that call return the error.
	Fail map[string]error
	// Stuck: Create and Start leave these sandboxes in phase Starting.
	Stuck map[string]bool
	// Now gives new sandboxes their CreatedAt; time.Now if nil.
	Now func() time.Time
	// ExecFunc, if set, runs the commands Exec is given in a Ready sandbox
	// (LocalExec runs them on this machine); otherwise Exec succeeds with
	// no output.
	ExecFunc func(ctx context.Context, name string, argv []string) (ExecResult, error)
}

type FakeSandbox struct {
	Spec      Spec
	Phase     string
	CreatedAt time.Time
}

func NewFake() *Fake {
	return &Fake{Sandboxes: map[string]*FakeSandbox{}, Fail: map[string]error{}, Stuck: map[string]bool{}}
}

func (f *Fake) call(method, name string) error {
	f.Calls = append(f.Calls, method+" "+name)
	return f.Fail[method+" "+name]
}

func (f *Fake) started(name string) string {
	if f.Stuck[name] {
		return PhaseStarting
	}
	return PhaseReady
}

func (f *Fake) Create(_ context.Context, name string, spec Spec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("create", name); err != nil {
		return err
	}
	if _, err := Policy(spec.Policy); err != nil {
		return err
	}
	if _, ok := f.Sandboxes[name]; !ok {
		now := time.Now
		if f.Now != nil {
			now = f.Now
		}
		f.Sandboxes[name] = &FakeSandbox{Spec: spec, Phase: f.started(name), CreatedAt: now()}
	}
	return nil
}

func (f *Fake) Get(_ context.Context, name string) (*Sandbox, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sb, ok := f.Sandboxes[name]
	if !ok {
		return nil, fmt.Errorf("%s: %w", name, ErrNotFound)
	}
	return &Sandbox{Name: name, Phase: sb.Phase, Labels: sb.Spec.Labels, CreatedAt: sb.CreatedAt}, nil
}

func (f *Fake) Start(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("start", name); err != nil {
		return err
	}
	sb, ok := f.Sandboxes[name]
	if !ok {
		return fmt.Errorf("%s: %w", name, ErrNotFound)
	}
	if sb.Phase == PhaseStopped {
		sb.Phase = f.started(name)
	}
	return nil
}

func (f *Fake) Stop(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("stop", name); err != nil {
		return err
	}
	if sb, ok := f.Sandboxes[name]; ok && (sb.Phase == PhaseReady || sb.Phase == PhaseStarting) {
		sb.Phase = PhaseStopped
	}
	return nil
}

func (f *Fake) Delete(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("delete", name); err != nil {
		return err
	}
	delete(f.Sandboxes, name)
	return nil
}

func (f *Fake) List(_ context.Context, selector string) ([]Sandbox, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	want := map[string]string{}
	for _, kv := range strings.Split(selector, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			want[k] = v
		}
	}
	var out []Sandbox
	for name, sb := range f.Sandboxes {
		match := true
		for k, v := range want {
			if sb.Spec.Labels[k] != v {
				match = false
			}
		}
		if match {
			out = append(out, Sandbox{Name: name, Phase: sb.Phase, Labels: sb.Spec.Labels, CreatedAt: sb.CreatedAt})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *Fake) WaitReady(ctx context.Context, name string) error {
	sb, err := f.Get(ctx, name)
	if err != nil {
		return err
	}
	switch sb.Phase {
	case PhaseReady:
		return nil
	case PhaseError, PhaseDeleting:
		return fmt.Errorf("%s: phase %s: %w", name, sb.Phase, ErrLost)
	}
	<-ctx.Done()
	return fmt.Errorf("%s: waiting for Ready (phase %s): %w", name, sb.Phase, ctx.Err())
}

func (f *Fake) Exec(ctx context.Context, name string, argv []string) (ExecResult, error) {
	f.mu.Lock()
	exec, err := f.execLocked(name)
	f.mu.Unlock()
	if err != nil || exec == nil {
		return ExecResult{}, err
	}
	return exec(ctx, name, argv)
}

func (f *Fake) execLocked(name string) (func(context.Context, string, []string) (ExecResult, error), error) {
	if err := f.call("exec", name); err != nil {
		return nil, err
	}
	sb, ok := f.Sandboxes[name]
	if !ok {
		return nil, fmt.Errorf("%s: %w", name, ErrNotFound)
	}
	if sb.Phase != PhaseReady {
		return nil, notReady(name, sb.Phase, fmt.Errorf("sandbox is not ready"))
	}
	return f.ExecFunc, nil
}

// SetPhase sets a sandbox's phase, as the gateway would on its own.
func (f *Fake) SetPhase(name, phase string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Sandboxes[name].Phase = phase
}

// Phase is a sandbox's phase, or "" if it does not exist.
func (f *Fake) Phase(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sb, ok := f.Sandboxes[name]; ok {
		return sb.Phase
	}
	return ""
}

// LocalExec runs argv on this machine, as Fake's ExecFunc: the sandbox's
// paths are the machine's, so tests point the runner's Paths at a
// temporary directory. A command that cannot start is exit 127.
func LocalExec(ctx context.Context, _ string, argv []string) (ExecResult, error) {
	if len(argv) == 0 {
		return ExecResult{}, fmt.Errorf("empty command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := ExecResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	var exit *exec.ExitError
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return res, ctx.Err()
	case errors.As(err, &exit):
		res.ExitCode = exit.ExitCode()
	default:
		res.ExitCode = 127
		res.Stderr = append(res.Stderr, err.Error()...)
	}
	return res, nil
}

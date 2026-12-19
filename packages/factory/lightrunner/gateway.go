// Package lightrunner is the factory's light runner (factory/runners/light.yaml):
// the lifecycle of the OpenShell sandboxes that light workers' stages run
// in. A worker gets one sandbox per run, created for its first stage,
// stopped after each stage (which keeps /sandbox: the workspace and pi's
// session) and started for its next, and deleted when the run ends. A
// fresh-sandbox worker (the cold reader) gets a new sandbox for every stage,
// deleted after it. Reap deletes sandboxes whose run has finished or is
// unknown.
//
// The gateway is behind Gateway: Client implements it over the OpenShell Go
// SDK, Fake in memory for tests.
package lightrunner

import (
	"context"
	"errors"
	"time"
)

// Phases a sandbox reports, besides Provisioning and Unknown.
const (
	PhaseReady    = "Ready"
	PhaseStarting = "Starting"
	PhaseStopping = "Stopping"
	PhaseStopped  = "Stopped"
	PhaseError    = "Error"
	PhaseDeleting = "Deleting"
)

var (
	// ErrNotFound: the sandbox does not exist.
	ErrNotFound = errors.New("sandbox not found")
	// ErrLost: the sandbox exists but can never become ready again: its main
	// process exited (phase Error) or it is being deleted.
	ErrLost = errors.New("sandbox lost")
	// ErrNotReady: the sandbox exists and may become ready again (it is
	// stopped, or starting), but cannot run anything now.
	ErrNotReady = errors.New("sandbox not ready")
)

// Spec is what a sandbox is created with.
type Spec struct {
	Image   string
	Command []string
	// Policy is the sandbox policy YAML as JSON.
	Policy    map[string]any
	Providers []string
	Env       map[string]string
	// CPU and Memory are Kubernetes quantities, set as limits when not nil.
	CPU    *string
	Memory *string
	// Labels are the sandbox's labels on the gateway, which List selects on.
	Labels map[string]string
	// PodLabels go on the sandbox's Kubernetes pod.
	PodLabels map[string]string
}

type Sandbox struct {
	Name      string
	Phase     string
	Labels    map[string]string
	CreatedAt time.Time
}

type ExecResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// Gateway is the sandbox API of one workspace. Every call is safe to repeat:
// creating a sandbox that exists, or stopping or deleting one that is already
// stopped or gone, succeeds.
type Gateway interface {
	Create(ctx context.Context, name string, spec Spec) error
	// Get returns ErrNotFound for a missing sandbox.
	Get(ctx context.Context, name string) (*Sandbox, error)
	// Start returns ErrNotFound for a missing sandbox.
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
	Delete(ctx context.Context, name string) error
	// List returns the sandboxes whose labels match selector (k=v[,k=v]).
	List(ctx context.Context, selector string) ([]Sandbox, error)
	// WaitReady waits for phase Ready. It returns ErrNotFound or ErrLost
	// when the sandbox cannot get there, and the context's error on timeout.
	WaitReady(ctx context.Context, name string) error
	// Exec runs argv in the sandbox with stdin closed. A non-zero exit is a
	// result, not an error. It returns ErrNotFound, ErrLost or ErrNotReady
	// when the sandbox is gone or not ready.
	Exec(ctx context.Context, name string, argv []string) (ExecResult, error)
}

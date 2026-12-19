// Package harness is the contract between the factory and the agent that
// runs a stage, shared by the light runner (an OpenShell sandbox) and the
// heavy runner (a MicroVM):
//
//   - In: Assemble builds the one prompt pi gets on stdin: the harness rules,
//     the worker's instructions, the stage's procedure and the run's inputs.
//   - Run: Pi builds pi's headless command line (print mode, JSON events on
//     stdout, the worker's litellm alias, the session rule of Session).
//   - Out: the agent writes <outbox>/outcome.json (Outcome, checked by
//     ParseOutcome against outcome.schema.json) and commits in the
//     workspace. The runner copies outcome.json, pi's transcript and exit
//     status into one local directory (the Files names) and Collect turns
//     them into a Result: the outcome's status, or invalid-outcome or
//     timed-out when there is no usable outcome, plus the Usage summed from
//     the transcript.
//
// A missing or malformed outcome is a Result the interpreter routes on, not
// an error: only infrastructure faults are errors.
package harness

// Paths are where the agent works, as seen inside the runner.
type Paths struct {
	// Workspace is the repository the agent works and commits in.
	Workspace string
	// Outbox is where it writes outcome.json; outside the workspace, so it
	// is never committed.
	Outbox string
	// SessionDir keeps pi's sessions between a worker's stages.
	SessionDir string
}

// The runners' paths. The light image (agents/factory-light/image.nix)
// makes /sandbox/work and /sandbox/outbox and sets PI_CODING_AGENT_DIR to
// /sandbox/.pi/agent; /sandbox is kept while the sandbox is stopped. The
// heavy VM's agent user has /work as its home (modules/microvm/factory-heavy.nix).
var (
	LightPaths = Paths{Workspace: "/sandbox/work", Outbox: "/sandbox/outbox", SessionDir: "/sandbox/.pi/agent/sessions"}
	HeavyPaths = Paths{Workspace: "/work/repo", Outbox: "/work/outbox", SessionDir: "/work/.pi/sessions"}
)

// Files a runner collects from a stage into one local directory, which
// Collect reads.
const (
	// OutcomeFile is the agent's result, in Paths.Outbox.
	OutcomeFile = "outcome.json"
	// TranscriptFile is pi's stdout: its --mode json events, one per line.
	TranscriptFile = "transcript.jsonl"
	// UsageFile is Collect's Usage, written next to the transcript.
	UsageFile = "usage.json"
	// PiLogFile is pi's stderr.
	PiLogFile = "pi-stderr.txt"
	// PiStatusFile is pi's exit status as a decimal number and a newline.
	PiStatusFile = "pi-status"
)

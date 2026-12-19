// Package definition loads the factory's Open Factory Spec (v0.2.0) tree,
// validates it against the published schemas and the machinery's own rules,
// and resolves it into one Factory: every default applied, every reference
// checked, every image named by a Nix build. Nothing downstream reads the
// raw files.
package definition

import "time"

// Factory is a resolved factory definition.
type Factory struct {
	// Commit is the commit the files were read from, when read from git.
	Commit string `json:"commit,omitempty"`
	// FlakeRef is the flake the images are built from (at Commit).
	FlakeRef    string `json:"flakeRef,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	CodeForge   string `json:"codeForge"`
	// Repository is the one repository the factory works on.
	Repository Repository `json:"repository"`
	// Foreman is the name of the foreman worker.
	Foreman     string                 `json:"foreman"`
	Workers     map[string]*Worker     `json:"workers"`
	Runners     map[string]*Runner     `json:"runners"`
	Blueprint   *Scope                 `json:"blueprint"`
	Automations map[string]*Automation `json:"automations"`
}

// Repository is a repository on the factory's code forge.
type Repository struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// RunnerKind is how a runner runs a stage.
type RunnerKind string

const (
	// RunnerOpenShell is a light runner: an OpenShell sandbox on k3s.
	RunnerOpenShell RunnerKind = "openshell"
	// RunnerMicroVM is a heavy runner: a MicroVM on a heavy-runner host.
	RunnerMicroVM RunnerKind = "microvm"
)

// Runner is where a worker's stages run.
type Runner struct {
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Kind        RunnerKind `json:"kind"`
	// Queue is the Temporal task queue its stages are dispatched on.
	Queue         string         `json:"queue"`
	Arch          string         `json:"arch"`
	InstanceShape *InstanceShape `json:"instanceShape,omitempty"`
	// Image is the sandbox image (openshell runners only).
	Image *Image `json:"image,omitempty"`
	// Hosts serve the queue (microvm runners only).
	Hosts []string `json:"hosts,omitempty"`
}

// InstanceShape is a requested compute size.
type InstanceShape struct {
	VCPUs    int `json:"vcpus"`
	MemoryGB int `json:"memoryGb"`
}

// Image is a sandbox image: its stable name (the runner's dockerImage), the
// Nix build that makes it, and, once resolved, the exact image.
type Image struct {
	Name string `json:"name"`
	// Package is the attribute under the flake's packages.<system>.
	Package string `json:"package"`
	// Installable is the flake installable that builds it, at the pinned
	// commit when the flake reference names one.
	Installable string `json:"installable"`
	// Ref is the exact image (by digest), set by an ImageResolver.
	Ref string `json:"ref,omitempty"`
}

// Machinery is an action the machinery runs itself, without an agent.
type Machinery string

const (
	// MachineryVerify builds the targets and runs the checks at the run
	// branch head.
	MachineryVerify Machinery = "verify"
	// MachineryLand fast-forwards main to the approved tree.
	MachineryLand Machinery = "land"
	// MachineryBuildMain builds main and pushes it to the homelab cache.
	MachineryBuildMain Machinery = "build-main"
)

// Worker is a worker with its settings resolved.
type Worker struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Role        string `json:"role"`
	// Machinery is set for workers that are machinery actions; such workers
	// have no harness, model or prompt.
	Machinery Machinery `json:"machinery,omitempty"`
	// Harness and Model are set for agent workers. Model is a litellm alias.
	Harness        string `json:"harness,omitempty"`
	Model          string `json:"model,omitempty"`
	ReasoningLevel string `json:"reasoningLevel,omitempty"`
	// Runner is empty for machinery actions that need none.
	Runner string `json:"runner,omitempty"`
	// FreshSandbox gives every stage of this worker a new sandbox.
	FreshSandbox bool `json:"freshSandbox,omitempty"`
	// Prompt is the worker's instructions (the worker.md body).
	Prompt string `json:"prompt,omitempty"`
}

// Scope is a blueprint scope: the root graph or a nested one.
type Scope struct {
	// Worker drives the scope.
	Worker string `json:"worker"`
	Start  []Edge `json:"start"`
	// Stages are in the order they are written.
	Stages []*Stage `json:"stages"`
}

// Stage is one stage of a scope: a leaf with a prompt, or a nested scope.
type Stage struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName,omitempty"`
	Description string `json:"description,omitempty"`
	Worker      string `json:"worker"`
	// Inline is true when the stage runs in the scope worker's session;
	// otherwise it is a child run.
	Inline  bool   `json:"inline"`
	Inputs  string `json:"inputs,omitempty"`
	Outputs string `json:"outputs,omitempty"`
	// Prompt is the stage procedure, read from PromptFile when it names one.
	Prompt     string `json:"prompt,omitempty"`
	PromptFile string `json:"promptFile,omitempty"`
	// Scope is set for nested scopes, which have no prompt.
	Scope *Scope `json:"scope,omitempty"`
	// Gates are in the order they are written.
	Gates []Gate `json:"gates,omitempty"`
	To    []Edge `json:"to"`
	// TimeCeiling is the most the stage may run; zero for nested scopes.
	TimeCeiling Duration `json:"timeCeiling,omitempty"`
	// VisitCap is how many times one run may enter the stage before a gate
	// asks the human.
	VisitCap int `json:"visitCap"`
}

// End is the edge target that completes the enclosing scope.
const End = "end"

// Edge is a transition. When is empty for an unconditional edge.
type Edge struct {
	Stage string `json:"stage"`
	When  string `json:"when,omitempty"`
	// ResetBranch resets the run branch to main when the edge is followed.
	ResetBranch bool `json:"resetBranch,omitempty"`
}

// Gate is a human gate on a stage.
type Gate struct {
	Name    string `json:"name"`
	When    string `json:"when,omitempty"`
	Prompt  string `json:"prompt"`
	Outputs string `json:"outputs"`
}

// Automation starts runs.
type Automation struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName,omitempty"`
	Enabled     bool   `json:"enabled"`
	// Exactly one of Worker and Stage is set.
	Worker   string    `json:"worker,omitempty"`
	Stage    string    `json:"stage,omitempty"`
	Priority int       `json:"priority"`
	Triggers []Trigger `json:"triggers"`
	// Prompt is the run prompt (the automation.md body).
	Prompt string `json:"prompt"`
}

// Trigger is one event or schedule that starts an automation's run.
type Trigger struct {
	Provider string `json:"provider"`
	Event    string `json:"event"`
	// Labels, for forgejo issue events: the issue must carry one of them.
	Labels []string `json:"labels,omitempty"`
	// Cron and ScheduleName, for schedule triggers. Cron is in UTC.
	Cron         string `json:"cron,omitempty"`
	ScheduleName string `json:"scheduleName,omitempty"`
}

// StageByName finds a stage anywhere in the blueprint.
func (f *Factory) StageByName(name string) *Stage {
	var find func(s *Scope) *Stage
	find = func(s *Scope) *Stage {
		for _, st := range s.Stages {
			if st.Name == name {
				return st
			}
			if st.Scope != nil {
				if r := find(st.Scope); r != nil {
					return r
				}
			}
		}
		return nil
	}
	if f.Blueprint == nil {
		return nil
	}
	return find(f.Blueprint)
}

// Duration is a time.Duration written as text (3h0m0s) in JSON.
type Duration time.Duration

// MarshalJSON implements json.Marshaler.
func (d Duration) MarshalJSON() ([]byte, error) {
	return []byte(`"` + time.Duration(d).String() + `"`), nil
}

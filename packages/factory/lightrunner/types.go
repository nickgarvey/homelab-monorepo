package lightrunner

import (
	"encoding/json"
	"fmt"
	"os"
)

// TypePrefix names a light worker's agent type (agents/declaration.nix):
// factory-<worker>, so worker foreman runs as type factory-foreman, whose
// SPIFFE ID gets the factory-foreman litellm key from agent-token.
const TypePrefix = "factory-"

// TypeName is the agent type of a light worker.
func TypeName(worker string) string { return TypePrefix + worker }

// AgentType is what the runner takes from a published agent type.
type AgentType struct {
	// Image is the type's published image, used when a stage names none.
	Image     string
	Cmd       []string
	Policy    map[string]any
	Providers []string
	Env       map[string]string
	CPU       *string
	Memory    *string
}

// TypeSource looks up published agent types by name.
type TypeSource interface {
	AgentType(name string) (AgentType, error)
}

// DesiredStateFile reads agent types from the desired-state JSON that
// agents-apply publishes (agents/desired-state.nix documents the format),
// such as a mount of the agents-desired-state ConfigMap. It reads the file
// at every lookup, so a new publish is seen without a restart.
type DesiredStateFile struct {
	Path string
}

type desiredState struct {
	Types map[string]struct {
		Image struct {
			Ref string   `json:"ref"`
			Cmd []string `json:"cmd"`
		} `json:"image"`
		Policy struct {
			Spec map[string]any `json:"spec"`
		} `json:"policy"`
		Providers []string          `json:"providers"`
		Env       map[string]string `json:"env"`
		Resources struct {
			CPU    *string `json:"cpu"`
			Memory *string `json:"memory"`
		} `json:"resources"`
	} `json:"types"`
}

func (d DesiredStateFile) AgentType(name string) (AgentType, error) {
	data, err := os.ReadFile(d.Path)
	if err != nil {
		return AgentType{}, fmt.Errorf("desired state: %w", err)
	}
	var s desiredState
	if err := json.Unmarshal(data, &s); err != nil {
		return AgentType{}, fmt.Errorf("desired state %s: %w", d.Path, err)
	}
	t, ok := s.Types[name]
	if !ok {
		return AgentType{}, fmt.Errorf("agent type %s is not published (agents/declaration.nix, agents-apply)", name)
	}
	if t.Image.Ref == "" || len(t.Image.Cmd) == 0 {
		return AgentType{}, fmt.Errorf("agent type %s: desired state has no image ref or cmd", name)
	}
	return AgentType{
		Image:     t.Image.Ref,
		Cmd:       t.Image.Cmd,
		Policy:    t.Policy.Spec,
		Providers: t.Providers,
		Env:       t.Env,
		CPU:       t.Resources.CPU,
		Memory:    t.Resources.Memory,
	}, nil
}

// StaticTypes is a TypeSource from a fixed map, for tests.
type StaticTypes map[string]AgentType

func (s StaticTypes) AgentType(name string) (AgentType, error) {
	t, ok := s[name]
	if !ok {
		return AgentType{}, fmt.Errorf("agent type %s is not published", name)
	}
	return t, nil
}

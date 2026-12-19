package harness

import (
	"fmt"
	"regexp"

	"homelab/factory/definition"
)

// Provider is the name of the litellm provider in pi's models.json, in both
// runners.
const Provider = "litellm"

// Session says whether a stage continues its worker's pi session.
type Session int

const (
	// SessionFresh starts a new session.
	SessionFresh Session = iota
	// SessionContinue continues the worker's latest session in the run.
	SessionContinue
)

// SessionFor is the plan's session rule: a stage run inline by its scope's
// worker continues that worker's session; a child run (a stage of another
// worker) and every stage of a fresh-sandbox worker (the cold reader) start
// fresh. A runner that has no session to continue (a new sandbox, or no
// session kept for the worker) starts fresh anyway.
func SessionFor(w *definition.Worker, st *definition.Stage) Session {
	if st.Inline && !w.FreshSandbox {
		return SessionContinue
	}
	return SessionFresh
}

// Pi is one headless run of pi on a stage. The prompt goes in on stdin
// (Linux caps one argument at 128 KiB); stdout is the transcript, one JSON
// event per line; stderr is pi's log.
type Pi struct {
	// Bin is pi's executable.
	Bin string
	// Model is the worker's litellm alias (factory-<role>).
	Model string
	// Thinking is the worker's reasoningLevel; empty keeps pi's default
	// (defaultThinkingLevel in its settings.json).
	Thinking string
	// SessionDir is where pi keeps sessions (Paths.SessionDir).
	SessionDir string
	Session    Session
}

var (
	modelRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	thinkingRE = regexp.MustCompile(`^(off|minimal|low|medium|high|xhigh|max)$`)
)

// Check validates the fields that become arguments.
func (p Pi) Check() error {
	if p.Bin == "" || p.SessionDir == "" {
		return fmt.Errorf("pi: binary and session directory are required")
	}
	if !modelRE.MatchString(p.Model) {
		return fmt.Errorf("pi: model %q is not a litellm alias", p.Model)
	}
	if p.Thinking != "" && !thinkingRE.MatchString(p.Thinking) {
		return fmt.Errorf("pi: thinking level %q", p.Thinking)
	}
	return nil
}

// Argv is pi's command line, Bin first:
//
//	pi --print --mode json --session-dir <dir> --offline --no-extensions
//	   --no-skills --no-prompt-templates --no-mcp --no-themes
//	   --model litellm/<alias> [--thinking <level>] [--continue]
//
// --print runs the prompt from stdin to completion and exits; --mode json
// writes every event to stdout (the transcript, which SumUsage reads);
// --offline skips pi's startup network calls, which the runners' networks
// refuse anyway; the --no-* flags keep pi to its built-in tools, so nothing
// in the workspace or agent directory adds tools or prompts. Context files
// (AGENTS.md) stay on: the repository's conventions are in AGENTS.md.
// --continue picks the most recent session for the workspace in
// --session-dir, and starts a new one if there is none.
func (p Pi) Argv() ([]string, error) {
	if err := p.Check(); err != nil {
		return nil, err
	}
	argv := []string{p.Bin, "--print", "--mode", "json", "--session-dir", p.SessionDir,
		"--offline", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-mcp", "--no-themes",
		"--model", Provider + "/" + p.Model}
	if p.Thinking != "" {
		argv = append(argv, "--thinking", p.Thinking)
	}
	if p.Session == SessionContinue {
		argv = append(argv, "--continue")
	}
	return argv, nil
}

// PiEnv is the environment pi needs besides HOME and PATH: no version check
// or other startup network calls, which the runners' closed networks refuse.
func PiEnv() []string {
	return []string{"PI_SKIP_VERSION_CHECK=1", "PI_OFFLINE=1"}
}

// PiModel is the models.json entry for a factory alias. Every factory alias
// is DeepSeek V4.1 Flash on Fireworks for now (decision D8), with the
// limits and prices of agents/factory-light/models.json, which the light
// image bakes in; the heavy VM writes its models.json from this.
func PiModel(alias string) map[string]any {
	return map[string]any{
		"id":            alias,
		"name":          "DeepSeek V4.1 Flash 1214 (litellm " + alias + ", Fireworks)",
		"reasoning":     true,
		"input":         []string{"text", "image"},
		"contextWindow": 1048576,
		"maxTokens":     32768,
		"cost":          map[string]float64{"input": 0.15, "output": 0.6, "cacheRead": 0.003, "cacheWrite": 0},
		"thinkingLevelMap": map[string]any{
			"off": "none", "minimal": nil, "low": "low", "medium": "high",
			"high": "high", "xhigh": nil, "max": "max",
		},
	}
}

// PiConfig is pi's models.json and settings.json for one alias behind a
// litellm-compatible base URL, with the key taken from the environment
// variable keyEnv.
func PiConfig(baseURL, keyEnv, alias string) (models, settings map[string]any) {
	models = map[string]any{"providers": map[string]any{Provider: map[string]any{
		"baseUrl": baseURL,
		"api":     "openai-completions",
		"apiKey":  "$" + keyEnv,
		"compat":  map[string]any{"supportsReasoningEffort": true},
		"models":  []map[string]any{PiModel(alias)},
	}}}
	settings = map[string]any{"defaultProvider": Provider, "defaultModel": alias, "defaultThinkingLevel": "medium"}
	return models, settings
}

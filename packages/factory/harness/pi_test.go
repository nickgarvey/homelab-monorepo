package harness

import (
	"reflect"
	"strings"
	"testing"
)

func TestSessionFor(t *testing.T) {
	f := testFactory()
	for stage, want := range map[string]Session{
		"triage":    SessionContinue, // inline in the foreman's scope
		"implement": SessionFresh,    // a child run
		"cold_read": SessionFresh,    // a fresh-sandbox worker
	} {
		st := f.StageByName(stage)
		if got := SessionFor(f.Workers[st.Worker], st); got != want {
			t.Errorf("%s: session %v, want %v", stage, got, want)
		}
	}
	// A fresh-sandbox worker starts fresh even inline.
	st := *f.StageByName("cold_read")
	st.Inline = true
	if SessionFor(f.Workers["cold-reader"], &st) != SessionFresh {
		t.Error("an inline cold read continues a session")
	}
}

func TestPiArgv(t *testing.T) {
	got, err := Pi{Bin: "pi", Model: "factory-foreman", SessionDir: "/s", Session: SessionContinue}.Argv()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"pi", "--print", "--mode", "json", "--session-dir", "/s",
		"--offline", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-mcp", "--no-themes",
		"--model", "litellm/factory-foreman", "--continue"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv =\n%q\nwant\n%q", got, want)
	}
	got, _ = Pi{Bin: "/bin/pi", Model: "factory-implementer", Thinking: "high", SessionDir: "/s"}.Argv()
	if strings.Join(got[len(got)-4:], " ") != "--model litellm/factory-implementer --thinking high" {
		t.Errorf("argv = %q", got)
	}
	for _, bad := range []Pi{
		{Bin: "pi", Model: "litellm/x", SessionDir: "/s"},
		{Bin: "pi", Model: "--evil", SessionDir: "/s"},
		{Bin: "pi", Model: "m", SessionDir: "/s", Thinking: "extreme"},
		{Bin: "pi", Model: "m"},
	} {
		if _, err := bad.Argv(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestPiConfig(t *testing.T) {
	models, settings := PiConfig("http://10.0.0.1:4000/v1", "LITELLM_KEY", "factory-implementer")
	p := models["providers"].(map[string]any)[Provider].(map[string]any)
	if p["apiKey"] != "$LITELLM_KEY" || p["baseUrl"] != "http://10.0.0.1:4000/v1" {
		t.Errorf("provider = %v", p)
	}
	m := p["models"].([]map[string]any)[0]
	if m["id"] != "factory-implementer" || m["contextWindow"] != 1048576 || m["maxTokens"] != 32768 {
		t.Errorf("model = %v", m)
	}
	if c := m["cost"].(map[string]float64); c["input"] != 0.15 || c["output"] != 0.6 {
		t.Errorf("cost = %v", c)
	}
	if settings["defaultModel"] != "factory-implementer" || settings["defaultProvider"] != Provider {
		t.Errorf("settings = %v", settings)
	}
}

package harness

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func compileSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(OutcomeSchema))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("outcome.schema.json", doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("outcome.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The parser and the schema agree on every case the schema can express;
// the parser alone also refuses duplicate keys, trailing data and
// oversized files.
func TestParseOutcome(t *testing.T) {
	schema := compileSchema(t)
	cases := []struct {
		name, json string
		ok         bool
		schemaOnly bool // the schema accepts it; only the parser refuses
	}{
		{"minimal", `{"status":"done","summary":"did it"}`, true, false},
		{"with outputs", `{"status":"blocked","summary":"no access","outputs":{"reason":"x","needs_spec":"yes"}}`, true, false},
		{"needs-human", `{"status":"needs-human","summary":"Which host?","outputs":{}}`, true, false},
		{"unknown status", `{"status":"finished","summary":"x"}`, false, false},
		{"no status", `{"summary":"x"}`, false, false},
		{"no summary", `{"status":"done"}`, false, false},
		{"empty summary", `{"status":"done","summary":""}`, false, false},
		{"unknown field", `{"status":"done","summary":"x","grade":"A"}`, false, false},
		{"bad key", `{"status":"done","summary":"x","outputs":{"Grade":"A"}}`, false, false},
		{"non-string value", `{"status":"done","summary":"x","outputs":{"grade":1}}`, false, false},
		{"list value", `{"status":"done","summary":"x","outputs":{"gaps":["a"]}}`, false, false},
		{"null outputs", `{"status":"done","summary":"x","outputs":null}`, false, false},
		{"array", `[{"status":"done","summary":"x"}]`, false, false},
		{"not json", `status: done`, false, false},
		{"empty", ``, false, true},
		{"duplicate key", `{"status":"blocked","summary":"x","status":"done"}`, false, true},
		{"trailing value", `{"status":"done","summary":"x"} {}`, false, true},
		{"too many outputs", `{"status":"done","summary":"x","outputs":{` + manyOutputs(MaxOutputs+1) + `}}`, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o, err := ParseOutcome([]byte(c.json))
			if (err == nil) != c.ok {
				t.Fatalf("ParseOutcome ok = %v, want %v (err %v)", err == nil, c.ok, err)
			}
			if c.ok && (o.Status == "" || o.Summary == "") {
				t.Errorf("outcome = %+v", o)
			}
			if c.schemaOnly || c.json == "" {
				return
			}
			var v any
			if err := json.Unmarshal([]byte(c.json), &v); err != nil {
				if c.ok {
					t.Fatal(err)
				}
				return
			}
			if serr := schema.Validate(v); (serr == nil) != c.ok {
				t.Errorf("schema ok = %v, want %v (%v)", serr == nil, c.ok, serr)
			}
		})
	}
}

func manyOutputs(n int) string {
	var parts []string
	for i := 0; i < n; i++ {
		parts = append(parts, `"k`+strings.Repeat("x", i)+`":"v"`)
	}
	return strings.Join(parts, ",")
}

func TestParseOutcomeLimits(t *testing.T) {
	big := `{"status":"done","summary":"` + strings.Repeat("a", MaxSummaryBytes+1) + `"}`
	if _, err := ParseOutcome([]byte(big)); err == nil || !strings.Contains(err.Error(), "summary is over") {
		t.Errorf("long summary: %v", err)
	}
	huge := `{"status":"done","summary":"x","outputs":{"a":"` + strings.Repeat("a", MaxOutcomeBytes) + `"}}`
	if _, err := ParseOutcome([]byte(huge)); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("huge file: %v", err)
	}
	if _, err := ParseOutcome([]byte("{\"status\":\"done\",\"summary\":\"\xff\"}")); err == nil {
		t.Error("invalid UTF-8 accepted")
	}
}

func TestDecide(t *testing.T) {
	valid := []byte(`{"status":"needs-human","summary":"Which host?"}`)
	for _, c := range []struct {
		name            string
		outcome         []byte
		found, timedOut bool
		want            ResultStatus
		problem         string
	}{
		{"valid", valid, true, false, ResultNeedsHuman, ""},
		{"valid before the limit", valid, true, true, ResultNeedsHuman, ""},
		{"missing", nil, false, false, ResultInvalidOutcome, "no outcome.json"},
		{"malformed", []byte(`{"status":"ok"}`), true, false, ResultInvalidOutcome, "status"},
		{"missing at the limit", nil, false, true, ResultTimedOut, "no outcome.json"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, o, problem := Decide(c.outcome, c.found, c.timedOut)
			if got != c.want || !strings.Contains(problem, c.problem) || (c.problem == "" && problem != "") {
				t.Errorf("Decide = %s, %q; want %s, %q", got, problem, c.want, c.problem)
			}
			if (o != nil) != (c.problem == "") {
				t.Errorf("outcome = %+v", o)
			}
		})
	}
}

const transcript = `{"type":"agent_start"}
{"type":"message_end","message":{"role":"user","content":"x"}}
{"type":"message_end","message":{"role":"assistant","usage":{"input":100,"output":20,"cacheRead":5,"cacheWrite":1,"totalTokens":126,"cost":{"total":0.5}}}}
not json
{"type":"message_end","message":{"role":"assistant","usage":{"input":50,"output":10,"cacheRead":0,"cacheWrite":0,"totalTokens":60,"cost":{"total":0.25}}}}
`

func TestSumUsage(t *testing.T) {
	u, err := SumUsage(strings.NewReader(transcript))
	if err != nil {
		t.Fatal(err)
	}
	if u != (Usage{Messages: 2, Input: 150, Output: 30, CacheRead: 5, CacheWrite: 1, Total: 186, Cost: 0.75}) {
		t.Errorf("usage = %+v", u)
	}
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCollect(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{
		PiStatusFile:   "0\n",
		TranscriptFile: transcript,
		OutcomeFile:    `{"status":"done","summary":"did it","outputs":{"size":"small"}}`,
	})
	res, err := Collect(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResultDone || res.Outcome.Outputs["size"] != "small" || res.PiFailed || res.Usage.Messages != 2 {
		t.Errorf("result = %+v", res)
	}
	var u Usage
	b, _ := os.ReadFile(filepath.Join(dir, UsageFile))
	if json.Unmarshal(b, &u) != nil || u != res.Usage {
		t.Errorf("usage.json = %s", b)
	}

	// Nothing collected: pi failed and there is no outcome.
	empty := t.TempDir()
	res, err = Collect(empty, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResultInvalidOutcome || !res.PiFailed || res.Problem != "no outcome.json" {
		t.Errorf("result = %+v", res)
	}

	// A symlinked outcome is not read.
	link := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret")
	write(t, filepath.Dir(secret), map[string]string{"secret": `{"status":"done","summary":"x"}`})
	if err := os.Symlink(secret, filepath.Join(link, OutcomeFile)); err != nil {
		t.Fatal(err)
	}
	write(t, link, map[string]string{PiStatusFile: "0\n"})
	res, err = Collect(link, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResultTimedOut || res.Outcome != nil {
		t.Errorf("result = %+v", res)
	}
}

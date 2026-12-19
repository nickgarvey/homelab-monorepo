package harness

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"unicode/utf8"
)

// Status is how a stage ended, as the agent reports it in outcome.json.
type Status string

const (
	// StatusDone: the stage's work is finished and its outputs are given.
	StatusDone Status = "done"
	// StatusBlocked: the agent cannot finish, for a reason in the summary
	// (missing access, a broken build it may not fix, contradictory inputs).
	StatusBlocked Status = "blocked"
	// StatusNeedsHuman: the agent needs an answer only a person can give;
	// the question is in the summary.
	StatusNeedsHuman Status = "needs-human"
)

// Outcome is outbox/outcome.json, the file the agent writes to end a stage.
// outcome.schema.json is the same contract as a JSON schema; ParseOutcome
// enforces it.
type Outcome struct {
	Status Status `json:"status"`
	// Summary says what the agent did, or why it is blocked, or what it
	// needs to ask, in plain text.
	Summary string `json:"summary"`
	// Outputs are the stage's declared outputs (its `outputs` in the
	// blueprint), one short key each, values as text.
	Outputs map[string]string `json:"outputs,omitempty"`
}

// Limits on outcome.json.
const (
	MaxOutcomeBytes = 256 << 10
	MaxSummaryBytes = 16 << 10
	MaxOutputs      = 32
	MaxOutputBytes  = 64 << 10
)

// OutcomeSchema is outcome.schema.json.
//
//go:embed outcome.schema.json
var OutcomeSchema []byte

var outputKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// ParseOutcome reads outcome.json strictly: one JSON object with exactly
// the fields of Outcome (unknown or duplicate fields are refused), a known
// status, a non-empty summary, and outputs within the limits.
func ParseOutcome(b []byte) (*Outcome, error) {
	if len(b) > MaxOutcomeBytes {
		return nil, fmt.Errorf("outcome.json is over %d bytes", MaxOutcomeBytes)
	}
	if !utf8.Valid(b) {
		return nil, errors.New("outcome.json is not UTF-8")
	}
	if err := noDuplicateKeys(b); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var raw struct {
		Status  *Status         `json:"status"`
		Summary *string         `json:"summary"`
		Outputs json.RawMessage `json:"outputs"`
	}
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("outcome.json: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("outcome.json: more than one JSON value")
	}
	if raw.Status == nil {
		return nil, errors.New("outcome.json: no status")
	}
	switch *raw.Status {
	case StatusDone, StatusBlocked, StatusNeedsHuman:
	default:
		return nil, fmt.Errorf("outcome.json: status %q is not done, blocked or needs-human", *raw.Status)
	}
	if raw.Summary == nil || *raw.Summary == "" {
		return nil, errors.New("outcome.json: no summary")
	}
	if len(*raw.Summary) > MaxSummaryBytes {
		return nil, fmt.Errorf("outcome.json: summary is over %d bytes", MaxSummaryBytes)
	}
	o := &Outcome{Status: *raw.Status, Summary: *raw.Summary}
	if raw.Outputs != nil {
		var outputs map[string]string
		if bytes.Equal(raw.Outputs, []byte("null")) {
			return nil, errors.New("outcome.json: outputs is null")
		}
		if err := json.Unmarshal(raw.Outputs, &outputs); err != nil {
			return nil, fmt.Errorf("outcome.json: outputs: %w", err)
		}
		if len(outputs) > MaxOutputs {
			return nil, fmt.Errorf("outcome.json: more than %d outputs", MaxOutputs)
		}
		for k, v := range outputs {
			if !outputKeyRE.MatchString(k) {
				return nil, fmt.Errorf("outcome.json: output key %q: want lowercase snake_case, at most 64 characters", k)
			}
			if len(v) > MaxOutputBytes {
				return nil, fmt.Errorf("outcome.json: output %s is over %d bytes", k, MaxOutputBytes)
			}
		}
		if len(outputs) > 0 {
			o.Outputs = outputs
		}
	}
	return o, nil
}

// noDuplicateKeys refuses an object with the same key twice at any depth;
// encoding/json would quietly keep the last.
func noDuplicateKeys(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	var walk func() error
	walk = func() error {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		switch t {
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return err
				}
				ks, _ := k.(string)
				if seen[ks] {
					return fmt.Errorf("outcome.json: key %q appears twice", ks)
				}
				seen[ks] = true
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		case json.Delim('['):
			for dec.More() {
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		}
		return nil
	}
	if err := walk(); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("outcome.json: empty or truncated")
		}
		if _, ok := err.(*json.SyntaxError); ok {
			return fmt.Errorf("outcome.json: %w", err)
		}
		return err
	}
	return nil
}

// OutputKeys are the outcome's output keys, sorted.
func (o *Outcome) OutputKeys() []string {
	keys := make([]string, 0, len(o.Outputs))
	for k := range o.Outputs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

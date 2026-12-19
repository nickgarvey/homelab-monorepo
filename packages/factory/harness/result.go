package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ResultStatus is how a stage ended, as the interpreter routes on it: the
// outcome's own status, or one of the harness's when there is no usable
// outcome.
type ResultStatus string

const (
	ResultDone       = ResultStatus(StatusDone)
	ResultBlocked    = ResultStatus(StatusBlocked)
	ResultNeedsHuman = ResultStatus(StatusNeedsHuman)
	// ResultInvalidOutcome: the agent finished without writing a valid
	// outcome.json (missing, malformed, or against the schema).
	ResultInvalidOutcome ResultStatus = "invalid-outcome"
	// ResultTimedOut: the stage hit its time limit before the agent wrote
	// a valid outcome.json.
	ResultTimedOut ResultStatus = "timed-out"
)

// Result is the harness's part of a stage's result, the same for both
// runners. Runners embed it in their own results.
type Result struct {
	Status ResultStatus
	// Outcome is the agent's outcome.json when it is valid.
	Outcome *Outcome `json:",omitempty"`
	// Problem says why the outcome is not usable, for invalid-outcome and
	// timed-out.
	Problem string `json:",omitempty"`
	Usage   Usage
	// PiFailed: pi exited non-zero, or left no exit status. A stage whose
	// pi failed after writing a valid outcome keeps that outcome.
	PiFailed bool `json:",omitempty"`
	TimedOut bool `json:",omitempty"`
}

// Decide gives a stage's status from its outcome.json (nil when the agent
// wrote none) and whether it ran out of time. A valid outcome wins, even if
// written just before the limit; otherwise the stage timed out if it did,
// else its outcome is invalid.
func Decide(outcome []byte, found, timedOut bool) (status ResultStatus, o *Outcome, problem string) {
	if found {
		parsed, err := ParseOutcome(outcome)
		if err == nil {
			return ResultStatus(parsed.Status), parsed, ""
		}
		problem = err.Error()
	} else {
		problem = "no outcome.json"
	}
	if timedOut {
		return ResultTimedOut, nil, problem
	}
	return ResultInvalidOutcome, nil, problem
}

// Collect reads a stage's collected files from dir (OutcomeFile,
// TranscriptFile, PiStatusFile), writes UsageFile there, and returns the
// Result. Files that are missing are part of the result, not errors; only
// failing to read or write dir is.
func Collect(dir string, timedOut bool) (Result, error) {
	res := Result{TimedOut: timedOut}

	status, err := readLimited(filepath.Join(dir, PiStatusFile), 16)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		res.PiFailed = true
	case err != nil:
		return res, err
	default:
		res.PiFailed = strings.TrimSpace(string(status)) != "0"
	}

	u, err := SumUsageFile(filepath.Join(dir, TranscriptFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return res, fmt.Errorf("usage: %w", err)
	}
	res.Usage = u
	b, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(dir, UsageFile), append(b, '\n'), 0o644); err != nil {
		return res, err
	}

	outcome, err := readLimited(filepath.Join(dir, OutcomeFile), MaxOutcomeBytes+1)
	found := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return res, err
	}
	res.Status, res.Outcome, res.Problem = Decide(outcome, found, timedOut)
	return res, nil
}

// readLimited reads at most limit bytes of a regular file; it does not
// follow a symlink.
func readLimited(path string, limit int64) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file: %w", filepath.Base(path), fs.ErrNotExist)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

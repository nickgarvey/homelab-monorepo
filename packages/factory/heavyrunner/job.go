// Package heavyrunner runs one factory stage in the heavy runner's MicroVM
// (modules/microvm/factory-heavy.nix), booted fresh for every stage
// attempt. Three parts, in three places:
//
//   - Runner, in the worker on the host (factory-heavy.service): prepares
//     in/, starts the VM's unit, waits with heartbeats and a time limit,
//     collects out/ and saves pi's session for the next attempt.
//   - Host, as root in that unit (factory-heavy-vm.service): a fresh store
//     overlay and out/, the host's store database for the guest, one boot.
//   - Guest, inside the VM: the workspace from the bundle, pi on the prompt,
//     the new commits handed back as format-patch files.
//
// Nothing the VM writes is ever run, or used as a git repository, on the
// host: the worker reads plain files from out/ only.
package heavyrunner

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"homelab/factory/harness"
)

// Files in in/, written by the worker (and store-db by Host) and read by
// the guest.
const (
	JobFile     = "job.json"
	PromptFile  = "prompt.md"
	BundleFile  = "workspace.bundle"
	SessionFile = "session.tar"
	StoreDBFile = "store-db"
)

// Files in out/, written by the guest and read by the worker: the
// harness's files (harness.Collect reads them) and the patches.
const (
	OutcomeFile    = harness.OutcomeFile
	TranscriptFile = harness.TranscriptFile
	UsageFile      = harness.UsageFile
	PiLogFile      = harness.PiLogFile
	PiStatusFile   = harness.PiStatusFile
	PatchDir       = "patches"
	// SessionFile is in out/ too: pi's session after the attempt.
)

// Job is in/job.json: what the guest needs besides the prompt and bundle.
type Job struct {
	// Base is the commit the bundle's BundleRef points at; the workspace is
	// checked out there, and the patches handed back are Base..HEAD.
	Base      string `json:"base"`
	BundleRef string `json:"bundleRef"`
	// Model is the litellm alias pi uses (the worker's `model`).
	Model string `json:"model"`
	// Thinking is pi's thinking level (the worker's reasoningLevel);
	// empty keeps pi's default.
	Thinking string `json:"thinking,omitempty"`
	// ContinueSession has pi continue the session in in/session.tar.
	ContinueSession bool `json:"continueSession,omitempty"`
	// Substituters are added to the VM's nix (extra-substituters), such as a
	// run's own cache for verify (decision D4). The VM's proxy reaches only
	// the binary-cache hosts, so a URL elsewhere is unreachable.
	Substituters []Substituter `json:"substituters,omitempty"`
}

// Substituter is a binary cache and the key its paths are signed with.
type Substituter struct {
	URL       string `json:"url"`
	PublicKey string `json:"publicKey"`
}

var (
	shaRE    = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	refRE    = regexp.MustCompile(`^refs/[A-Za-z0-9._/-]+$`)
	pubKeyRE = regexp.MustCompile(`^[A-Za-z0-9._-]+:[A-Za-z0-9+/=]+$`)
)

// Check validates a job, so the guest can pass its fields to git, pi and
// nix.conf as they are.
func (j *Job) Check() error {
	if !shaRE.MatchString(j.Base) {
		return fmt.Errorf("job: base %q is not a commit id", j.Base)
	}
	if !refRE.MatchString(j.BundleRef) || strings.Contains(j.BundleRef, "..") {
		return fmt.Errorf("job: bundleRef %q is not a ref", j.BundleRef)
	}
	if err := (harness.Pi{Bin: "pi", Model: j.Model, Thinking: j.Thinking, SessionDir: "/"}).Check(); err != nil {
		return fmt.Errorf("job: %w", err)
	}
	return checkSubstituters(j.Substituters)
}

func checkSubstituters(subs []Substituter) error {
	for _, s := range subs {
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.ContainsAny(s.URL, " \t\r\n") {
			return fmt.Errorf("job: substituter %q is not an https URL", s.URL)
		}
		if !pubKeyRE.MatchString(s.PublicKey) {
			return fmt.Errorf("job: substituter %s: public key %q", s.URL, s.PublicKey)
		}
	}
	return nil
}

// NixConf is the nix.conf fragment for the job's substituters.
func (j *Job) NixConf() string {
	if len(j.Substituters) == 0 {
		return ""
	}
	var urls, keys []string
	for _, s := range j.Substituters {
		urls = append(urls, s.URL)
		keys = append(keys, s.PublicKey)
	}
	return "extra-substituters = " + strings.Join(urls, " ") + "\n" +
		"extra-trusted-public-keys = " + strings.Join(keys, " ") + "\n"
}

// ReadJob reads and checks in/job.json.
func ReadJob(in string) (*Job, error) {
	b, err := os.ReadFile(filepath.Join(in, JobFile))
	if err != nil {
		return nil, err
	}
	var j Job
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&j); err != nil {
		return nil, fmt.Errorf("job: %w", err)
	}
	if err := j.Check(); err != nil {
		return nil, err
	}
	return &j, nil
}

var errNotRegular = errors.New("not a regular file")

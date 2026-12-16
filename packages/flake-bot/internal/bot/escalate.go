package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"homelab/flake-bot/internal/ghapp"
)

// IssueLabel marks the bot's escalation issues.
const IssueLabel = "flake-bot"

// Escalation is a break the fixer may not fix itself, for the user. The
// fixer writes these to escalation.json; the worker adds its own when a
// returned commit breaks the rules.
type Escalation struct {
	// Key names the problem, so later runs update its issue (e.g.
	// "openscad-unstable-tests").
	Key   string `json:"key"`
	Title string `json:"title"`
	// What fails, the fixer's diagnosis, the change it would have made
	// (text or a diff, not applied), the rule that stopped it, and a draft
	// report for upstream (for the user to file, if at all).
	Failed         string `json:"failed"`
	Diagnosis      string `json:"diagnosis"`
	ProposedChange string `json:"proposed_change"`
	Rule           string `json:"rule"`
	UpstreamDraft  string `json:"upstream_draft"`
}

// parseEscalations reads escalation.json: one object or a list.
func parseEscalations(data string) ([]Escalation, error) {
	data = strings.TrimSpace(data)
	if data == "" {
		return nil, nil
	}
	var list []Escalation
	if strings.HasPrefix(data, "[") {
		if err := json.Unmarshal([]byte(data), &list); err != nil {
			return nil, err
		}
	} else {
		var one Escalation
		if err := json.Unmarshal([]byte(data), &one); err != nil {
			return nil, err
		}
		list = []Escalation{one}
	}
	for i := range list {
		if list[i].Title == "" {
			list[i].Title = "a break the fixer may not fix"
		}
		if list[i].Key == "" {
			list[i].Key = slug(list[i].Title)
		} else {
			list[i].Key = slug(list[i].Key)
		}
	}
	return list, nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 60 {
		s = strings.TrimRight(s[:60], "-")
	}
	if s == "" {
		s = "escalation"
	}
	return s
}

// The fixer may change only these directories.
var allowedPaths = []string{"hosts/", "modules/", "packages/"}

// forbidden are added lines that mean a fix the rules leave to the user;
// the prompt says so too, this catches a fixer that did it anyway.
var forbidden = []struct {
	re   *regexp.Regexp
	rule string
}{
	{regexp.MustCompile(`\bdo(Install)?Check\s*=\s*false`), "disables tests"},
	{regexp.MustCompile(`\b(disabledTests|disabledTestPaths|disabledTestMarks|pytestFlagsArray)\b`), "disables tests"},
	{regexp.MustCompile(`--skip|checkFlags`), "skips tests"},
	{regexp.MustCompile(`\bdisabledModules\b`), "disables a nixpkgs module"},
	{regexp.MustCompile(`\b(allowBroken|permittedInsecurePackages|allowInsecurePredicate|allowUnfree|allowUnfreePredicate|allowUnsupportedSystem)\b`), "loosens nixpkgs' safety settings"},
	{regexp.MustCompile(`\b(patches|postPatch|prePatch|patchPhase|substituteInPlace|applyPatches|fetchpatch\w*)\b`), "patches software"},
}

// checkCommit reports which rule a commit breaks, or "".
func (a *Activities) checkCommit(ctx context.Context, wt, sha string) (string, error) {
	files, err := a.Git.git(ctx, wt, "show", "--format=", "--name-only", sha)
	if err != nil {
		return "", err
	}
	for _, f := range strings.Split(files, "\n") {
		if f == "" {
			continue
		}
		ok := false
		for _, p := range allowedPaths {
			if strings.HasPrefix(f, p) {
				ok = true
			}
		}
		if !ok {
			return fmt.Sprintf("changes %s, outside hosts/, modules/ and packages/", f), nil
		}
		if strings.HasPrefix(f, "patches/") || strings.HasSuffix(f, ".patch") || strings.HasSuffix(f, ".diff") {
			return "adds a patch file " + f, nil
		}
	}
	diff, err := a.Git.git(ctx, wt, "show", "--format=", "--unified=0", sha)
	if err != nil {
		return "", err
	}
	// Only Nix: the same words are ordinary in our packages' own code.
	nixFile := false
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "+++ ") {
			nixFile = strings.HasSuffix(line, ".nix")
			continue
		}
		if !nixFile || !strings.HasPrefix(line, "+") {
			continue
		}
		for _, f := range forbidden {
			if f.re.MatchString(line) {
				return fmt.Sprintf("%s: %s", f.rule, strings.TrimSpace(line[1:])), nil
			}
		}
	}
	return "", nil
}

// IssueTracker is GitHub's issues as the bot uses them (ghapp.Issues).
type IssueTracker interface {
	OpenWithLabel(ctx context.Context, label string) ([]ghapp.Issue, error)
	EnsureLabel(ctx context.Context, label, color, description string) error
	Create(ctx context.Context, title, body, label string) (ghapp.Issue, error)
	Update(ctx context.Context, number int, title, body string) (ghapp.Issue, error)
	Close(ctx context.Context, number int, comment string) error
}

// EscalateRequest is a run's escalations.
type EscalateRequest struct {
	Base        string
	Head        string
	Inputs      []string
	Escalations []Escalation
	// Allowed are the fixes the fixer did make, carried on flake-update.
	Allowed []Commit
	Model   string
}

// IssueRef is an escalation's issue.
type IssueRef struct {
	Key     string
	Number  int
	URL     string
	Created bool
}

func keyMarker(key string) string { return "<!-- flake-bot:key=" + key + " -->" }

// Escalate opens an issue per escalation, or updates the open one for the
// same problem.
func (a *Activities) Escalate(ctx context.Context, req EscalateRequest) ([]IssueRef, error) {
	if a.Issues == nil {
		return nil, fmt.Errorf("no GitHub issues client")
	}
	if req.Model == "" && a.Fixer != nil {
		req.Model = a.Fixer.Model
	}
	if err := a.Issues.EnsureLabel(ctx, IssueLabel, "d93f0b", "A flake update needs you: a break flake-bot may not fix itself"); err != nil {
		return nil, err
	}
	open, err := a.Issues.OpenWithLabel(ctx, IssueLabel)
	if err != nil {
		return nil, err
	}
	var refs []IssueRef
	for _, e := range req.Escalations {
		title, body := renderIssue(req, e)
		var existing *ghapp.Issue
		for i := range open {
			if strings.Contains(open[i].Body, keyMarker(e.Key)) {
				existing = &open[i]
			}
		}
		if existing != nil {
			is, err := a.Issues.Update(ctx, existing.Number, title, body)
			if err != nil {
				return refs, err
			}
			refs = append(refs, IssueRef{Key: e.Key, Number: is.Number, URL: is.URL})
			continue
		}
		is, err := a.Issues.Create(ctx, title, body, IssueLabel)
		if err != nil {
			return refs, err
		}
		refs = append(refs, IssueRef{Key: e.Key, Number: is.Number, URL: is.URL, Created: true})
	}
	return refs, nil
}

// CloseEscalations closes every open escalation issue: an update got
// through, so whatever they asked for is done.
func (a *Activities) CloseEscalations(ctx context.Context, comment string) (int, error) {
	if a.Issues == nil {
		return 0, nil
	}
	open, err := a.Issues.OpenWithLabel(ctx, IssueLabel)
	if err != nil {
		return 0, err
	}
	for _, is := range open {
		if err := a.Issues.Close(ctx, is.Number, comment); err != nil {
			return 0, err
		}
	}
	return len(open), nil
}

func renderIssue(req EscalateRequest, e Escalation) (string, string) {
	title := "Flake update needs you: " + oneLine(e.Title, 150)
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", keyMarker(e.Key))
	fmt.Fprintf(&b, "`nix flake update` on `dev` (%s)", short(req.Base))
	if len(req.Inputs) > 0 {
		fmt.Fprintf(&b, ", moving %s,", strings.Join(req.Inputs, ", "))
	}
	b.WriteString(" breaks something the fixer may not fix itself. `dev` keeps its lock until it is fixed on `dev`; the next daily run then picks the update up again. This issue is updated by each run while the break lasts, and closed when an update gets through.\n\n")
	section := func(name, text string) {
		if strings.TrimSpace(text) != "" {
			fmt.Fprintf(&b, "## %s\n\n%s\n\n", name, strings.TrimSpace(text))
		}
	}
	section("What fails", e.Failed)
	section("Diagnosis", e.Diagnosis)
	section("Why the fixer stopped", e.Rule)
	if strings.TrimSpace(e.ProposedChange) != "" {
		fmt.Fprintf(&b, "## The change it would have made (not applied)\n\n```\n%s\n```\n\n", strings.TrimSpace(e.ProposedChange))
	}
	if strings.TrimSpace(e.UpstreamDraft) != "" {
		fmt.Fprintf(&b, "## Draft upstream report\n\nFor you to file, if at all; the bot never files upstream.\n\n<details><summary>Draft</summary>\n\n%s\n\n</details>\n\n", strings.TrimSpace(e.UpstreamDraft))
	}
	if len(req.Allowed) > 0 {
		b.WriteString("## Fixes it did make\n\nCarried by the bot and put up as a pull request once the rest builds:\n\n")
		for _, c := range req.Allowed {
			fmt.Fprintf(&b, "- %s %s\n", short(c.SHA), c.Subject)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "---\nflake-bot (packages/flake-bot); diagnosis by %s.\n", req.Model)
	return title, b.String()
}

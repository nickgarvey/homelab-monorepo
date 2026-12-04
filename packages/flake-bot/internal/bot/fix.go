package bot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"go.temporal.io/sdk/temporal"
)

// FixWorktree is where the fixer works.
const FixWorktree = "fix"

// MaxFixAttempts is how many times FlakeLockUpdate has the fixer try before it
// gives up and the run fails.
const MaxFixAttempts = 3

// Problem is what the fixer is asked to fix: a build that failed, or carried
// patches that no longer apply.
type Problem struct {
	Build *BuildResult `json:",omitempty"`
	// Conflict is PrepareUpdate's conflict message; Unapplied the carried
	// patches it could not apply, which the fixer may redo by hand.
	Conflict  string   `json:",omitempty"`
	Unapplied []Commit `json:",omitempty"`
}

// FixRequest is one fixer attempt on Rev.
type FixRequest struct {
	Attempt int
	Base    string // origin/dev the update is on
	Rev     string // what the fixer starts from
	Inputs  []string
	Problem Problem
}

// FixResult is what an attempt left.
type FixResult struct {
	// Head is the fix worktree's HEAD afterwards: Rev plus the fixer's
	// commits, or Rev if it made none.
	Head    string
	Commits []Commit `json:",omitempty"`
	// Output is the end of the fixer's output, its final message last.
	Output string `json:",omitempty"`
	// Disabled is set when the worker runs without a fixer.
	Disabled bool `json:",omitempty"`
	// Note says what went wrong around the fixer (it failed, left changes
	// uncommitted, or moved HEAD off Rev).
	Note string `json:",omitempty"`
	// Escalations are breaks for the user: those the fixer reported it may
	// not fix, and any commit of its that broke the rules.
	Escalations []Escalation `json:",omitempty"`
}

// ErrTypeBudget is the error type of an attempt litellm refused because the
// fixer's key spent its budget.
const ErrTypeBudget = "FixerBudget"

// ErrTypeFixerUnavailable is the error type of an attempt litellm refused
// because it could not authenticate the fixer or its upstream provider (a
// revoked or wrong key), so no attempt can do anything until a person fixes
// the key.
const ErrTypeFixerUnavailable = "FixerUnavailable"

// Fixer starts the fixer: flake-bot-fixer.service, one boot of the fixer's
// MicroVM (modules/microvm/flake-fixer.nix), which a polkit rule lets the
// worker start; `systemctl start` on a oneshot returns when it has finished.
//
// The worker hands the VM Dir/in (task.md and a git bundle of the commit to
// fix; the VM reads it only) and takes back Dir/out (output.txt, pi-status,
// patches/*.patch). It only reads plain files there and applies the patches
// in its own worktree; it never runs git in anything the VM can write.
type Fixer struct {
	Run       Runner
	Systemctl string
	Unit      string // flake-bot-fixer.service
	Dir       string
	// Model names the model in the task, for the commit messages.
	Model string
}

// GuestRepo is where the VM clones the bundle; the task names it.
const GuestRepo = "/work/repo"

// Limits on what the worker reads back from the VM.
const (
	maxOutput     = 1 << 20
	maxPatch      = 2 << 20
	maxPatchTotal = 10 << 20
	maxPatches    = 50
)

// Fix has the fixer try to fix req.Problem on top of req.Rev, and applies
// the patches it returns in the fix worktree.
func (a *Activities) Fix(ctx context.Context, req FixRequest) (FixResult, error) {
	if a.Fixer == nil {
		return FixResult{Head: req.Rev, Disabled: true}, nil
	}
	f := a.Fixer
	g := a.Git
	wt, err := g.Checkout(ctx, FixWorktree, req.Rev, "")
	if err != nil {
		return FixResult{}, err
	}
	diffs := map[string]string{}
	for _, c := range req.Problem.Unapplied {
		d, err := g.git(ctx, "", "show", "--stat", "--patch", "--format=%H%n%B", c.SHA)
		if err != nil {
			return FixResult{}, err
		}
		diffs[c.SHA] = d
	}

	in, out := filepath.Join(f.Dir, "in"), filepath.Join(f.Dir, "out")
	if err := os.RemoveAll(in); err != nil {
		return FixResult{}, err
	}
	if err := os.MkdirAll(in, 0o755); err != nil {
		return FixResult{}, err
	}
	task := RenderTask(req, GuestRepo, f.Model, diffs)
	if err := os.WriteFile(filepath.Join(in, "task.md"), []byte(task), 0o644); err != nil {
		return FixResult{}, err
	}
	if _, err := g.git(ctx, wt, "bundle", "create", "--quiet", filepath.Join(in, "start.bundle"), "HEAD"); err != nil {
		return FixResult{}, err
	}

	stop := heartbeatEvery(ctx, time.Minute)
	_, unitErr := f.Run.Run(ctx, Cmd{Name: f.Systemctl, Args: []string{"start", f.Unit}})
	stop()
	if ctx.Err() != nil {
		return FixResult{}, ctx.Err()
	}
	var notes []string
	if unitErr != nil {
		notes = append(notes, "fixer unit failed: "+Tail(unitErr.Error(), 5))
	}
	output, err := readPlain(filepath.Join(out, "output.txt"), maxOutput)
	if err != nil {
		notes = append(notes, "no output: "+err.Error())
	}
	res := FixResult{Head: req.Rev, Output: Tail(output, 60)}
	if budgetExceeded(output) {
		return res, temporal.NewNonRetryableApplicationError("litellm refused the fixer: its budget is spent", ErrTypeBudget, nil, res)
	}
	if authFailed(Tail(output, 5)) {
		return res, temporal.NewNonRetryableApplicationError("litellm refused the fixer: authentication failed (litellm's key or the provider's)", ErrTypeFixerUnavailable, nil, res)
	}

	patches, perr := patchFiles(filepath.Join(out, "patches"))
	if perr != nil {
		notes = append(notes, "patches ignored: "+perr.Error())
	}
	if len(patches) > 0 {
		if _, err := g.git(ctx, wt, append([]string{"am", "--quiet", "--keep-cr"}, patches...)...); err != nil {
			_, _ = g.git(ctx, wt, "am", "--abort")
			notes = append(notes, "patches did not apply: "+Tail(err.Error(), 5))
		}
	}
	head, err := g.RevParse(ctx, wt, "HEAD")
	if err != nil {
		return res, err
	}
	var commits []Commit
	if head != req.Rev {
		log, err := g.git(ctx, wt, "log", "--reverse", "--format=%H%x00%s", req.Rev+".."+head)
		if err != nil {
			return res, err
		}
		for _, line := range strings.Split(log, "\n") {
			if sha, subject, ok := strings.Cut(line, "\x00"); ok {
				commits = append(commits, Commit{SHA: sha, Subject: subject})
			}
		}
	}

	// The fixer's own escalations: breaks it found it may not fix.
	if esc, err := readPlain(filepath.Join(out, "escalation.json"), maxOutput); err == nil {
		parsed, perr := parseEscalations(esc)
		if perr != nil {
			notes = append(notes, "escalation.json unreadable: "+perr.Error())
			parsed = []Escalation{{Key: "unreadable-escalation", Title: "the fixer escalated, but its escalation.json did not parse",
				Diagnosis: Tail(esc, 80), Rule: "unknown"}}
		}
		res.Escalations = append(res.Escalations, parsed...)
	}

	// The rules, checked on what came back: the allowed commits up to the
	// first that breaks one are kept; that one and the rest become an
	// escalation, with their diff, instead of landing.
	keep := len(commits)
	for i, c := range commits {
		rule, err := a.checkCommit(ctx, wt, c.SHA)
		if err != nil {
			return res, err
		}
		if rule == "" {
			continue
		}
		keep = i
		diff, _ := g.git(ctx, wt, "log", "--reverse", "--patch", "--format=commit %H%n%n%B", c.SHA+"~1.."+head)
		if len(diff) > 60<<10 {
			diff = diff[:60<<10] + "\n[truncated]"
		}
		res.Escalations = append(res.Escalations, Escalation{
			Key:            slug("rule " + c.Subject),
			Title:          "the fixer's change breaks the fixer rules: " + c.Subject,
			Failed:         describeProblem(req.Problem),
			Diagnosis:      Tail(output, 60),
			ProposedChange: diff,
			Rule:           fmt.Sprintf("commit %s %s; the worker rejected it and every commit after it", rule, short(c.SHA)),
		})
		break
	}
	if keep < len(commits) {
		base := req.Rev
		if keep > 0 {
			base = commits[keep-1].SHA
		}
		if _, err := g.git(ctx, wt, "reset", "--quiet", "--hard", base); err != nil {
			return res, err
		}
		head = base
		commits = commits[:keep]
	}
	res.Commits = commits
	res.Head = head
	res.Note = strings.Join(notes, "; ")
	return res, nil
}

// describeProblem is a short account of what the fixer was asked to fix.
func describeProblem(p Problem) string {
	var b strings.Builder
	if p.Build != nil {
		for _, t := range p.Build.Failed() {
			fmt.Fprintf(&b, "- %s `%s`: %s\n", t.Kind, t.Name, oneLine(t.Error, 300))
		}
	}
	if p.Conflict != "" {
		fmt.Fprintf(&b, "- %s\n", p.Conflict)
	}
	return b.String()
}

// readPlain reads a regular file of at most max bytes, refusing anything else
// (a symlink, a directory, a device) the VM may have left in its place.
func readPlain(path string, max int64) (string, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	if fi.Size() > max {
		return "", fmt.Errorf("%s is %d bytes, over %d", filepath.Base(path), fi.Size(), max)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max))
	return string(b), err
}

// patchFiles lists the VM's format-patch files in order. Anything that is not
// a regular NNNN-*.patch file within the limits rejects the whole set: a
// partial set of patches is not the fix the fixer made.
func patchFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(entries) > maxPatches {
		return nil, fmt.Errorf("%d patches, over %d", len(entries), maxPatches)
	}
	var paths []string
	var total int64
	for _, e := range entries {
		name := e.Name()
		if !patchName.MatchString(name) {
			return nil, fmt.Errorf("unexpected %q", name)
		}
		fi, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() || fi.Size() > maxPatch {
			return nil, fmt.Errorf("%s is not a regular file within %d bytes", name, maxPatch)
		}
		total += fi.Size()
		paths = append(paths, filepath.Join(dir, name))
	}
	if total > maxPatchTotal {
		return nil, fmt.Errorf("patches total %d bytes, over %d", total, maxPatchTotal)
	}
	sort.Strings(paths)
	return paths, nil
}

var patchName = regexp.MustCompile(`^[0-9]{4}-[A-Za-z0-9._-]+\.patch$`)

// budgetExceeded reports whether litellm refused a call for the key's budget.
func budgetExceeded(out string) bool {
	s := strings.ToLower(out)
	return strings.Contains(s, "budget") && (strings.Contains(s, "exceeded") || strings.Contains(s, "over budget"))
}

// authFailed reports whether a model call failed to authenticate: litellm
// rejecting the fixer's key, or the provider rejecting litellm's. Fix
// passes only the end of pi's output, where pi's own fatal error is, so a
// build log the fixer quoted earlier does not count.
func authFailed(out string) bool {
	s := strings.ToLower(out)
	return strings.Contains(s, "authenticationerror") || strings.Contains(s, "authentication_error") || strings.Contains(s, "invalid x-api-key")
}

// SetBranch moves the local flake-update branch to rev.
func (a *Activities) SetBranch(ctx context.Context, rev string) error {
	_, err := a.Git.git(ctx, "", "branch", "--force", UpdateBranch, rev)
	return err
}

// RenderTask is the fixer's prompt. pi also reads the repo's AGENTS.md
// itself, from the worktree.
func RenderTask(req FixRequest, wt, model string, diffs map[string]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Fix the homelab-monorepo flake update (attempt %d of %d)\n\n", req.Attempt, MaxFixAttempts)
	fmt.Fprintf(&b, "You are in %s, a git worktree of homelab-monorepo at %s: dev (%s) plus a `nix flake update` commit", wt, short(req.Rev), short(req.Base))
	if len(req.Inputs) > 0 {
		fmt.Fprintf(&b, " that moved %s", strings.Join(req.Inputs, ", "))
	}
	b.WriteString(", plus earlier fixes. The update must build before it can land on dev. Your job: make the change that makes it build again.\n\n")

	if p := req.Problem; p.Conflict != "" {
		fmt.Fprintf(&b, "## Earlier fixes that no longer apply\n\n%s\n\n", p.Conflict)
		b.WriteString("These commits fixed an earlier update; dev has since changed under them, so they no longer apply. Redo what each one was for against the current tree, or leave it out if dev already covers it.\n\n")
		for _, c := range p.Unapplied {
			fmt.Fprintf(&b, "### %s %s\n\n```diff\n%s\n```\n\n", short(c.SHA), c.Subject, Tail(diffs[c.SHA], 400))
		}
	}
	if bld := req.Problem.Build; bld != nil {
		b.WriteString("## What fails to build\n\n")
		for _, t := range bld.Failed() {
			fmt.Fprintf(&b, "- %s `%s`: %s\n", t.Kind, t.Name, firstLines(t.Error, 40))
		}
		b.WriteString("\nThe attribute of a host is `.#nixosConfigurations.<name>.config.system.build.toplevel`; of a check, `.#checks.x86_64-linux.<name>`.\n\n")
		if bld.LogTail != "" {
			fmt.Fprintf(&b, "The end of the build log (the whole log is %s):\n\n```\n%s\n```\n\n", bld.LogFile, bld.LogTail)
		}
	}

	fmt.Fprintf(&b, `## What you may fix

Your job is to adapt this repo to the update, not to work around the update. You may:

- Adapt our NixOS config to a nixpkgs change: an option renamed or removed with a stated replacement, an option whose type changed, a default that changed and must now be set explicitly.
- Follow a rename that nixpkgs' own error message names ("renamed to X", "use X instead").
- Fix our own packages under packages/ so they build with the new dependencies.

Only under hosts/, modules/ and packages/. Each commit fixes one cause.

## What you must not do: escalate instead

If the only fix you can find is one of these, do not make it. Escalate it (below) and leave it to the user:

- Patching any software: a file under patches/, patches, postPatch, substituteInPlace, an overlay that changes a package's source or build.
- Disabling or skipping tests: doCheck = false, disabledTests, skipped test flags.
- Holding a package at an older version: an overlay from an older nixpkgs, a pinned version or source.
- Removing a package, module or feature from a host to get the build through.
- Loosening nixpkgs' safety settings: allowBroken, permittedInsecurePackages, allowUnfree(Predicate), allowUnsupportedSystem.
- Working around a nixpkgs module: disabledModules, lib.mkForce over a nixpkgs default to silence a conflict, turning off an assertion or warning.
- Any change outside hosts/, modules/ and packages/ (flake.nix, flake.lock, k8s/, firmware/, agents/, pki/, secrets/), and any lock change: no `+"`nix flake update`"+` or `+"`nix flake lock`"+`.

The worker checks your commits for these and turns any that break them into an escalation itself, together with every commit after it.

When some breaks are fixable and others are not, fix and commit the allowed ones, and escalate the rest.

## How to escalate

Write /work/result/escalation.json: a JSON list with one object per break you escalate, fields as strings:

- key: a short stable name for the problem, e.g. "openscad-unstable-tests" (later runs update the same issue by it)
- title: one line, e.g. "openscad-unstable 2026-11-25 fails its test suite"
- failed: what fails (targets, the error)
- diagnosis: the cause, with the nixpkgs file or commit you found
- proposed_change: the change you would have made, as a diff or description; do not commit it
- rule: which rule above stops you
- upstream_draft: a short report the user could file upstream, if it is an upstream bug: what broke, where, a minimal reproduction; "" if not

The user gets it as a GitHub issue. Nothing lands until it is fixed on dev.

## How to work

- Find the cause first. Read the error, then the module or package it points at. nixpkgs is in the store: `+"`nix eval --raw .#nixosConfigurations.<host>.pkgs.path`"+` shows where.
- Check each fix: `+"`nix eval --raw <attr>.drvPath`"+` for an evaluation error, `+"`nix build --no-link <attr>`"+` for a build error, for each failing target. You need not build every target; the bot rebuilds everything after you.
- The repo's conventions are in AGENTS.md. Comments describe the present state, not history.
- You have no network except the model: no downloads, no git push. nix uses what is already in the store and the binary caches.
- Commit each fix with git commit, in the repo's commit shape:

      <subject>

      Human Text:
      None

      LLM Text:
      <what broke, why, and what you changed>. Written by %s (flake-bot fixer).

  Do not add a Co-Authored-By trailer.
- If you find neither a fix you are confident in nor a clear diagnosis, commit nothing, write nothing to escalation.json, and say why. A wrong fix that builds is worse than none.

End with a short summary: the cause, what you changed or escalated, and how you checked it.
`, model)
	return b.String()
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = append(lines[:n], "...")
	}
	return strings.Join(lines, "\n  ")
}

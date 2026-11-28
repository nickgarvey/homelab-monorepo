package bot

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
)

// FixWorktree is where the fixer works.
const FixWorktree = "fix"

// MaxFixAttempts is how many times UpdateRun has the fixer try before it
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
}

// ErrTypeBudget is the error type of an attempt litellm refused because the
// fixer's key spent its budget.
const ErrTypeBudget = "FixerBudget"

// Fixer runs the fixer's systemd unit (modules/services/flake-bot.nix): pi,
// on the fix worktree, with network to litellm only and none of the
// worker's credentials. The worker may start that one unit (a polkit rule);
// `systemctl start` on a oneshot returns when it has finished.
type Fixer struct {
	Run       Runner
	Systemctl string
	Unit      string // flake-bot-fixer.service
	// Dir holds task.md, which the unit gives pi as its prompt, and
	// output.txt, where the unit writes pi's output.
	Dir string
	// Model names the model in the task, for the commit messages.
	Model string
}

// Fix has the fixer try to fix req.Problem on top of req.Rev in the fix
// worktree, and reports the commits it made.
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
	if err := os.MkdirAll(f.Dir, 0o750); err != nil {
		return FixResult{}, err
	}
	task := RenderTask(req, wt, f.Model, diffs)
	if err := os.WriteFile(filepath.Join(f.Dir, "task.md"), []byte(task), 0o640); err != nil {
		return FixResult{}, err
	}
	outFile := filepath.Join(f.Dir, "output.txt")
	_ = os.Remove(outFile)

	stop := heartbeatEvery(ctx, time.Minute)
	_, unitErr := f.Run.Run(ctx, Cmd{Name: f.Systemctl, Args: []string{"start", f.Unit}})
	stop()
	if ctx.Err() != nil {
		return FixResult{}, ctx.Err()
	}
	out, _ := os.ReadFile(outFile)
	res := FixResult{Head: req.Rev, Output: Tail(string(out), 60)}
	if budgetExceeded(string(out)) {
		return res, temporal.NewNonRetryableApplicationError("litellm refused the fixer: its budget is spent", ErrTypeBudget, nil, res)
	}
	var notes []string
	if unitErr != nil {
		notes = append(notes, "fixer unit failed: "+Tail(unitErr.Error(), 5))
	}

	head, err := g.RevParse(ctx, wt, "HEAD")
	if err != nil {
		return res, err
	}
	if head != req.Rev {
		if _, err := g.git(ctx, wt, "merge-base", "--is-ancestor", req.Rev, head); err != nil {
			notes = append(notes, fmt.Sprintf("HEAD moved off %s; its commits are ignored", short(req.Rev)))
			head = req.Rev
		}
	}
	if dirty, _ := g.git(ctx, wt, "status", "--porcelain"); dirty != "" {
		notes = append(notes, "uncommitted changes were left and are ignored")
	}
	if head != req.Rev {
		log, err := g.git(ctx, wt, "log", "--reverse", "--format=%H%x00%s", req.Rev+".."+head)
		if err != nil {
			return res, err
		}
		for _, line := range strings.Split(log, "\n") {
			if sha, subject, ok := strings.Cut(line, "\x00"); ok {
				res.Commits = append(res.Commits, Commit{SHA: sha, Subject: subject})
			}
		}
	}
	res.Head = head
	res.Note = strings.Join(notes, "; ")
	return res, nil
}

// budgetExceeded reports whether litellm refused a call for the key's budget.
func budgetExceeded(out string) bool {
	s := strings.ToLower(out)
	return strings.Contains(s, "budget") && (strings.Contains(s, "exceeded") || strings.Contains(s, "over budget"))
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

	fmt.Fprintf(&b, `## How to work

- Find the cause first: an option renamed or removed in nixpkgs, a package renamed, dropped or marked broken, a changed default, a patch in patches/ that no longer applies. Read the error, then the module or package it points at; nixpkgs is in the store (`+"`nix eval --raw .#inputs.nixpkgs.outPath`"+` shows where).
- Make the smallest change that fixes it. Do not touch flake.lock (no `+"`nix flake update`"+`, no `+"`nix flake lock`"+`), secrets/, .sops.yaml or k8s/.
- Check your fix: `+"`nix eval --raw <attr>.drvPath`"+` for an evaluation error, `+"`nix build --no-link <attr>`"+` for a build error, for each failing target. A check of every target is not needed; the bot rebuilds everything after you.
- The repo's conventions are in AGENTS.md. A new file under patches/ needs its header (Upstream, Upstreamable, How, Written, Last checked, Remove when). Comments describe the present state, not history.
- You have no network except the model: no downloads, no git push. nix uses what is already in the store.
- Commit each fix with git commit, in the repo's commit shape:

      <subject>

      Human Text:
      None

      LLM Text:
      <what broke, why, and what you changed>. Written by %s (flake-bot fixer).

  Do not add a Co-Authored-By trailer.
- If you cannot find a fix you are confident in, commit nothing and say why. A wrong fix that builds is worse than none.

End with a short summary: the cause, the change, and how you checked it.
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

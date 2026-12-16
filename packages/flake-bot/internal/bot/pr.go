package bot

import (
	"context"
	"fmt"
	"strings"

	"homelab/flake-bot/internal/ghapp"
)

// PRBranch is the branch on GitHub that carries an update needing the
// user's review: the only branch the bot pushes besides dev.
const PRBranch = "flake-bot/update"

// PullRequests opens and updates the bot's pull request (ghapp.Pulls).
type PullRequests interface {
	Newest(ctx context.Context, branch string) (*ghapp.PR, error)
	Create(ctx context.Context, head, base, title, body string) (ghapp.PR, error)
	Update(ctx context.Context, number int, title, body string) (ghapp.PR, error)
}

// Review is what would land besides the lock update.
type Review struct {
	Base    string
	Head    string
	Commits []Commit
}

// ReviewRequest names the range to review.
type ReviewRequest struct {
	Base string
	Head string
}

// MakeReview lists the commits from Base to Head other than the bot's lock
// update. None means the run lands by itself; any means a pull request.
func (a *Activities) MakeReview(ctx context.Context, req ReviewRequest) (Review, error) {
	r := Review{Base: req.Base, Head: req.Head}
	if req.Base == req.Head {
		return r, nil
	}
	commits, err := a.Git.Patches(ctx, req.Base, req.Head)
	r.Commits = commits
	return r, err
}

// PRRequest is an update to put up for review.
type PRRequest struct {
	Base   string
	Head   string
	Inputs []string
	// Review is the commits besides the lock update; FirstBuild the build
	// that failed before the fixer ran (nil if it built, with carried
	// patches); Fixes the fixer's attempts.
	Review     Review
	FirstBuild *BuildResult `json:",omitempty"`
	Fixes      []FixResult  `json:",omitempty"`
	Model      string
}

// PRResult is the pull request that carries the update.
type PRResult struct {
	Number  int
	URL     string
	Created bool
}

// PublishPR force-pushes Head to PRBranch and opens a pull request into dev,
// or updates the open one.
func (a *Activities) PublishPR(ctx context.Context, req PRRequest) (PRResult, error) {
	if a.Pulls == nil {
		return PRResult{}, fmt.Errorf("no GitHub pull request client")
	}
	if req.Model == "" && a.Fixer != nil {
		req.Model = a.Fixer.Model
	}
	if _, err := a.Git.git(ctx, "", "push", "--quiet", "--force", "origin", req.Head+":refs/heads/"+PRBranch); err != nil {
		return PRResult{}, err
	}
	title, body := renderPR(req)
	pr, err := a.Pulls.Newest(ctx, PRBranch)
	if err != nil {
		return PRResult{}, err
	}
	if pr != nil && pr.State == "open" {
		up, err := a.Pulls.Update(ctx, pr.Number, title, body)
		return PRResult{Number: up.Number, URL: up.URL}, err
	}
	created, err := a.Pulls.Create(ctx, PRBranch, DevBranch, title, body)
	return PRResult{Number: created.Number, URL: created.URL, Created: true}, err
}

// rejected reports whether the user closed, without merging, the pull
// request for exactly this flake-update head: then its commits are dropped.
func (a *Activities) rejected(ctx context.Context, head string) (int, error) {
	if a.Pulls == nil || head == "" {
		return 0, nil
	}
	pr, err := a.Pulls.Newest(ctx, PRBranch)
	if err != nil || pr == nil {
		return 0, err
	}
	if pr.State == "closed" && !pr.Merged && pr.HeadSHA == head {
		return pr.Number, nil
	}
	return 0, nil
}

func renderPR(req PRRequest) (string, string) {
	title := "Flake update"
	if len(req.Inputs) > 0 {
		title += ": " + strings.Join(req.Inputs, ", ")
	}
	if len(req.Fixes) > 0 {
		title += " (with fixes)"
	}
	if len(title) > 200 {
		title = fmt.Sprintf("Flake update: %d inputs (with fixes)", len(req.Inputs))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "`nix flake update` on `dev` (%s)", short(req.Base))
	if len(req.Inputs) > 0 {
		fmt.Fprintf(&b, " moved %s", strings.Join(req.Inputs, ", "))
	}
	b.WriteString(". Every host and check builds with the commits below on top. Clean updates land on `dev` by themselves; this one waits for you because of them.\n\n")
	b.WriteString("Merge (any method) to land it. Close without merging to reject: the next run drops these commits and starts over.\n\n")

	b.WriteString("## Commits besides the lock update\n\n")
	for _, c := range req.Review.Commits {
		fmt.Fprintf(&b, "- %s %s\n", short(c.SHA), c.Subject)
	}
	if fb := req.FirstBuild; fb != nil {
		b.WriteString("\n## What failed before the fix\n\n")
		for _, t := range fb.Failed() {
			fmt.Fprintf(&b, "- %s `%s`: %s\n", t.Kind, t.Name, oneLine(t.Error, 200))
		}
	}
	for i, f := range req.Fixes {
		if len(f.Commits) == 0 && f.Output == "" {
			continue
		}
		fmt.Fprintf(&b, "\n## Fixer, attempt %d (%s)\n\n", i+1, req.Model)
		if f.Note != "" {
			fmt.Fprintf(&b, "Note: %s\n\n", f.Note)
		}
		if f.Output != "" {
			fmt.Fprintf(&b, "<details><summary>Its summary</summary>\n\n%s\n\n</details>\n", strings.TrimSpace(f.Output))
		}
	}
	if len(req.Fixes) == 0 {
		b.WriteString("\nThese are patches carried from an earlier run that `dev` does not have yet.\n")
	}
	b.WriteString("\n---\nOpened by flake-bot (packages/flake-bot); the branch is force-pushed on each run while this is open.\n")
	return title, b.String()
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n] + "…"
	}
	return s
}

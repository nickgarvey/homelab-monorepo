package ghapp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// Issue is an issue, as far as the bot needs one.
type Issue struct {
	Number int    `json:"number"`
	URL    string `json:"html_url"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	State  string `json:"state"`
}

// Issues opens, updates and closes the bot's issues on one repository as
// the App. It shares Pulls' client.
type Issues struct{ *Pulls }

// OpenWithLabel lists the open issues (not pull requests) carrying label.
func (i Issues) OpenWithLabel(ctx context.Context, label string) ([]Issue, error) {
	q := url.Values{"labels": {label}, "state": {"open"}, "per_page": {"100"}}
	var raw []struct {
		Issue
		PullRequest *struct{} `json:"pull_request"`
	}
	if err := i.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/%s/issues?%s", i.Owner, i.Repo, q.Encode()), nil, &raw); err != nil {
		return nil, err
	}
	var out []Issue
	for _, r := range raw {
		if r.PullRequest == nil {
			out = append(out, r.Issue)
		}
	}
	return out, nil
}

// EnsureLabel creates label if the repository does not have it.
func (i Issues) EnsureLabel(ctx context.Context, label, color, description string) error {
	err := i.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/%s/labels/%s", i.Owner, i.Repo, url.PathEscape(label)), nil, nil)
	if err == nil {
		return nil
	}
	return i.do(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/%s/labels", i.Owner, i.Repo),
		map[string]any{"name": label, "color": color, "description": description}, nil)
}

// Create opens an issue with label.
func (i Issues) Create(ctx context.Context, title, body, label string) (Issue, error) {
	var out Issue
	err := i.do(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/%s/issues", i.Owner, i.Repo),
		map[string]any{"title": title, "body": body, "labels": []string{label}}, &out)
	return out, err
}

// Update sets an issue's title and body.
func (i Issues) Update(ctx context.Context, number int, title, body string) (Issue, error) {
	var out Issue
	err := i.do(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/%s/issues/%d", i.Owner, i.Repo, number),
		map[string]any{"title": title, "body": body}, &out)
	return out, err
}

// Close comments on an issue and closes it.
func (i Issues) Close(ctx context.Context, number int, comment string) error {
	if err := i.do(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/%s/issues/%d/comments", i.Owner, i.Repo, number),
		map[string]any{"body": comment}, nil); err != nil {
		return err
	}
	return i.do(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/%s/issues/%d", i.Owner, i.Repo, number),
		map[string]any{"state": "closed", "state_reason": "completed"}, nil)
}

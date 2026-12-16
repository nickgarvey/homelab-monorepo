package ghapp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// PR is a pull request, as far as the bot needs one.
type PR struct {
	Number  int    `json:"number"`
	URL     string `json:"html_url"`
	State   string `json:"state"` // open, closed
	Merged  bool   `json:"-"`
	HeadSHA string `json:"-"`
	// CreatedAt is when the pull request was opened.
	CreatedAt time.Time `json:"created_at"`
}

type apiPR struct {
	PR
	MergedAt *string `json:"merged_at"`
	Head     struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

func (p apiPR) pr() PR {
	out := p.PR
	out.Merged = p.MergedAt != nil
	out.HeadSHA = p.Head.SHA
	return out
}

// Pulls opens and updates pull requests on one repository as the App.
type Pulls struct {
	App   *App
	Owner string
	Repo  string
}

func (p *Pulls) do(ctx context.Context, method, path string, body, out any) error {
	tok, err := p.App.Token(ctx)
	if err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.App.BaseURL+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.App.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("%s %s: GitHub answered %s: %s", method, path, resp.Status, msg)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Newest returns the newest pull request (open or closed) whose head is
// branch on this repository, or nil if there is none.
func (p *Pulls) Newest(ctx context.Context, branch string) (*PR, error) {
	q := url.Values{"head": {p.Owner + ":" + branch}, "state": {"all"}, "sort": {"created"},
		"direction": {"desc"}, "per_page": {"1"}}
	var prs []apiPR
	if err := p.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/%s/pulls?%s", p.Owner, p.Repo, q.Encode()), nil, &prs); err != nil {
		return nil, err
	}
	if len(prs) == 0 {
		return nil, nil
	}
	pr := prs[0].pr()
	return &pr, nil
}

// Create opens a pull request from head into base.
func (p *Pulls) Create(ctx context.Context, head, base, title, body string) (PR, error) {
	var out apiPR
	err := p.do(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/%s/pulls", p.Owner, p.Repo),
		map[string]any{"head": head, "base": base, "title": title, "body": body, "maintainer_can_modify": true}, &out)
	return out.pr(), err
}

// Update sets an open pull request's title and body.
func (p *Pulls) Update(ctx context.Context, number int, title, body string) (PR, error) {
	var out apiPR
	err := p.do(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/%s/pulls/%d", p.Owner, p.Repo, number),
		map[string]any{"title": title, "body": body}, &out)
	return out.pr(), err
}

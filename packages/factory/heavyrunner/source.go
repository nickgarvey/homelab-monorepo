package heavyrunner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// GitSource bundles the workspace from a git repository: it fetches the
// request's Ref from its Repo into a bare cache and bundles it under
// refs/factory/workspace.
type GitSource struct {
	Run Commands
	Git string
	// Cache is a bare repository the worker keeps, so each fetch moves only
	// what is new.
	Cache string
}

// WorkspaceRef is the ref the bundle holds.
const WorkspaceRef = "refs/factory/workspace"

func (g GitSource) git(ctx context.Context, args ...string) (string, error) {
	out, err := g.Run.Run(ctx, Cmd{Name: g.Git, Args: append([]string{"-C", g.Cache}, args...),
		Env: []string{"GIT_TERMINAL_PROMPT=0"}})
	return strings.TrimSpace(string(out)), err
}

func (g GitSource) Bundle(ctx context.Context, req StageRequest, dst string) (string, string, error) {
	if req.Repo == "" || req.Ref == "" || strings.HasPrefix(req.Ref, "-") || strings.HasPrefix(req.Repo, "-") {
		return "", "", fmt.Errorf("repo %q and ref %q are required", req.Repo, req.Ref)
	}
	if _, err := os.Stat(filepath.Join(g.Cache, "HEAD")); err != nil {
		if _, err := g.Run.Run(ctx, Cmd{Name: g.Git, Args: []string{"init", "--quiet", "--bare", g.Cache}}); err != nil {
			return "", "", err
		}
	}
	if _, err := g.git(ctx, "fetch", "--quiet", "--no-tags", "--", req.Repo, "+"+req.Ref+":"+WorkspaceRef); err != nil {
		// A commit id is not a ref the remote advertises; fetch it by id.
		if _, err2 := g.git(ctx, "fetch", "--quiet", "--no-tags", "--", req.Repo, req.Ref); err2 != nil {
			return "", "", err
		}
		if _, err := g.git(ctx, "update-ref", WorkspaceRef, "FETCH_HEAD"); err != nil {
			return "", "", err
		}
	}
	base, err := g.git(ctx, "rev-parse", "--verify", WorkspaceRef+"^{commit}")
	if err != nil {
		return "", "", err
	}
	if _, err := g.git(ctx, "bundle", "create", "--quiet", dst, WorkspaceRef); err != nil {
		return "", "", err
	}
	return WorkspaceRef, base, nil
}

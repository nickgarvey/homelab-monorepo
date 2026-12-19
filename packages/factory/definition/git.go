package definition

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"path"
	"strings"
	"testing/fstest"
)

// GitTree reads directory dir of commit rev in the git repository at repo.
// It returns the tree as a file system rooted at dir, and rev resolved to a
// full commit hash. Symlinks in the tree are kept as symlinks, so Resolve
// rejects them.
func GitTree(ctx context.Context, repo, rev, dir string) (fs.FS, string, error) {
	out, err := git(ctx, repo, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return nil, "", err
	}
	commit := strings.TrimSpace(string(out))
	dir = path.Clean(strings.Trim(dir, "/"))
	if dir == "" || dir == "." || strings.HasPrefix(dir, "..") {
		return nil, "", fmt.Errorf("factory directory %q: must be a path inside the repository", dir)
	}
	archive, err := git(ctx, repo, "archive", "--format=tar", commit, "--", dir)
	if err != nil {
		return nil, "", err
	}
	fsys := fstest.MapFS{}
	tr := tar.NewReader(bytes.NewReader(archive))
	prefix := dir + "/"
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, "", fmt.Errorf("reading git archive: %w", err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name := strings.TrimSuffix(h.Name, "/")
		if name == dir || !strings.HasPrefix(name, prefix) {
			continue
		}
		rel := strings.TrimPrefix(name, prefix)
		switch h.Typeflag {
		case tar.TypeDir:
			fsys[rel] = &fstest.MapFile{Mode: fs.ModeDir | 0o755}
		case tar.TypeReg:
			data, err := io.ReadAll(tr)
			if err != nil {
				return nil, "", err
			}
			fsys[rel] = &fstest.MapFile{Data: data, Mode: 0o644}
		case tar.TypeSymlink:
			fsys[rel] = &fstest.MapFile{Data: []byte(h.Linkname), Mode: fs.ModeSymlink | 0o777}
		default:
			fsys[rel] = &fstest.MapFile{Mode: fs.ModeIrregular}
		}
	}
	if _, ok := fsys["factory.yaml"]; !ok {
		return nil, "", fmt.Errorf("%s has no %s/factory.yaml", commit, dir)
	}
	return fsys, commit, nil
}

// ResolveCommit resolves the factory definition in directory dir of commit
// rev of the repository at repo. Unless opts.FlakeRef is set, images are
// built from that commit of the same repository.
func ResolveCommit(ctx context.Context, repo, rev, dir string, opts Options) (*Factory, error) {
	fsys, commit, err := GitTree(ctx, repo, rev, dir)
	if err != nil {
		return nil, err
	}
	if opts.FlakeRef == "" {
		opts.FlakeRef = fmt.Sprintf("git+file://%s?rev=%s", repo, commit)
	}
	f, err := Resolve(ctx, fsys, opts)
	if err != nil {
		return nil, err
	}
	f.Commit = commit
	return f, nil
}

func git(ctx context.Context, repo string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

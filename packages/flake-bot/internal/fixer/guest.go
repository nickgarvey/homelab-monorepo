package fixer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"homelab/flake-bot/internal/bot"
)

// Guest is the fix attempt inside the VM. It runs as root: git and pi run as
// User, and only the hand-back to Out, at the end, is done as root (virtiofs
// writes on the host with the guest's uid, and only root's maps to an owner
// the host expects).
type Guest struct {
	Run      bot.Runner
	Git      string
	Pi       string
	NixStore string
	// In is the read-only job (task.md, start.bundle, store-db); Out the
	// directory the host reads back.
	In, Out string
	// Work is User's home: the clone, pi's config, the results.
	Work string
	User string
	// PiModels and PiSettings are pi's models.json and settings.json.
	PiModels, PiSettings string
	// KeyFile is the litellm key (a systemd credential).
	KeyFile string
	// Env is added to pi's and git's environment (the bot's git identity).
	Env []string
}

// LoadDB registers the host's store paths in the guest's database.
func (g *Guest) LoadDB(ctx context.Context) error {
	db, err := os.ReadFile(filepath.Join(g.In, "store-db"))
	if err != nil {
		return err
	}
	_, err = g.Run.Run(ctx, bot.Cmd{Name: g.NixStore, Args: []string{"--load-db"}, Stdin: db})
	return err
}

// RunOnce clones the bundle, runs pi on the task and hands back pi's output
// and its commits as format-patch files. A failure of pi is reported in
// pi-status, not as an error: whatever pi committed is still handed back.
func (g *Guest) RunOnce(ctx context.Context) error {
	cred, err := g.credential()
	if err != nil {
		return err
	}
	key, err := os.ReadFile(g.KeyFile)
	if err != nil {
		return fmt.Errorf("litellm key: %w", err)
	}
	result := filepath.Join(g.Work, "result")
	piDir := filepath.Join(g.Work, ".pi")
	repo := filepath.Join(g.Work, "repo")
	for _, d := range []string{result, filepath.Join(result, "patches"), piDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
		if err := os.Chown(d, int(cred.Uid), int(cred.Gid)); err != nil {
			return err
		}
	}
	// The worker's fetcher caches, so nix evaluates the flake without the
	// network. A copy: nothing here goes back to the host.
	if tarPath := filepath.Join(g.In, "nix-cache.tar"); fileExists(tarPath) {
		cache := filepath.Join(g.Work, ".cache")
		if err := os.MkdirAll(cache, 0o755); err != nil {
			return err
		}
		if err := os.Chown(cache, int(cred.Uid), int(cred.Gid)); err != nil {
			return err
		}
		if err := unpackCache(tarPath, filepath.Join(cache, "nix"), int(cred.Uid), int(cred.Gid)); err != nil {
			return fmt.Errorf("nix cache: %w", err)
		}
	}
	for src, dst := range map[string]string{g.PiModels: "models.json", g.PiSettings: "settings.json"} {
		b, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(piDir, dst), b, 0o644); err != nil {
			return err
		}
	}
	defer g.handBack(result)

	env := append([]string{"HOME=" + g.Work}, g.Env...)
	as := func(c bot.Cmd) ([]byte, error) {
		c.Credential, c.Env = cred, append(env, c.Env...)
		return g.Run.Run(ctx, c)
	}
	if _, err := as(bot.Cmd{Dir: g.Work, Name: g.Git, Args: []string{"clone", "--quiet", filepath.Join(g.In, "start.bundle"), repo}}); err != nil {
		return err
	}
	start, err := as(bot.Cmd{Dir: repo, Name: g.Git, Args: []string{"rev-parse", "HEAD"}})
	if err != nil {
		return err
	}
	task, err := os.ReadFile(filepath.Join(g.In, "task.md"))
	if err != nil {
		return err
	}

	out, err := os.Create(filepath.Join(result, "output.txt"))
	if err != nil {
		return err
	}
	// The task goes in on stdin: Linux caps one argument at 128 KiB, and the
	// diffs and build log in a task can pass that.
	_, piErr := as(bot.Cmd{Dir: repo, Name: g.Pi, Stdin: task, Stdout: out, Stderr: out,
		Env: []string{"LITELLM_KEY=" + strings.TrimSpace(string(key)), "PI_CODING_AGENT_DIR=" + piDir,
			"PI_SKIP_VERSION_CHECK=1", "PI_TELEMETRY=0"},
		Args: []string{"--print", "--no-session", "--offline", "--no-extensions", "--no-skills",
			"--no-prompt-templates", "--no-mcp", "--no-themes", "--model", "litellm/flake-fixer"}})
	status := "0"
	if piErr != nil {
		status = "1"
		// Without this a pi that never started leaves an empty output.txt.
		fmt.Fprintf(out, "\npi failed: %v\n", piErr)
	}
	out.Close()
	if err := os.WriteFile(filepath.Join(result, "pi-status"), []byte(status+"\n"), 0o644); err != nil {
		return err
	}
	_, err = as(bot.Cmd{Dir: repo, Name: g.Git, Args: []string{"format-patch", "--quiet",
		"--output-directory", filepath.Join(result, "patches"), strings.TrimSpace(string(start)) + "..HEAD"}})
	return err
}

func fileExists(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}

func (g *Guest) credential() (*syscall.Credential, error) {
	u, err := lookup(g.User)
	if err != nil {
		return nil, err
	}
	return u, nil
}

// handBack copies the results to Out as root: plain files only, so nothing
// pi left (a symlink, a device) reaches the host as anything but its bytes.
func (g *Guest) handBack(result string) {
	copyPlain := func(src, dst string) {
		fi, err := os.Lstat(src)
		if err != nil || !fi.Mode().IsRegular() {
			return
		}
		in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return
		}
		defer in.Close()
		o, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return
		}
		defer o.Close()
		_, _ = io.Copy(o, io.LimitReader(in, 16<<20))
	}
	copyPlain(filepath.Join(result, "output.txt"), filepath.Join(g.Out, "output.txt"))
	copyPlain(filepath.Join(result, "pi-status"), filepath.Join(g.Out, "pi-status"))
	copyPlain(filepath.Join(result, "escalation.json"), filepath.Join(g.Out, "escalation.json"))
	patches := filepath.Join(g.Out, "patches")
	if err := os.Mkdir(patches, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return
	}
	entries, _ := os.ReadDir(filepath.Join(result, "patches"))
	for _, e := range entries {
		copyPlain(filepath.Join(result, "patches", e.Name()), filepath.Join(patches, e.Name()))
	}
}

// lookup resolves a user name from /etc/passwd (the guest has no NSS
// modules beyond files, and os/user needs cgo for anything else).
func lookup(name string) (*syscall.Credential, error) {
	b, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 4 && f[0] == name {
			uid, err1 := strconv.ParseUint(f[2], 10, 32)
			gid, err2 := strconv.ParseUint(f[3], 10, 32)
			if err1 != nil || err2 != nil {
				return nil, fmt.Errorf("user %s: bad uid/gid", name)
			}
			return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}, nil
		}
	}
	return nil, fmt.Errorf("user %s not found", name)
}

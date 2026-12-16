package fixer

import (
	"archive/tar"
	"context"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"homelab/flake-bot/internal/bot"
)

type fakeRunner struct {
	mu    sync.Mutex
	calls []string
	fn    func(c bot.Cmd) (string, error)
}

func (f *fakeRunner) Run(_ context.Context, c bot.Cmd) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, c.Name+" "+strings.Join(c.Args, " "))
	f.mu.Unlock()
	out, err := f.fn(c)
	return []byte(out), err
}

func newHost(t *testing.T, fn func(bot.Cmd) (string, error)) (*Host, *fakeRunner) {
	t.Helper()
	d := t.TempDir()
	in := filepath.Join(d, "in")
	require.NoError(t, os.MkdirAll(in, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(in, "task.md"), []byte("task"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(in, "start.bundle"), []byte("bundle"), 0o644))
	out := filepath.Join(d, "out")
	require.NoError(t, os.MkdirAll(filepath.Join(out, "patches"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(out, "patches", "0001-old.patch"), []byte("stale"), 0o644))
	overlay := filepath.Join(d, "overlay.img")
	require.NoError(t, os.WriteFile(overlay, []byte("old"), 0o644))
	f := &fakeRunner{fn: fn}
	return &Host{Run: f, Systemctl: "systemctl", NixStore: "nix-store", VM: "flake-fixer",
		Overlay: overlay, In: in, Out: out, Poll: time.Millisecond}, f
}

func TestHostRunOnce(t *testing.T) {
	polls := 0
	h, f := newHost(t, func(c bot.Cmd) (string, error) {
		switch strings.Join(append([]string{c.Name}, c.Args...), " ") {
		case "nix-store --dump-db":
			_, err := c.Stdout.Write([]byte("db-dump"))
			return "", err
		case "systemctl start microvm@flake-fixer.service":
			return "", nil
		case "systemctl show -P ActiveState microvm@flake-fixer.service":
			polls++
			if polls < 3 {
				return "active\n", nil
			}
			return "inactive\n", nil
		}
		return "", errors.New("unexpected")
	})
	require.NoError(t, h.RunOnce(context.Background()))
	db, err := os.ReadFile(filepath.Join(h.In, "store-db"))
	require.NoError(t, err)
	require.Equal(t, "db-dump", string(db))
	_, err = os.Stat(h.Overlay)
	require.True(t, os.IsNotExist(err), "the overlay is made afresh")
	entries, _ := os.ReadDir(h.Out)
	require.Empty(t, entries, "out/ starts empty: nothing stale is read back")
	require.Equal(t, 3, polls)
	require.Contains(t, f.calls, "systemctl start microvm@flake-fixer.service")
}

func TestHostStopsOnTimeout(t *testing.T) {
	h, f := newHost(t, func(c bot.Cmd) (string, error) {
		if c.Name == "nix-store" {
			return "", nil
		}
		if len(c.Args) > 0 && c.Args[0] == "show" {
			return "active\n", nil
		}
		return "", nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	require.Error(t, h.RunOnce(ctx))
	require.Contains(t, f.calls, "systemctl stop microvm@flake-fixer.service")
}

func TestHostRefusesSymlinkedJob(t *testing.T) {
	h, _ := newHost(t, func(bot.Cmd) (string, error) { return "", nil })
	require.NoError(t, os.Remove(filepath.Join(h.In, "task.md")))
	require.NoError(t, os.Symlink("/etc/shadow", filepath.Join(h.In, "task.md")))
	require.ErrorContains(t, h.RunOnce(context.Background()), "not a regular file")
}

func TestCacheRoundTrip(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "cache")
	require.NoError(t, os.MkdirAll(filepath.Join(src, "tarball-cache-v2", "objects"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(src, "eval-cache-v6"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(src, "fetcher-cache-v4.sqlite"), []byte("db"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "tarball-cache-v2", "objects", "ab"), []byte("obj"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "eval-cache-v6", "x.sqlite"), []byte("eval"), 0o644))
	require.NoError(t, os.Symlink("/etc/shadow", filepath.Join(src, "tarball-cache-v2", "link")))
	tarPath := filepath.Join(d, "c.tar")
	require.NoError(t, packCache(src, tarPath))

	dst := filepath.Join(d, "out")
	require.NoError(t, unpackCache(tarPath, dst, os.Getuid(), os.Getgid()))
	b, err := os.ReadFile(filepath.Join(dst, "tarball-cache-v2", "objects", "ab"))
	require.NoError(t, err)
	require.Equal(t, "obj", string(b))
	_, err = os.Stat(filepath.Join(dst, "fetcher-cache-v4.sqlite"))
	require.NoError(t, err)
	_, err = os.Lstat(filepath.Join(dst, "eval-cache-v6"))
	require.True(t, os.IsNotExist(err), "the eval cache stays behind")
	_, err = os.Lstat(filepath.Join(dst, "tarball-cache-v2", "link"))
	require.True(t, os.IsNotExist(err), "symlinks are not packed")
}

func TestUnpackCacheRefusesEscapes(t *testing.T) {
	d := t.TempDir()
	tarPath := filepath.Join(d, "evil.tar")
	f, err := os.Create(tarPath)
	require.NoError(t, err)
	tw := tar.NewWriter(f)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "../escaped", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}))
	_, err = tw.Write([]byte("x"))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, f.Close())
	require.ErrorContains(t, unpackCache(tarPath, filepath.Join(d, "dst"), os.Getuid(), os.Getgid()), "escapes")
	_, err = os.Lstat(filepath.Join(d, "escaped"))
	require.True(t, os.IsNotExist(err))
}

func TestHandBackCopiesPlainFilesOnly(t *testing.T) {
	d := t.TempDir()
	result, out := filepath.Join(d, "result"), filepath.Join(d, "out")
	require.NoError(t, os.MkdirAll(filepath.Join(result, "patches"), 0o755))
	require.NoError(t, os.MkdirAll(out, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(result, "output.txt"), []byte("done"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(result, "patches", "0001-fix.patch"), []byte("diff"), 0o644))
	require.NoError(t, os.Symlink("/etc/hostname", filepath.Join(result, "patches", "0002-link.patch")))
	require.NoError(t, os.Symlink("/etc/hostname", filepath.Join(result, "pi-status")))
	(&Guest{Out: out}).handBack(result)

	b, err := os.ReadFile(filepath.Join(out, "output.txt"))
	require.NoError(t, err)
	require.Equal(t, "done", string(b))
	entries, _ := os.ReadDir(filepath.Join(out, "patches"))
	require.Len(t, entries, 1)
	require.Equal(t, "0001-fix.patch", entries[0].Name())
	_, err = os.Lstat(filepath.Join(out, "pi-status"))
	require.True(t, os.IsNotExist(err))
}

// TestGuestPiTaskOnStdin gives pi a task larger than Linux allows in one
// argument, and has pi fail: the task arrives whole on stdin, and output.txt
// says why pi failed.
func TestGuestPiTaskOnStdin(t *testing.T) {
	me, err := user.Current()
	require.NoError(t, err)
	d := t.TempDir()
	in, out, work := filepath.Join(d, "in"), filepath.Join(d, "out"), filepath.Join(d, "work")
	for _, p := range []string{in, out, work} {
		require.NoError(t, os.MkdirAll(p, 0o755))
	}
	task := strings.Repeat("a diff line\n", 20000)
	require.NoError(t, os.WriteFile(filepath.Join(in, "task.md"), []byte(task), 0o644))
	for _, f := range []string{"key", "models", "settings"} {
		require.NoError(t, os.WriteFile(filepath.Join(d, f), []byte("x"), 0o644))
	}
	var pi bot.Cmd
	f := &fakeRunner{fn: func(c bot.Cmd) (string, error) {
		if c.Name == "pi" {
			pi = c
			return "", errors.New("could not start")
		}
		return "abc\n", nil
	}}
	g := &Guest{Run: f, Git: "git", Pi: "pi", In: in, Out: out, Work: work, User: me.Username,
		PiModels: filepath.Join(d, "models"), PiSettings: filepath.Join(d, "settings"), KeyFile: filepath.Join(d, "key")}
	require.NoError(t, g.RunOnce(context.Background()))

	require.Equal(t, task, string(pi.Stdin))
	require.NotContains(t, strings.Join(pi.Args, " "), "a diff line")
	b, err := os.ReadFile(filepath.Join(out, "output.txt"))
	require.NoError(t, err)
	require.Contains(t, string(b), "pi failed: could not start")
	b, err = os.ReadFile(filepath.Join(out, "pi-status"))
	require.NoError(t, err)
	require.Equal(t, "1\n", string(b))
}

// Package fixer runs the flake-bot fixer's MicroVM
// (modules/microvm/flake-fixer.nix): Host on wabbajack, one boot per fix
// attempt; Guest inside the VM, pi on a clone of the job's bundle.
package fixer

import (
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"homelab/flake-bot/internal/bot"
)

// Host is one fix attempt on the host, run as root by flake-bot-fixer.service.
type Host struct {
	Run       bot.Runner
	Systemctl string
	NixStore  string
	// VM is the MicroVM's name; its unit is microvm@<VM>.service.
	VM string
	// Overlay is the VM's writable store image, removed so every boot
	// starts with an empty overlay.
	Overlay string
	// In and Out are the job directories: In the worker's (it has written
	// task.md and start.bundle), Out made afresh here, root's.
	In, Out string
	// InOwner owns In, so the worker can replace it next time.
	InOwner string
	// NixCache is the worker's nix cache directory, packed into In for the
	// guest (it is never shared with the VM, and nothing comes back).
	NixCache string
	Poll     time.Duration
}

func (h *Host) unit() string { return "microvm@" + h.VM + ".service" }

// RunOnce prepares the job, boots the VM and waits for it to power off. If
// ctx ends first (systemd's start timeout), it stops the VM.
func (h *Host) RunOnce(ctx context.Context) error {
	for _, f := range []string{"task.md", "start.bundle"} {
		if fi, err := os.Lstat(filepath.Join(h.In, f)); err != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("job: %s/%s is missing or not a regular file", h.In, f)
		}
	}
	if err := os.Remove(h.Overlay); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.RemoveAll(h.Out); err != nil {
		return err
	}
	if err := os.Mkdir(h.Out, 0o755); err != nil {
		return err
	}
	if err := h.dumpDB(ctx); err != nil {
		return err
	}
	if h.NixCache != "" {
		if err := packCache(h.NixCache, filepath.Join(h.In, "nix-cache.tar")); err != nil {
			return err
		}
		if err := h.giveIn("nix-cache.tar"); err != nil {
			return err
		}
	}

	if _, err := h.Run.Run(ctx, bot.Cmd{Name: h.Systemctl, Args: []string{"start", h.unit()}}); err != nil {
		return err
	}
	for {
		state, err := h.Run.Run(ctx, bot.Cmd{Name: h.Systemctl, Args: []string{"show", "-P", "ActiveState", h.unit()}})
		if err != nil && ctx.Err() == nil {
			return err
		}
		if s := strings.TrimSpace(string(state)); s == "inactive" || s == "failed" {
			return nil
		}
		select {
		case <-ctx.Done():
			stop, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_, _ = h.Run.Run(stop, bot.Cmd{Name: h.Systemctl, Args: []string{"stop", h.unit()}})
			return fmt.Errorf("fix attempt stopped: %w", ctx.Err())
		case <-time.After(h.Poll):
		}
	}
}

// dumpDB writes the host's store database for the guest to load, so the
// paths of the read-only store it shares are valid there too.
func (h *Host) dumpDB(ctx context.Context) error {
	tmp := filepath.Join(h.In, "store-db.tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = h.Run.Run(ctx, bot.Cmd{Name: h.NixStore, Args: []string{"--dump-db"}, Stdout: f})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("dump store db: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(h.In, "store-db")); err != nil {
		return err
	}
	return h.giveIn("store-db")
}

// giveIn hands a file this root process wrote in In to InOwner, so the
// worker can replace it next time.
func (h *Host) giveIn(name string) error {
	if h.InOwner == "" {
		return nil
	}
	u, err := user.Lookup(h.InOwner)
	if err != nil {
		return err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	return os.Lchown(filepath.Join(h.In, name), uid, gid)
}

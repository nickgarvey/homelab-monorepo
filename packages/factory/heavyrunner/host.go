package heavyrunner

import (
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Host is one boot of the VM, run as root by factory-heavy-vm.service.
type Host struct {
	Run       Commands
	Systemctl string
	NixStore  string
	// VM is the MicroVM's name; its unit is microvm@<VM>.service.
	VM string
	// Overlay is the VM's writable store image, removed so every boot
	// starts with an empty overlay.
	Overlay string
	// In is the worker's (it has written job.json, prompt.md and the
	// bundle); Out is made afresh here, root's.
	In, Out string
	// InOwner owns In, so the worker can replace what is written here.
	InOwner string
	Poll    time.Duration
}

func (h *Host) unit() string { return "microvm@" + h.VM + ".service" }

// RunOnce prepares the boot, starts the VM and waits for it to power off.
// When ctx ends first (the unit is stopped, or its start timeout), it stops
// the VM.
func (h *Host) RunOnce(ctx context.Context) error {
	for _, f := range []string{JobFile, PromptFile, BundleFile} {
		if !isRegular(filepath.Join(h.In, f)) {
			return fmt.Errorf("%s/%s is missing or not a regular file", h.In, f)
		}
	}
	// A VM left running by an earlier boot that was not stopped.
	if _, err := h.Run.Run(ctx, Cmd{Name: h.Systemctl, Args: []string{"stop", h.unit()}}); err != nil {
		return err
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
	if _, err := h.Run.Run(ctx, Cmd{Name: h.Systemctl, Args: []string{"start", h.unit()}}); err != nil {
		return err
	}
	for {
		state, err := h.Run.Run(ctx, Cmd{Name: h.Systemctl, Args: []string{"show", "-P", "ActiveState", h.unit()}})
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
			_, _ = h.Run.Run(stop, Cmd{Name: h.Systemctl, Args: []string{"stop", h.unit()}})
			return fmt.Errorf("boot stopped: %w", ctx.Err())
		case <-time.After(h.Poll):
		}
	}
}

// dumpDB writes the host's store database for the guest to load, so the
// paths of the read-only store it shares are valid there too.
func (h *Host) dumpDB(ctx context.Context) error {
	tmp := filepath.Join(h.In, StoreDBFile+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = h.Run.Run(ctx, Cmd{Name: h.NixStore, Args: []string{"--dump-db"}, Stdout: f})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("dump store db: %w", err)
	}
	dst := filepath.Join(h.In, StoreDBFile)
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	if h.InOwner == "" {
		return nil
	}
	u, err := user.Lookup(h.InOwner)
	if err != nil {
		return err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	return os.Lchown(dst, uid, gid)
}

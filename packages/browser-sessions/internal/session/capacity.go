package session

import (
	"context"
	"errors"
	"fmt"
)

// Capacity is what a session VM takes on lydia and what must stay free there.
// SessionMemory and SessionDisk must match the browser-sessions Incus profile
// (modules/virtualisation/incus-browser-sessions.nix: limits.memory and the
// root disk's size).
type Capacity struct {
	// Pool is the Incus storage pool the VMs' disks are on.
	Pool          string
	SessionMemory uint64
	SessionDisk   uint64
	// MemReserve and DiskReserve are kept free for the host and everything
	// else on it.
	MemReserve  uint64
	DiskReserve uint64
}

// ErrNoCapacity is returned by Start when lydia has no room for another
// session VM. Nothing has been created.
var ErrNoCapacity = errors.New("lydia has no room for another browser session")

const gib = 1 << 30

func gibs(b uint64) string { return fmt.Sprintf("%.1f GiB", float64(b)/gib) }

// checkCapacity refuses a new session unless lydia can hold its VM.
//
// A VM's memory is allocated as the guest touches it, so free memory alone
// overstates the room: every session that exists may still grow to its
// limit. Each one's limit minus what it uses now (all of it, for a VM not
// launched yet, or whose use cannot be read) is counted as promised. names are the VMs of every session
// and of every retiring VM.
//
// The caller holds startMu, so no other Start inserts a session meanwhile.
func (m *Manager) checkCapacity(ctx context.Context, names []string) error {
	c := m.cfg.Capacity
	host, err := m.vms.Resources(ctx, c.Pool)
	if err != nil {
		return fmt.Errorf("cannot check lydia's capacity, so no session was started: %w", err)
	}
	var promised uint64
	for _, name := range names {
		used, found, err := m.vms.MemoryUsage(ctx, name)
		if err != nil {
			// A VM that is stopping or being deleted has no process to
			// read ("Invalid PID 0"). Count its memory as promised in
			// full, as for one not launched yet: that errs on the safe
			// side without refusing every start while one VM goes away.
			m.log.Info("counting a VM's memory as promised in full", "vm", name, "err", err)
			used, found = 0, false
		}
		if !found || used < c.SessionMemory {
			promised += c.SessionMemory - min(used, c.SessionMemory)
		}
	}
	if host.MemAvailable < promised+c.SessionMemory+c.MemReserve {
		return fmt.Errorf("%w: %s of memory available, %s more promised to %d existing sessions; "+
			"a session needs %s and %s is kept free. Try again later or end a session",
			ErrNoCapacity, gibs(host.MemAvailable), gibs(promised), len(names),
			gibs(c.SessionMemory), gibs(c.MemReserve))
	}
	if host.PoolFree < c.SessionDisk+c.DiskReserve {
		return fmt.Errorf("%w: %s of disk free in pool %s; a session needs %s and %s is kept free. "+
			"Try again later or end a session",
			ErrNoCapacity, gibs(host.PoolFree), c.Pool, gibs(c.SessionDisk), gibs(c.DiskReserve))
	}
	return nil
}

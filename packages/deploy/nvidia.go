package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Activating a system with another NVIDIA driver version repoints
// /run/opengl-driver at userspace libraries that no longer match the loaded
// kernel module, which stays until a reboot. Anything that loads the driver
// after that fails, so a host with NvidiaGameCheck is not given a new driver
// version while a game is running on it.

// nvidiaLibCmd resolves a driver library on the host. The file it ends at is
// named after the driver version.
const nvidiaLibCmd = "readlink -f /run/opengl-driver/lib/libGLX_nvidia.so.0"

// steamGamesCmd lists the games Steam is running: it starts each one, Proton
// and non-Steam shortcuts included, under a process named `reaper`. Matching
// the process name rather than the command line keeps pgrep from finding the
// remote shell that runs it. pgrep exits 1 when nothing matches.
const steamGamesCmd = "pgrep -x -a reaper"

var (
	nvidiaLibVersion = regexp.MustCompile(`/libGLX_nvidia\.so\.([0-9]+\.[0-9.]+)$`)
	steamAppID       = regexp.MustCompile(`\bSteamLaunch AppId=([0-9]+)`)
)

// activeNvidiaVersion returns the driver version the host's userspace is on,
// or "" if it cannot be read.
func activeNvidiaVersion(r Runner, host Host) string {
	res := SSHRun(r, host, nvidiaLibCmd, 15*time.Second)
	if res.Failed() {
		return ""
	}
	m := nvidiaLibVersion.FindStringSubmatch(strings.TrimSpace(res.Stdout))
	if m == nil {
		return ""
	}
	return m[1]
}

// runningSteamGames returns the Steam app IDs of the games running on the
// host. ok is false if the host could not be asked.
func runningSteamGames(r Runner, host Host) (appIDs []string, ok bool) {
	res := SSHRun(r, host, steamGamesCmd, 15*time.Second)
	if res.Err != nil || res.TimedOut || (res.ExitCode != 0 && res.ExitCode != 1) {
		return nil, false
	}
	for _, line := range strings.Split(res.Stdout, "\n") {
		if m := steamAppID.FindStringSubmatch(line); m != nil {
			appIDs = append(appIDs, m[1])
		}
	}
	return appIDs, true
}

// nvidiaGameBlocks reports whether activating plan on the host would change its
// NVIDIA driver under a running game, and why. An active version that cannot be
// read counts as a change, and a host that cannot be asked about games counts
// as running one.
func nvidiaGameBlocks(r Runner, host Host, plan Plan) (reason string, blocked bool) {
	if !host.NvidiaGameCheck || plan.NvidiaVersion == "" {
		return "", false
	}
	active := activeNvidiaVersion(r, host)
	if active == plan.NvidiaVersion {
		return "", false
	}
	if active == "" {
		active = "unknown"
	}
	change := fmt.Sprintf("NVIDIA driver %s → %s", active, plan.NvidiaVersion)
	games, ok := runningSteamGames(r, host)
	if !ok {
		return change + " and cannot tell whether a game is running (--force to override)", true
	}
	if len(games) > 0 {
		return fmt.Sprintf("%s while a game is running (Steam app %s), --force to override",
			change, strings.Join(games, ", ")), true
	}
	return "", false
}

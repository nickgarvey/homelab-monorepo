package main

import (
	"strings"
	"testing"
)

const (
	nvLib  = "/nix/store/x-nvidia-x11-620.85.02/lib/libGLX_nvidia.so.620.85.02\n"
	reaper = "4848 /home/u/.local/share/Steam/steamrt64/reaper SteamLaunch AppId=2762441279 -- /x/proton waitforexitandrun /x/Game.exe\n"
)

var nvHost = Host{Name: "talos", FlakeName: "talos", NvidiaGameCheck: true}

func nvResps(lib, games RunResult) []FakeResponse {
	return []FakeResponse{
		{Match: MatchContains("libGLX_nvidia"), Result: lib},
		{Match: MatchContains("pgrep"), Result: games},
	}
}

func TestNvidiaGameBlocks(t *testing.T) {
	lib := RunResult{Stdout: nvLib}
	game, noGame := RunResult{Stdout: reaper}, RunResult{ExitCode: 1}
	for _, tc := range []struct {
		name       string
		host       Host
		next       string
		lib, games RunResult
		want       string // substring of the reason; "" = not blocked
	}{
		{"update during game", nvHost, "625.10", lib, game, "620.85.02 → 625.10 while a game is running (Steam app 2762441279)"},
		{"update, no game", nvHost, "625.10", lib, noGame, ""},
		{"same driver during game", nvHost, "620.85.02", lib, game, ""},
		{"unreadable driver during game", nvHost, "625.10", RunResult{ExitCode: 1}, game, "unknown → 625.10"},
		{"unreadable driver, no game", nvHost, "625.10", RunResult{ExitCode: 1}, noGame, ""},
		{"update, ssh fails", nvHost, "625.10", lib, RunResult{ExitCode: 255}, "cannot tell"},
		{"update, query times out", nvHost, "625.10", lib, RunResult{TimedOut: true}, "cannot tell"},
		{"reaper that is not Steam's", nvHost, "625.10", lib, RunResult{Stdout: "9 reaper --x\n"}, ""},
		{"check off for the run", nvHost, "", lib, game, ""},
		{"host without the check", Host{Name: "lydia"}, "625.10", lib, game, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &FakeRunner{Responses: nvResps(tc.lib, tc.games)}
			reason, blocked := nvidiaGameBlocks(r, tc.host, Plan{NvidiaVersion: tc.next})
			if blocked != (tc.want != "") || !strings.Contains(reason, tc.want) {
				t.Errorf("got blocked=%v reason=%q, want %q", blocked, reason, tc.want)
			}
		})
	}
}

func TestPrecheckNvidiaGame(t *testing.T) {
	resps := append(nvResps(RunResult{Stdout: nvLib}, RunResult{Stdout: reaper}),
		upToDateResponses("/nix/store/old")...)
	tops := map[string]Toplevel{"talos": {Drv: "/d", Out: precheckPath, NvidiaVersion: "625.10"}}

	got := PrecheckAll(&FakeRunner{Responses: resps}, []Host{nvHost}, tops, false)[0]
	if !got.Skip || got.Failed {
		t.Errorf("want a policy skip, got Skip=%v Failed=%v", got.Skip, got.Failed)
	}
	if got := PrecheckAll(&FakeRunner{Responses: resps}, []Host{nvHost}, tops, true)[0]; got.Skip {
		t.Errorf("--force should deploy anyway, skipped: %s", got.Reason)
	}
}

// A game that starts after the precheck must still stop the activation.
func TestActivationRechecksNvidiaGame(t *testing.T) {
	for _, force := range []bool{false, true} {
		r := &FakeRunner{Responses: append(nvResps(RunResult{Stdout: nvLib}, RunResult{Stdout: reaper}),
			upToDateResponses(precheckPath)...)}
		ch := make(chan PrecheckResult, 1)
		ch <- PrecheckResult{Host: nvHost, Plan: Plan{SystemPath: precheckPath, NvidiaVersion: "625.10"}}
		close(ch)
		skipped := false
		drainActivations(&DeployContext{Runner: r, Force: force, RebootFlag: RebootFlagNever},
			ch, nil, PipelineOpts{OnFailure: OnFailureStop}, activationResults{
				set:   func(string, HostStatus) {},
				skip:  func(_ string, s HostStatus, _ string) { skipped = s == StatusSkipped },
				inRun: func(string) bool { return false },
			})
		if skipped == force {
			t.Errorf("force=%v: skipped=%v", force, skipped)
		}
		// Deploy begins with its own reachability check.
		if reached := len(r.CallsContaining("echo ok")) > 0; reached != force {
			t.Errorf("force=%v: Deploy ran=%v", force, reached)
		}
	}
}

func TestEvalArgvNvidia(t *testing.T) {
	if argv := strings.Join(EvalArgv(nvHost), " "); !strings.Contains(argv, "hardware.nvidia.package.version") {
		t.Errorf("want the driver version evaluated: %s", argv)
	}
	if argv := strings.Join(EvalArgv(Host{Name: "fus", FlakeName: "fus"}), " "); strings.Contains(argv, "nvidia") {
		t.Errorf("only checked hosts have a driver to evaluate: %s", argv)
	}
}

package main

import (
	"strings"
	"testing"
	"time"
)

// indexOf returns the index of the first call containing s, or -1.
func indexOf(calls []string, s string) int {
	for i, c := range calls {
		if strings.Contains(c, s) {
			return i
		}
	}
	return -1
}

// A k3s node is drained before it reboots and uncordoned after it is back.
func TestRebootDrainsK3sNodeFirst(t *testing.T) {
	host := AllHosts[1]
	if !host.K8sHealthCheck {
		t.Fatalf("%s should be a k3s host", host.Name)
	}
	fake := &FakeRunner{Responses: buildOKResponses(fakeSystemPath)}
	if !rebootAndWait(testCtx(fake), host) {
		t.Fatal("expected the host to come back")
	}
	calls := joinedCalls(fake)
	drain := indexOf(calls, "kubectl drain "+host.Name)
	reboot := indexOf(calls, "systemctl reboot")
	back := indexOf(calls, "echo ok")
	uncordon := indexOf(calls, "kubectl uncordon "+host.Name)
	if drain < 0 || reboot < 0 || uncordon < 0 {
		t.Fatalf("expected drain, reboot and uncordon, got %v", calls)
	}
	if !(drain < reboot && reboot < back && back < uncordon) {
		t.Errorf("want drain < reboot < back online < uncordon, got %d %d %d %d: %v",
			drain, reboot, back, uncordon, calls)
	}
	for _, flag := range []string{"--ignore-daemonsets", "--delete-emptydir-data", "--timeout="} {
		if !strings.Contains(calls[drain], flag) {
			t.Errorf("drain missing %s: %s", flag, calls[drain])
		}
	}
	if strings.Contains(calls[drain], "--force") {
		t.Errorf("drain must not force-delete unmanaged pods: %s", calls[drain])
	}
}

// A failed drain leaves the node uncordoned and not rebooted, and fails the
// host so the rolling deploy stops.
func TestRebootDrainFailureSkipsReboot(t *testing.T) {
	host := AllHosts[1]
	fake := &FakeRunner{Responses: append([]FakeResponse{
		{Match: MatchContains("kubectl drain"), Result: RunResult{ExitCode: 1}},
	}, buildOKResponses(fakeSystemPath)...)}
	var warnings []string
	ctx := testCtx(fake)
	ctx.Warnings = &warnings
	if rebootAndWait(ctx, host) {
		t.Fatal("expected failure when the drain fails")
	}
	calls := joinedCalls(fake)
	if contains(calls, "systemctl reboot") {
		t.Errorf("must not reboot after a failed drain: %v", calls)
	}
	if !contains(calls, "kubectl uncordon "+host.Name) {
		t.Errorf("must uncordon after a failed drain: %v", calls)
	}
	if len(warnings) == 0 || !strings.Contains(warnings[0], "reboot owed") {
		t.Errorf("expected a reboot-owed warning, got %v", warnings)
	}
}

// The node is uncordoned even when it does not come back in time.
func TestRebootUncordonsWhenHostStaysDown(t *testing.T) {
	host := AllHosts[1]
	fake := &FakeRunner{Responses: append([]FakeResponse{
		{Match: MatchContains("echo ok"), Result: RunResult{ExitCode: 255}},
	}, buildOKResponses(fakeSystemPath)...)}
	ctx := testCtx(fake)
	// Advance the clock on every sleep so the reboot wait gives up.
	now := ctx.Now()
	ctx.Now = func() time.Time { return now }
	ctx.Sleeper = func(d time.Duration) { now = now.Add(d) }
	if rebootAndWait(ctx, host) {
		t.Fatal("expected failure when the host stays down")
	}
	if !contains(joinedCalls(fake), "kubectl uncordon "+host.Name) {
		t.Errorf("must uncordon even when the host stays down: %v", joinedCalls(fake))
	}
}

// Hosts outside the cluster are rebooted without any kubectl.
func TestRebootNonK3sHostDoesNotDrain(t *testing.T) {
	host := AllHosts[1]
	host.K8sHealthCheck = false
	fake := &FakeRunner{Responses: buildOKResponses(fakeSystemPath)}
	if !rebootAndWait(testCtx(fake), host) {
		t.Fatal("expected the host to come back")
	}
	if contains(joinedCalls(fake), "kubectl") {
		t.Errorf("non-k3s host must not run kubectl: %v", joinedCalls(fake))
	}
}

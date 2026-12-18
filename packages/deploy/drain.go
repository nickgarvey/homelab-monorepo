package main

import (
	"fmt"
	"time"
)

// drainTimeout bounds `kubectl drain`. Evictions a PodDisruptionBudget refuses
// are retried until then: Longhorn's instance-manager budgets hold while the
// node has the last healthy replica of a volume, which clears once replicas
// rebuild after the previous node's reboot.
const drainTimeout = 10 * time.Minute

// drainNode cordons a k3s node and evicts its pods before a reboot, so
// single-replica workloads restart on another node instead of being down for
// the whole reboot. DaemonSet pods stay (they are on every node), and emptyDir
// contents are lost (a reboot loses them anyway). Pods with no controller are
// not forced: kubectl refuses them, and the drain fails rather than deleting
// something nothing would recreate.
func drainNode(ctx *DeployContext, host Host) bool {
	fmt.Printf("  Draining node %s (up to %s)...\n", host.Name, drainTimeout)
	cctx, cancel := WithTimeout(drainTimeout + time.Minute)
	defer cancel()
	res := ctx.Runner.Run(cctx, []string{
		"kubectl", "drain", host.Name,
		"--ignore-daemonsets", "--delete-emptydir-data",
		fmt.Sprintf("--timeout=%ds", int(drainTimeout.Seconds())),
	}, RunOpts{Stream: true})
	if res.Failed() {
		fmt.Printf("  ✗ drain of %s failed\n", host.Name)
		return false
	}
	fmt.Printf("  ✓ node %s drained\n", host.Name)
	return true
}

// uncordonNode makes the node schedulable again. Safe on a node that is not yet
// Ready: the node controller's not-ready taint keeps pods off it until it is.
// A failure leaves the node cordoned, so it is reported as a warning naming the
// command to run.
func uncordonNode(ctx *DeployContext, host Host) {
	cctx, cancel := WithTimeout(30 * time.Second)
	defer cancel()
	res := ctx.Runner.Run(cctx, []string{"kubectl", "uncordon", host.Name}, RunOpts{})
	if res.Failed() {
		msg := fmt.Sprintf("%s left cordoned: run `kubectl uncordon %s`", host.Name, host.Name)
		fmt.Printf("  ⚠ %s\n", msg)
		ctx.appendWarning(msg)
		return
	}
	fmt.Printf("  ✓ node %s uncordoned\n", host.Name)
}

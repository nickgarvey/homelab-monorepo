// pi-box-create creates one pi-box sandbox on the OpenShell gateway and waits
// for it to be Ready. It is the one step of pi-box (agents/pi-box/pi-box.sh)
// that the openshell CLI cannot do: the sandbox's pod template carries the
// agent-type label (agents.garvey.sh/type), from which the supervisor gets its
// SPIFFE ID and so the agent type's litellm key from agent-token. The CLI
// sets only the sandbox's own labels, never template ones.
//
// It signs in as the user, with the openshell CLI's stored login for the
// gateway (its OIDC token and client certificate), not as agents-worker.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	openshell "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	sdkgateway "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1/gateway"

	"homelab/agents/internal/gateway"
	"homelab/agents/internal/session"
)

// ManagedBy labels pi-box's sandboxes on the gateway, so `pi-box ls` can
// list them and agents-worker's reaper, which takes only its own, leaves
// them alone.
const ManagedBy = "pi-box"

type providers []string

func (p *providers) String() string     { return strings.Join(*p, ",") }
func (p *providers) Set(v string) error { *p = append(*p, v); return nil }

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "pi-box-create:", err)
		os.Exit(1)
	}
}

func run() error {
	gw := flag.String("gateway", "k8s", "gateway name, as the openshell CLI knows it")
	workspace := flag.String("workspace", "agents", "gateway workspace")
	image := flag.String("image", "", "sandbox image reference")
	policyFile := flag.String("policy", "", "sandbox policy, as JSON")
	agentType := flag.String("type", "pi", "agent type: the pod label that picks the SPIFFE ID")
	timeout := flag.Duration("timeout", 5*time.Minute, "how long to wait for Ready")
	var provs providers
	flag.Var(&provs, "provider", "provider to attach (repeatable)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: pi-box-create -image REF -policy FILE [-provider P]... NAME")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 || *image == "" || *policyFile == "" {
		flag.Usage()
		os.Exit(2)
	}
	name := flag.Arg(0)

	raw, err := os.ReadFile(*policyFile)
	if err != nil {
		return err
	}
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		return fmt.Errorf("policy %s: %w", *policyFile, err)
	}
	policy, err := gateway.Policy(spec)
	if err != nil {
		return err
	}

	cfg, err := sdkgateway.LoadConfig(*gw)
	if err != nil {
		return fmt.Errorf("gateway %s: %w (log in with `openshell gateway login %s`)", *gw, err, *gw)
	}
	mtls := filepath.Join(cfg.Dir, "mtls")
	client, err := sdkgateway.NewClient(*gw, sdkgateway.WithTLS(&openshell.TLSConfig{
		CertFile: filepath.Join(mtls, "tls.crt"),
		KeyFile:  filepath.Join(mtls, "tls.key"),
		CAFile:   filepath.Join(mtls, "ca.crt"),
	}))
	if err != nil {
		return fmt.Errorf("gateway %s: %w (log in with `openshell gateway login %s`)", *gw, err, *gw)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	_, err = client.Sandboxes().Create(ctx, *workspace, name, &openshell.SandboxSpec{
		Template: &openshell.SandboxTemplate{
			Image:  *image,
			Labels: map[string]string{session.TypePodLabel: *agentType},
		},
		Providers: provs,
		Policy:    policy,
	}, map[string]string{session.ManagedByLabel: ManagedBy})
	if openshell.IsAlreadyExists(err) {
		return fmt.Errorf("a sandbox named %s already exists", name)
	}
	if err != nil {
		return err
	}

	for {
		sb, err := client.Sandboxes().Get(ctx, *workspace, name)
		if err != nil {
			return err
		}
		switch phase := string(sb.Status.Phase); phase {
		case gateway.PhaseReady:
			return nil
		case gateway.PhaseError, gateway.PhaseDeleting:
			return fmt.Errorf("%s: phase %s", name, phase)
		}
		select {
		case <-ctx.Done():
			return errors.Join(fmt.Errorf("%s: waiting for Ready", name), ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

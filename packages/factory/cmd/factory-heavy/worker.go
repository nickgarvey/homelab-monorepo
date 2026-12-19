package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/spiffe/go-spiffe/v2/svid/jwtsvid"
	"github.com/spiffe/go-spiffe/v2/workloadapi"
	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"

	"homelab/factory/heavyrunner"
	"homelab/factory/keyproxy"
)

type workerConfig struct {
	spireSocket string

	temporalAddress, temporalNamespace, temporalServerName string

	agentTokenURL, agentTokenID, keyAudience string

	litellm, proxyListen, vmAddress string

	systemctl, unit, git, in, out, state string
	heartbeat                            time.Duration
}

func (w *workerConfig) flags(fs *flag.FlagSet) {
	fs.StringVar(&w.spireSocket, "spire-socket", "unix:///run/spire/agent/public/api.sock", "SPIRE Workload API")
	fs.StringVar(&w.temporalAddress, "temporal-address", "frontend.temporal.k8s.home.garvey.sh:7233", "Temporal frontend, host:port")
	fs.StringVar(&w.temporalNamespace, "temporal-namespace", "factory", "Temporal namespace")
	fs.StringVar(&w.temporalServerName, "temporal-server-name", "frontend.temporal.k8s.home.garvey.sh", "Name on the frontend's certificate")
	fs.StringVar(&w.agentTokenURL, "agent-token-url", "https://agent-token-lan.agents.k8s.home.garvey.sh/token", "agent-token's token endpoint")
	fs.StringVar(&w.agentTokenID, "agent-token-id", "spiffe://home.garvey.sh/ns/agents/sa/agent-token", "agent-token's SPIFFE ID, the JWT-SVID audience")
	fs.StringVar(&w.keyAudience, "key-audience", "litellm", "The grant's audience at agent-token")
	fs.StringVar(&w.litellm, "litellm", "http://[2001:470:482f:2::4000]:4000", "litellm's base URL")
	fs.StringVar(&w.proxyListen, "proxy-listen", "10.232.0.1:4000", "The key proxy's address, the host end of the VM's tap")
	fs.StringVar(&w.vmAddress, "vm-address", "10.232.0.2", "The VM's address, the only client the proxy serves")
	fs.StringVar(&w.systemctl, "systemctl", "systemctl", "systemctl")
	fs.StringVar(&w.unit, "unit", "factory-heavy-vm.service", "The unit that boots the VM once")
	fs.StringVar(&w.git, "git", "git", "git")
	fs.StringVar(&w.in, "in", "/var/lib/factory-heavy/vm/in", "The VM's job input")
	fs.StringVar(&w.out, "out", "/var/lib/factory-heavy/vm/out", "The VM's job output")
	fs.StringVar(&w.state, "state", "/var/lib/factory-heavy", "Sessions, results and the git cache")
	fs.DurationVar(&w.heartbeat, "heartbeat", 30*time.Second, "Heartbeat interval while a stage runs")
}

// workloadJWT fetches JWT-SVIDs from the SPIRE agent.
type workloadJWT struct{ c *workloadapi.Client }

func (j workloadJWT) FetchJWTSVID(ctx context.Context, audience string) (string, error) {
	s, err := j.c.FetchJWTSVID(ctx, jwtsvid.Params{Audience: audience})
	if err != nil {
		return "", err
	}
	return s.Marshal(), nil
}

func (w *workerConfig) run(ctx context.Context, log *slog.Logger) error {
	src, err := workloadapi.NewX509Source(ctx, workloadapi.WithClientOptions(workloadapi.WithAddr(w.spireSocket)))
	if err != nil {
		return fmt.Errorf("X.509 source: %w", err)
	}
	defer src.Close()
	jwtc, err := workloadapi.New(ctx, workloadapi.WithAddr(w.spireSocket))
	if err != nil {
		return fmt.Errorf("Workload API: %w", err)
	}
	defer jwtc.Close()
	roots, err := trustBundle(src)
	if err != nil {
		return err
	}

	// agent-token's certificate is from the cluster CA, under the root the
	// trust bundle holds.
	key := &keyproxy.AgentToken{
		URL: w.agentTokenURL, SVIDAudience: w.agentTokenID, Audience: w.keyAudience,
		SVIDs: workloadJWT{jwtc},
		HTTP: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		}},
	}
	upstream, err := url.Parse(w.litellm)
	if err != nil {
		return err
	}
	ln, err := keyproxy.Listen(ctx, w.proxyListen)
	if err != nil {
		return fmt.Errorf("key proxy: %w", err)
	}
	proxy := &http.Server{
		Handler:           keyproxy.New(upstream, key, net.ParseIP(w.vmAddress), log),
		ReadHeaderTimeout: 30 * time.Second,
	}
	proxyErr := make(chan error, 1)
	go func() { proxyErr <- proxy.Serve(ln) }()
	defer proxy.Close()

	c, err := client.Dial(client.Options{
		HostPort:  w.temporalAddress,
		Namespace: w.temporalNamespace,
		Logger:    tlog.NewStructuredLogger(log),
		ConnectionOptions: client.ConnectionOptions{TLS: &tls.Config{
			RootCAs:    roots,
			ServerName: w.temporalServerName,
			MinVersion: tls.VersionTLS12,
			GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
				s, err := src.GetX509SVID()
				if err != nil {
					return nil, fmt.Errorf("X.509-SVID: %w", err)
				}
				cert := &tls.Certificate{PrivateKey: s.PrivateKey, Leaf: s.Certificates[0]}
				for _, c := range s.Certificates {
					cert.Certificate = append(cert.Certificate, c.Raw)
				}
				return cert, nil
			},
		}},
	})
	if err != nil {
		return fmt.Errorf("temporal: %w", err)
	}
	defer c.Close()

	exec := heavyrunner.Exec{}
	runner := &heavyrunner.Runner{
		VM:     heavyrunner.SystemdVM{Run: exec, Systemctl: w.systemctl, Unit: w.unit},
		Source: heavyrunner.GitSource{Run: exec, Git: w.git, Cache: w.state + "/repo.git"},
		Key: func(ctx context.Context) error {
			_, err := key.Token(ctx)
			return err
		},
		In: w.in, Out: w.out, State: w.state,
		HeartbeatEvery: w.heartbeat,
	}
	wk := worker.New(c, heavyrunner.TaskQueue, worker.Options{
		// One VM per host.
		MaxConcurrentActivityExecutionSize: 1,
	})
	wk.RegisterActivity(&heavyrunner.Activities{Runner: runner})
	if err := wk.Start(); err != nil {
		return err
	}
	defer wk.Stop()
	log.Info("factory-heavy worker started", "queue", heavyrunner.TaskQueue, "proxy", w.proxyListen)
	select {
	case <-ctx.Done():
		return nil
	case err := <-proxyErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("key proxy: %w", err)
	}
}

// trustBundle is the trust domain's X.509 roots, which sign the Temporal
// frontend's and agent-token's certificates. Fixed at start; the root
// changes rarely, and a restart picks a new one up.
func trustBundle(src *workloadapi.X509Source) (*x509.CertPool, error) {
	svid, err := src.GetX509SVID()
	if err != nil {
		return nil, fmt.Errorf("X.509-SVID: %w", err)
	}
	bundle, err := src.GetX509BundleForTrustDomain(svid.ID.TrustDomain())
	if err != nil {
		return nil, fmt.Errorf("trust bundle: %w", err)
	}
	pool := x509.NewCertPool()
	for _, ca := range bundle.X509Authorities() {
		pool.AddCert(ca)
	}
	return pool, nil
}

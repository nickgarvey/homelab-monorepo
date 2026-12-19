// Package keyproxy is the heavy runner's way to litellm: an HTTP proxy on
// the host end of the MicroVM's tap that forwards the VM's model requests to
// litellm with the role's key added, so the VM never holds a key (initiative
// nix-eWI6l, decision D6). The key comes from agent-token, for the worker's
// host SVID (AgentToken).
package keyproxy

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"syscall"
)

// KeySource gives the current key. It is asked on every request, so it
// caches.
type KeySource interface {
	Token(ctx context.Context) (string, error)
}

// PathPrefix is the only part of litellm the VM may use: the OpenAI-style
// API (chat completions, responses, models). litellm's management API
// (/key/*, /user/*, ...) is not under it.
const PathPrefix = "/v1/"

// Headers a client could authenticate with; all are dropped from the VM's
// requests before the key is added.
var authHeaders = []string{"Authorization", "Proxy-Authorization", "X-Api-Key", "Api-Key", "X-Litellm-Api-Key"}

// Proxy forwards requests under PathPrefix to Upstream with
// `Authorization: Bearer <key>`.
type Proxy struct {
	Upstream *url.URL
	Key      KeySource
	// Client, if set, is the only remote address served (the VM's); others
	// get 403.
	Client net.IP
	Log    *slog.Logger

	rp *httputil.ReverseProxy
}

// New makes a Proxy to upstream (http://host:port).
func New(upstream *url.URL, key KeySource, client net.IP, log *slog.Logger) *Proxy {
	p := &Proxy{Upstream: upstream, Key: key, Client: client, Log: log}
	p.rp = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(upstream)
			r.Out.Host = upstream.Host
			// X-Forwarded-* say nothing litellm needs.
			r.Out.Header.Del("X-Forwarded-For")
		},
		// Streamed completions (SSE) go out as they arrive.
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Warn("litellm unreachable", "path", r.URL.Path, "error", err)
			http.Error(w, "keyproxy: litellm unreachable", http.StatusBadGateway)
		},
	}
	return p
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p.Client != nil {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.Equal(p.Client) {
			http.Error(w, "keyproxy: not the VM", http.StatusForbidden)
			return
		}
	}
	// Cleaned, so /v1/../key/generate cannot pass as /v1/.
	if r.URL.RawPath != "" || !strings.HasPrefix(cleanPath(r.URL.Path), PathPrefix) || cleanPath(r.URL.Path) != r.URL.Path {
		http.Error(w, "keyproxy: only "+PathPrefix+" is forwarded", http.StatusForbidden)
		return
	}
	key, err := p.Key.Token(r.Context())
	if err != nil {
		p.Log.Error("No litellm key", "error", err)
		http.Error(w, "keyproxy: no litellm key: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	for _, h := range authHeaders {
		r.Header.Del(h)
	}
	r.Header.Set("Authorization", "Bearer "+key)
	p.rp.ServeHTTP(w, r)
}

func cleanPath(p string) string {
	if p == "" {
		return "/"
	}
	// path.Clean drops a trailing slash; keep it for the prefix test.
	c := path.Clean(p)
	if strings.HasSuffix(p, "/") && c != "/" {
		c += "/"
	}
	return c
}

// Listen listens on addr even before the address exists: the tap's host
// address is configured only while the VM runs (IP_FREEBIND, as systemd's
// FreeBind=).
func Listen(ctx context.Context, addr string) (net.Listener, error) {
	lc := net.ListenConfig{Control: func(network, address string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			serr = syscall.SetsockoptInt(int(fd), syscall.SOL_IP, syscall.IP_FREEBIND, 1)
		})
		if err != nil {
			return err
		}
		return serr
	}}
	return lc.Listen(ctx, "tcp4", addr)
}

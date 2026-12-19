// Command jwt-svid-proxy forwards plain-HTTP requests from local clients to one
// HTTPS upstream, adding this workload's JWT-SVID as a bearer token.
//
// The token is fetched from the SPIRE agent's Workload API when a request needs
// it, and cached until half its lifetime has passed, so clients never hold a
// stale one. When no token can be had, the request gets 503 (a status clients
// retry) instead of going upstream without one; an upstream 401 drops the
// cached token so the next attempt fetches a new one.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"time"

	"github.com/spiffe/go-spiffe/v2/svid/jwtsvid"
	"github.com/spiffe/go-spiffe/v2/workloadapi"
)

// fetchFunc returns a JWT-SVID for the audience and its expiry.
type fetchFunc func(ctx context.Context, audience string) (string, time.Time, error)

type tokenCache struct {
	fetch    fetchFunc
	audience string
	now      func() time.Time

	mu      sync.Mutex
	token   string
	refresh time.Time // fetch a new token from this time on
}

func (c *tokenCache) get(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.token != "" && now.Before(c.refresh) {
		return c.token, nil
	}
	token, expiry, err := c.fetch(ctx, c.audience)
	if err != nil {
		return "", err
	}
	if !expiry.After(now) {
		return "", errors.New("the Workload API returned an expired JWT-SVID")
	}
	c.token = token
	c.refresh = now.Add(expiry.Sub(now) / 2)
	return c.token, nil
}

func (c *tokenCache) drop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = ""
}

func newHandler(upstream *url.URL, tokens *tokenCache) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(upstream)
			r.Out.Host = upstream.Host
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusUnauthorized {
				tokens.drop()
			}
			return nil
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		token, err := tokens.get(ctx)
		cancel()
		if err != nil {
			log.Printf("no JWT-SVID for %s: %v", tokens.audience, err)
			http.Error(w, "no JWT-SVID available", http.StatusServiceUnavailable)
			return
		}
		r.Header.Set("Authorization", "Bearer "+token)
		proxy.ServeHTTP(w, r)
	})
}

func main() {
	listen := flag.String("listen", "127.0.0.1:9431", "address to serve plain HTTP on")
	upstreamFlag := flag.String("upstream", "", "HTTPS base URL requests are forwarded to")
	audience := flag.String("audience", "", "audience of the JWT-SVID")
	socket := flag.String("socket", "unix:///run/spire/agent/public/api.sock", "SPIRE Workload API address")
	flag.Parse()

	upstream, err := url.Parse(*upstreamFlag)
	if err != nil || upstream.Scheme != "https" || upstream.Host == "" {
		log.Fatalf("-upstream must be an https:// URL, got %q", *upstreamFlag)
	}
	if *audience == "" {
		log.Fatal("-audience is required")
	}

	client, err := workloadapi.New(context.Background(), workloadapi.WithAddr(*socket))
	if err != nil {
		log.Fatalf("Workload API client: %v", err)
	}
	defer client.Close()

	fetch := func(ctx context.Context, audience string) (string, time.Time, error) {
		svid, err := client.FetchJWTSVID(ctx, jwtsvid.Params{Audience: audience})
		if err != nil {
			return "", time.Time{}, err
		}
		return svid.Marshal(), svid.Expiry, nil
	}
	tokens := &tokenCache{fetch: fetch, audience: *audience, now: time.Now}
	server := &http.Server{
		Addr:              *listen,
		Handler:           newHandler(upstream, tokens),
		ReadHeaderTimeout: 30 * time.Second,
	}
	log.Printf("forwarding %s to %s with JWT-SVIDs for %s", *listen, upstream, *audience)
	log.Fatal(server.ListenAndServe())
}

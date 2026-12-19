package keyproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// AssertionTypeSPIFFE is the client assertion type agent-token takes for a
// JWT-SVID (packages/agents/internal/token).
const AssertionTypeSPIFFE = "urn:ietf:params:oauth:client-assertion-type:jwt-spiffe"

// JWTSource fetches a JWT-SVID for an audience: the host's SPIRE agent,
// through the Workload API, in the worker.
type JWTSource interface {
	FetchJWTSVID(ctx context.Context, audience string) (string, error)
}

// AgentToken gets a credential from agent-token
// (k8s/manifests/agents/README.md, "The token service"): a
// client_credentials grant whose client assertion is the worker's JWT-SVID.
// The credential is reused until a minute before agent-token says it
// expires.
type AgentToken struct {
	// URL is agent-token's token endpoint.
	URL string
	// SVIDAudience is agent-token's own SPIFFE ID, the JWT-SVID's audience.
	SVIDAudience string
	// Audience is the grant's audience: litellm.
	Audience string
	SVIDs    JWTSource
	HTTP     *http.Client
	Now      func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

func (a *AgentToken) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// Token returns the cached credential or asks agent-token for a new one.
func (a *AgentToken) Token(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != "" && a.now().Before(a.expires.Add(-time.Minute)) {
		return a.token, nil
	}
	svid, err := a.SVIDs.FetchJWTSVID(ctx, a.SVIDAudience)
	if err != nil {
		return "", fmt.Errorf("JWT-SVID: %w", err)
	}
	form := url.Values{
		"grant_type":            {"client_credentials"},
		"client_assertion_type": {AssertionTypeSPIFFE},
		"client_assertion":      {svid},
		"audience":              {a.Audience},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.URL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hc := a.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("agent-token: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("agent-token: %w", err)
	}
	var r struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &r); err != nil || resp.StatusCode != http.StatusOK || r.AccessToken == "" {
		return "", fmt.Errorf("agent-token: HTTP %d: %s %s", resp.StatusCode, r.Error, r.Description)
	}
	if strings.ContainsAny(r.AccessToken, " \t\r\n") {
		return "", fmt.Errorf("agent-token: the credential is not a bearer token")
	}
	a.token = r.AccessToken
	a.expires = a.now().Add(time.Duration(r.ExpiresIn) * time.Second)
	return a.token, nil
}

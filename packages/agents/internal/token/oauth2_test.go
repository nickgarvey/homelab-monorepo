package token

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spiffe/go-spiffe/v2/bundle/jwtbundle"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const clientSecret = "s3cret/with+specials"

// authServer is a fake Authelia token endpoint that checks the request and
// answers with a numbered token, or with an error while fail is set.
type authServer struct {
	*httptest.Server
	calls     atomic.Int32
	fail      atomic.Bool
	expiresIn int64
}

func newAuthServer(t *testing.T) *authServer {
	t.Helper()
	a := &authServer{expiresIn: 600}
	a.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := a.calls.Add(1)
		assert.Equal(t, http.MethodPost, r.Method)
		user, pass, ok := r.BasicAuth()
		assert.True(t, ok)
		assert.Equal(t, "pi-box-browser", user)
		// Form-encoded before Basic (RFC 6749 section 2.3.1).
		assert.Equal(t, "s3cret%2Fwith%2Bspecials", pass)
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "client_credentials", r.PostForm.Get("grant_type"))
		assert.Equal(t, "https://mcp.example/browser/mcp", r.PostForm.Get("audience"))
		w.Header().Set("Content-Type", "application/json")
		if a.fail.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(ErrorResponse{"invalid_client", "bad secret"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "eyJ.upstream." + string(rune('a'+n-1)),
			"token_type":   "bearer",
			"expires_in":   a.expiresIn,
		})
	}))
	t.Cleanup(a.Close)
	old := upstreamClient
	upstreamClient = a.Client()
	t.Cleanup(func() { upstreamClient = old })
	return a
}

// oauth2Fixture is a server whose one grant gets its tokens from a.
func oauth2Fixture(t *testing.T, a *authServer) *fixture {
	t.Helper()
	secret := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(secret, []byte(clientSecret+"\n"), 0o600))
	cfg, err := Parse([]byte(`
trustDomain: home.garvey.sh
audience: ` + testAudience + `
grants:
  - name: pi-browser-mcp
    path: /agent/pi/
    audience: browser-mcp
    oauth2:
      tokenURL: ` + a.URL + `/api/oidc/token
      clientID: pi-box-browser
      secretFile: ` + secret + `
      audience: https://mcp.example/browser/mcp
`))
	require.NoError(t, err)
	key := newKey(t)
	bundle := jwtbundle.New(home)
	require.NoError(t, bundle.AddJWTAuthority(keyID, key.Public()))
	f := &fixture{key: key, now: time.Now().Truncate(time.Second)}
	f.srv = &Server{Config: cfg, Bundles: bundle, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return f.now }}
	return f
}

const piSandbox = "spiffe://home.garvey.sh/agent/pi/8921aab8"

func TestOAuth2GrantCaches(t *testing.T) {
	a := newAuthServer(t)
	f := oauth2Fixture(t, a)

	resp := success(t, f.post(t, form(f.valid(t, piSandbox), "browser-mcp")))
	assert.Equal(t, "eyJ.upstream.a", resp.AccessToken)
	assert.Equal(t, int64(540), resp.ExpiresIn, "the upstream lifetime less the refresh margin")

	// Reused while more than the margin is left, with the remaining time.
	f.now = f.now.Add(5 * time.Minute)
	resp = success(t, f.post(t, form(f.valid(t, piSandbox), "browser-mcp")))
	assert.Equal(t, "eyJ.upstream.a", resp.AccessToken)
	assert.Equal(t, int64(240), resp.ExpiresIn)
	assert.Equal(t, int32(1), a.calls.Load())

	// Replaced within the margin.
	f.now = f.now.Add(4*time.Minute + 30*time.Second)
	resp = success(t, f.post(t, form(f.valid(t, piSandbox), "browser-mcp")))
	assert.Equal(t, "eyJ.upstream.b", resp.AccessToken)
	assert.Equal(t, int32(2), a.calls.Load())
}

func TestOAuth2GrantRoundsShortRemainingLifetimeUp(t *testing.T) {
	a := newAuthServer(t)
	a.expiresIn = 599 // Authelia's client-credentials response for a 600s JWT.
	f := oauth2Fixture(t, a)

	resp := success(t, f.post(t, form(f.valid(t, piSandbox), "browser-mcp")))
	assert.Equal(t, int64(539), resp.ExpiresIn)

	// Half a second before the refresh margin, truncation used to return 0.
	// OpenShell treats zero as an unknown lifetime and caches for five minutes.
	f.now = f.now.Add(538500 * time.Millisecond)
	resp = success(t, f.post(t, form(f.valid(t, piSandbox), "browser-mcp")))
	assert.Equal(t, int64(1), resp.ExpiresIn, "never round a positive lifetime down to zero")

	// Once inside the margin, a fresh upstream token is used.
	f.now = f.now.Add(time.Second)
	resp = success(t, f.post(t, form(f.valid(t, piSandbox), "browser-mcp")))
	assert.Equal(t, "eyJ.upstream.b", resp.AccessToken)
	assert.Equal(t, int64(539), resp.ExpiresIn)
}

func TestOAuth2GrantErrorsNotCached(t *testing.T) {
	a := newAuthServer(t)
	f := oauth2Fixture(t, a)

	a.fail.Store(true)
	w := f.post(t, form(f.valid(t, piSandbox), "browser-mcp"))
	failure(t, w, http.StatusInternalServerError, "server_error", "could not be issued")

	a.fail.Store(false)
	resp := success(t, f.post(t, form(f.valid(t, piSandbox), "browser-mcp")))
	assert.Equal(t, "eyJ.upstream.b", resp.AccessToken)
	assert.Equal(t, int32(2), a.calls.Load())
}

func TestOAuth2GrantShortLifetime(t *testing.T) {
	a := newAuthServer(t)
	a.expiresIn = 60
	f := oauth2Fixture(t, a)
	w := f.post(t, form(f.valid(t, piSandbox), "browser-mcp"))
	failure(t, w, http.StatusInternalServerError, "server_error", "could not be issued")
}

func TestOAuth2GrantOtherTypes(t *testing.T) {
	a := newAuthServer(t)
	f := oauth2Fixture(t, a)
	w := f.post(t, form(f.valid(t, "spiffe://home.garvey.sh/agent/habit-helper/1"), "browser-mcp"))
	failure(t, w, http.StatusBadRequest, "invalid_target", "no credential")
	assert.Equal(t, int32(0), a.calls.Load())
}

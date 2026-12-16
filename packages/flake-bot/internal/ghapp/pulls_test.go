package ghapp

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPulls(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keyFile := filepath.Join(t.TempDir(), "key.pem")
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{
		Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600))

	var created map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/app/installations/42/access_tokens":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"token":"tok","expires_at":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/pulls":
			require.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
			require.Equal(t, "o:flake-bot/update", r.URL.Query().Get("head"))
			require.Equal(t, "all", r.URL.Query().Get("state"))
			fmt.Fprint(w, `[{"number":5,"html_url":"https://github.com/o/r/pull/5","state":"closed","created_at":"2026-11-27T10:30:00Z","merged_at":"2026-11-28T00:00:00Z","head":{"sha":"abc"}}]`)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/o/r/pulls":
			require.NoError(t, json.NewDecoder(r.Body).Decode(&created))
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"number":6,"html_url":"https://github.com/o/r/pull/6","state":"open","merged_at":null,"head":{"sha":"def"}}`)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.String(), http.StatusTeapot)
		}
	}))
	defer srv.Close()

	p := &Pulls{App: &App{AppID: 7, InstallationID: 42, KeyFile: keyFile, BaseURL: srv.URL, Client: srv.Client()}, Owner: "o", Repo: "r"}
	ctx := context.Background()
	pr, err := p.Newest(ctx, "flake-bot/update")
	require.NoError(t, err)
	require.Equal(t, PR{Number: 5, URL: "https://github.com/o/r/pull/5", State: "closed", Merged: true, HeadSHA: "abc",
		CreatedAt: time.Date(2026, 11, 27, 10, 30, 0, 0, time.UTC)}, *pr)

	got, err := p.Create(ctx, "flake-bot/update", "dev", "T", "B")
	require.NoError(t, err)
	require.Equal(t, 6, got.Number)
	require.False(t, got.Merged)
	require.Equal(t, "dev", created["base"])
	require.Equal(t, "flake-bot/update", created["head"])
}

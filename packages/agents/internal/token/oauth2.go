package token

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// refreshMargin is how long before its expiry a cached upstream token is
// replaced. The expires_in handed on is shortened by the same margin, so the
// supervisor asks again before the token can lapse in flight.
const refreshMargin = time.Minute

// upstreamClient makes the requests to other authorization servers. Tests
// replace it.
var upstreamClient = &http.Client{Timeout: 15 * time.Second}

// tokenCache holds one grant's current upstream token.
type tokenCache struct {
	mu      sync.Mutex
	token   string
	expires time.Time
}

// issue returns a cached upstream token while it has more than refreshMargin
// left, and otherwise asks for a new one. Failures are not cached.
func (o *OAuth2) issue(ctx context.Context, now time.Time) (string, time.Duration, error) {
	o.cache.mu.Lock()
	defer o.cache.mu.Unlock()
	if o.cache.token != "" && now.Add(refreshMargin).Before(o.cache.expires) {
		return o.cache.token, o.cache.expires.Sub(now) - refreshMargin, nil
	}
	token, lifetime, err := o.fetch(ctx)
	if err != nil {
		return "", 0, err
	}
	if lifetime <= refreshMargin {
		return "", 0, fmt.Errorf("%s: token lifetime %s is not longer than %s", o.TokenURL, lifetime, refreshMargin)
	}
	o.cache.token, o.cache.expires = token, now.Add(lifetime)
	return token, lifetime - refreshMargin, nil
}

// fetch makes one client_credentials request (RFC 6749 section 4.4) with
// client_secret_basic authentication.
func (o *OAuth2) fetch(ctx context.Context) (string, time.Duration, error) {
	secret, err := readSecret(o.SecretFile)
	if err != nil {
		return "", 0, err
	}
	form := url.Values{"grant_type": {"client_credentials"}, "audience": {o.Audience}}
	if o.Scope != "" {
		form.Set("scope", o.Scope)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	// RFC 6749 section 2.3.1: both parts form-encoded before Basic.
	req.SetBasicAuth(url.QueryEscape(o.ClientID), url.QueryEscape(secret))
	resp, err := upstreamClient.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxForm))
	if err != nil {
		return "", 0, err
	}
	if resp.StatusCode != http.StatusOK {
		var e ErrorResponse
		_ = json.Unmarshal(body, &e)
		return "", 0, fmt.Errorf("%s: %s: %s %s", o.TokenURL, resp.Status, e.Error, e.Description)
	}
	var r struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", 0, fmt.Errorf("%s: %w", o.TokenURL, err)
	}
	if !strings.EqualFold(r.TokenType, "bearer") {
		return "", 0, fmt.Errorf("%s: token_type %q is not bearer", o.TokenURL, r.TokenType)
	}
	if !isToken68(r.AccessToken) {
		return "", 0, fmt.Errorf("%s: access_token is not a token68 string", o.TokenURL)
	}
	if r.ExpiresIn <= 0 {
		return "", 0, fmt.Errorf("%s: no expires_in", o.TokenURL)
	}
	return r.AccessToken, time.Duration(r.ExpiresIn) * time.Second, nil
}

// readSecret reads a client secret: the file's contents without surrounding
// whitespace, which must not be empty.
func readSecret(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := string(bytes.TrimSpace(b))
	if s == "" {
		return "", errors.New(path + ": empty")
	}
	return s, nil
}

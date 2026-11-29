package main

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// bao is a minimal OpenBao API client.
type bao struct {
	addr  string
	token string
	http  *http.Client
}

func newBao() *bao {
	return &bao{addr: strings.TrimRight(env("BAO_ADDR", "https://openbao.home.garvey.sh:8200"), "/"),
		http: &http.Client{Timeout: 30 * time.Second}}
}

// do calls method on /v1/path. A 404 is (nil, nil). Error bodies are not
// included in errors: they could echo a value.
func (b *bao) do(method, path string, body any) (map[string]any, error) {
	var rd io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, b.addr+"/v1/"+path, rd)
	if err != nil {
		return nil, err
	}
	if b.token != "" {
		req.Header.Set("X-Vault-Token", b.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	return out, nil
}

// ensureToken uses BAO_TOKEN or VAULT_TOKEN, else logs in with the default key.
func (b *bao) ensureToken() error {
	if b.token != "" {
		return nil
	}
	if t := env("BAO_TOKEN", os.Getenv("VAULT_TOKEN")); t != "" {
		b.token = t
		return nil
	}
	key, err := readKey(defaultKeyPath(), nil)
	if err != nil {
		return err
	}
	t, err := b.login(key, time.Now())
	if err != nil {
		return err
	}
	b.token = t
	return nil
}

func defaultKeyPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".ssh", "id_rsa")
}

// readKey reads an RSA private key in PEM (PKCS#1 or PKCS#8) from path, or
// from stdin when path is "-".
func readKey(path string, stdin io.Reader) (*rsa.PrivateKey, error) {
	var raw []byte
	var err error
	if path == "-" {
		raw, err = io.ReadAll(stdin)
	} else {
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, fmt.Errorf("key: %w", err)
	}
	blk, _ := pem.Decode(raw)
	if blk == nil {
		return nil, errors.New("key: no PEM block (an OpenSSH-format key needs ssh-keygen -p -m PEM)")
	}
	if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("key: not a PKCS#1 or PKCS#8 private key: %w", err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("key: not an RSA key")
	}
	return rk, nil
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// loginJWT is a one-minute RS256 token for OpenBao's jwt auth role admin
// (pki/openbao/main.tf pins the public key): long enough to log in, useless
// later.
func loginJWT(key *rsa.PrivateKey, now time.Time) (string, error) {
	header := b64url([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{"sub": "ngarvey", "aud": "openbao",
		"iat": now.Unix(), "nbf": now.Unix() - 30, "exp": now.Unix() + 60})
	signing := header + "." + b64url(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + b64url(sig), nil
}

func (b *bao) login(key *rsa.PrivateKey, now time.Time) (string, error) {
	jwt, err := loginJWT(key, now)
	if err != nil {
		return "", err
	}
	out, err := b.do(http.MethodPost, "auth/jwt/login", map[string]string{"role": "admin", "jwt": jwt})
	if err != nil {
		return "", fmt.Errorf("login: %w", err)
	}
	auth, _ := out["auth"].(map[string]any)
	tok, _ := auth["client_token"].(string)
	if tok == "" {
		return "", errors.New("login: no client_token in the response")
	}
	return tok, nil
}

func cmdLogin(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	keyPath := fs.String("key", defaultKeyPath(), "RSA private key (PEM), or - for stdin")
	if err := fs.Parse(args); err != nil {
		return err
	}
	key, err := readKey(*keyPath, stdin)
	if err != nil {
		return err
	}
	tok, err := newBao().login(key, time.Now())
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, tok)
	return nil
}

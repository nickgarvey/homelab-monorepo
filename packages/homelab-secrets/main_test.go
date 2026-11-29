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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const secretValue = "s3cret-value-never-printed"

// fakeTools puts fake sops, kubectl and tofu first on PATH. sops prints the
// file named by the last argument from a "<file>.plain" twin (or the
// passphrase for --extract); kubectl and tofu record their arguments and
// environment in log files.
func fakeTools(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	scripts := map[string]string{
		"sops": `#!/bin/sh
for a; do last=$a; done
case "$*" in *--extract*) echo "pass-phrase"; exit 0;; esac
cat "$last.plain"`,
		"kubectl": `#!/bin/sh
echo "$*" >> "$FAKE_LOG/kubectl.log"
cat > "$FAKE_LOG/kubectl-stdin"
case "$1" in diff) exit "${FAKE_DIFF_EXIT:-0}";; esac
echo "secret/demo serverside-applied"`,
		"tofu": `#!/bin/sh
echo "$* | dir=$(basename "$PWD") | token=$VAULT_TOKEN" >> "$FAKE_LOG/tofu.log"
printf '%s' "$TF_ENCRYPTION" > "$FAKE_LOG/tf_encryption"
case "$1" in init) mkdir -p .terraform;; esac
exit "${FAKE_TOFU_EXIT:-0}"`,
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_LOG", dir)
	return dir
}

// fakeBao is an OpenBao KV v2 under kv/, plus the jwt login.
type fakeBao struct {
	mu     sync.Mutex
	kv     map[string]map[string]string // "k8s/ns/sa/name" -> data
	writes []string
	logins []string // JWTs received
}

func (f *fakeBao) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := strings.TrimPrefix(r.URL.Path, "/v1/")
	if p == "auth/jwt/login" {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["role"] != "admin" {
			w.WriteHeader(400)
			return
		}
		f.logins = append(f.logins, body["jwt"])
		_, _ = w.Write([]byte(`{"auth":{"client_token":"tok-123"}}`))
		return
	}
	if r.Header.Get("X-Vault-Token") != "tok-123" {
		w.WriteHeader(403)
		return
	}
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(p, "kv/data/"):
		d, ok := f.kv[strings.TrimPrefix(p, "kv/data/")]
		if !ok {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"data": d}})
	case r.Method == http.MethodPost && strings.HasPrefix(p, "kv/data/"):
		var body struct {
			Data map[string]string `json:"data"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.kv[strings.TrimPrefix(p, "kv/data/")] = body.Data
		f.writes = append(f.writes, p)
		_, _ = w.Write([]byte(`{}`))
	case r.Method == "LIST" && strings.HasPrefix(p, "kv/metadata/"):
		prefix := strings.TrimPrefix(p, "kv/metadata/")
		var keys []string
		for k := range f.kv {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, strings.TrimPrefix(k, prefix))
			}
		}
		if len(keys) == 0 {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"keys": keys}})
	default:
		w.WriteHeader(405)
	}
}

func newFakeBao(t *testing.T) *fakeBao {
	f := &fakeBao{kv: map[string]map[string]string{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("BAO_ADDR", srv.URL)
	return f
}

// repo makes a minimal repo tree in a temp dir and chdirs into its k8s/.
func repo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "flake.nix"), []byte("{}"), 0o644)
	for _, d := range []string{"k8s/secrets/openbao/demo", "k8s/secrets/k8s/demo", "pki/openbao", "secrets"} {
		_ = os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	_ = os.WriteFile(filepath.Join(root, "secrets/openbao-admin.yaml"), []byte("enc"), 0o644)
	t.Chdir(filepath.Join(root, "k8s"))
	return root
}

func writeSecret(t *testing.T, path, plain string) {
	t.Helper()
	_ = os.WriteFile(path, []byte("encrypted"), 0o644)
	_ = os.WriteFile(path+".plain", []byte(plain), 0o644)
}

func runCmd(t *testing.T, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	code = run(args, strings.NewReader(""), &o, &e)
	return code, o.String(), e.String()
}

func TestPushOpenBao(t *testing.T) {
	fakeTools(t)
	f := newFakeBao(t)
	repo(t)
	t.Setenv("BAO_TOKEN", "tok-123")
	writeSecret(t, "secrets/openbao/demo/app.yaml", `{"namespace":"demo","serviceAccount":"app",
		"secrets":{"db":{"password":"`+secretValue+`","port":5432},"api":{"key":"`+secretValue+`"}}}`)
	f.kv["k8s/demo/app/api"] = map[string]string{"key": secretValue} // unchanged
	f.kv["k8s/demo/app/old"] = map[string]string{"x": "y"}           // stale

	code, out, errOut := runCmd(t, "push", "--dry-run", "secrets/openbao/demo/app.yaml")
	if code != 0 || len(f.writes) != 0 {
		t.Fatalf("dry run: code %d, writes %v, %s %s", code, f.writes, out, errOut)
	}
	for _, want := range []string{"unchanged  kv/data/k8s/demo/app/api", "would push kv/data/k8s/demo/app/db",
		"not in secrets/openbao/demo/app.yaml: kv/data/k8s/demo/app/old (left in place)"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run missing %q:\n%s", want, out)
		}
	}

	code, out, errOut = runCmd(t, "push", "secrets/openbao/demo/app.yaml")
	if code != 0 || strings.Join(f.writes, ",") != "kv/data/k8s/demo/app/db" {
		t.Fatalf("push: code %d, writes %v, %s", code, f.writes, errOut)
	}
	// Non-string values are stored as strings, as the script did.
	if f.kv["k8s/demo/app/db"]["port"] != "5432" {
		t.Errorf("port stored as %q", f.kv["k8s/demo/app/db"]["port"])
	}
	if _, ok := f.kv["k8s/demo/app/old"]; !ok {
		t.Error("stale entry deleted")
	}
	if strings.Contains(out+errOut, secretValue) {
		t.Error("a value was printed")
	}
	// A second push changes nothing.
	f.writes = nil
	_, out, _ = runCmd(t, "push", "secrets/openbao/demo/app.yaml")
	if len(f.writes) != 0 || strings.Count(out, "unchanged") != 2 {
		t.Errorf("second push: writes %v\n%s", f.writes, out)
	}
}

func TestPushK8s(t *testing.T) {
	dir := fakeTools(t)
	newFakeBao(t)
	repo(t)
	secret := "apiVersion: v1\nkind: Secret\nstringData:\n  pw: " + secretValue + "\n"
	writeSecret(t, "secrets/k8s/demo/users.yaml", secret)

	t.Setenv("FAKE_DIFF_EXIT", "1")
	code, out, _ := runCmd(t, "push", "--dry-run", "secrets/k8s/demo/users.yaml")
	if code != 0 || !strings.Contains(out, "would apply secrets/k8s/demo/users.yaml") {
		t.Fatalf("dry run: %d %s", code, out)
	}
	code, out, errOut := runCmd(t, "push", "secrets/k8s/demo/users.yaml")
	log, _ := os.ReadFile(filepath.Join(dir, "kubectl.log"))
	stdin, _ := os.ReadFile(filepath.Join(dir, "kubectl-stdin"))
	if code != 0 || !strings.Contains(string(log), "apply --server-side --field-manager=push-secrets -f -") ||
		string(stdin) != secret || !strings.Contains(out, "applied    secret/demo serverside-applied") {
		t.Fatalf("apply: %d\nlog %s\nout %s %s", code, log, out, errOut)
	}
	if strings.Contains(out+errOut, secretValue) {
		t.Error("a value was printed")
	}
}

func TestPushSkipsOtherFilesAndFindsAll(t *testing.T) {
	fakeTools(t)
	f := newFakeBao(t)
	root := repo(t)
	t.Setenv("BAO_TOKEN", "tok-123")
	writeSecret(t, filepath.Join(root, "k8s/secrets/openbao/demo/app.yaml"),
		`{"namespace":"demo","serviceAccount":"app","secrets":{"a":{"k":"v"}}}`)
	_, _, errOut := runCmd(t, "push", "--dry-run", "manifests/thing.yaml")
	if !strings.Contains(errOut, "skipped    manifests/thing.yaml") {
		t.Errorf("not skipped: %s", errOut)
	}
	// No files: every file under both directories, from anywhere in the repo.
	t.Chdir(filepath.Join(root, "pki"))
	code, out, errOut := runCmd(t, "push", "--dry-run")
	if code != 0 || !strings.Contains(out, "would push kv/data/k8s/demo/app/a") || len(f.writes) != 0 {
		t.Fatalf("all files: %d %s %s", code, out, errOut)
	}
}

func rsaKeyPEM(t *testing.T, pkcs8 bool) (*rsa.PrivateKey, string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var blk *pem.Block
	if pkcs8 {
		der, _ := x509.MarshalPKCS8PrivateKey(k)
		blk = &pem.Block{Type: "PRIVATE KEY", Bytes: der}
	} else {
		blk = &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}
	}
	p := filepath.Join(t.TempDir(), "key.pem")
	_ = os.WriteFile(p, pem.EncodeToMemory(blk), 0o600)
	return k, p
}

func TestLoginJWT(t *testing.T) {
	for _, pkcs8 := range []bool{false, true} {
		f := newFakeBao(t)
		k, path := rsaKeyPEM(t, pkcs8)
		code, out, errOut := runCmd(t, "login", "--key", path)
		if code != 0 || strings.TrimSpace(out) != "tok-123" || len(f.logins) != 1 {
			t.Fatalf("pkcs8=%v: %d %q %s", pkcs8, code, out, errOut)
		}
		parts := strings.Split(f.logins[0], ".")
		if len(parts) != 3 {
			t.Fatalf("jwt %q", f.logins[0])
		}
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if err := rsa.VerifyPKCS1v15(&k.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
			t.Fatalf("signature: %v", err)
		}
		hdr, _ := base64.RawURLEncoding.DecodeString(parts[0])
		cl, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var claims map[string]any
		_ = json.Unmarshal(cl, &claims)
		now := float64(time.Now().Unix())
		if string(hdr) != `{"alg":"RS256","typ":"JWT"}` || claims["sub"] != "ngarvey" || claims["aud"] != "openbao" ||
			claims["exp"].(float64)-claims["iat"].(float64) != 60 || claims["iat"].(float64)-claims["nbf"].(float64) != 30 ||
			claims["iat"].(float64) > now+1 {
			t.Errorf("header %s claims %v", hdr, claims)
		}
	}
}

func TestLoginKeyFromStdin(t *testing.T) {
	newFakeBao(t)
	_, path := rsaKeyPEM(t, false)
	pemBytes, _ := os.ReadFile(path)
	var o, e bytes.Buffer
	if code := run([]string{"login", "--key", "-"}, bytes.NewReader(pemBytes), &o, &e); code != 0 ||
		strings.TrimSpace(o.String()) != "tok-123" {
		t.Fatalf("%d %q %s", code, o.String(), e.String())
	}
}

func TestTofu(t *testing.T) {
	dir := fakeTools(t)
	repo(t)
	t.Setenv("VAULT_TOKEN", "tok-xyz")

	// First run: no .terraform/, so init first.
	code, _, errOut := runCmd(t, "tofu", "plan")
	log, _ := os.ReadFile(filepath.Join(dir, "tofu.log"))
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	if code != 0 || len(lines) != 2 || !strings.HasPrefix(lines[0], "init -input=false | dir=openbao | token=tok-xyz") ||
		!strings.HasPrefix(lines[1], "plan | dir=openbao | token=tok-xyz") || !strings.Contains(errOut, "running tofu init first") {
		t.Fatalf("first run: %d\n%s\n%s", code, log, errOut)
	}
	enc, _ := os.ReadFile(filepath.Join(dir, "tf_encryption"))
	if !strings.Contains(string(enc), `passphrase = "pass-phrase"`) || !strings.Contains(string(enc), "enforced = true") {
		t.Errorf("TF_ENCRYPTION %s", enc)
	}

	// Second run: initialised, no init; tofu's exit code comes back.
	_ = os.Remove(filepath.Join(dir, "tofu.log"))
	t.Setenv("FAKE_TOFU_EXIT", "3")
	code, _, _ = runCmd(t, "tofu", "apply")
	log, _ = os.ReadFile(filepath.Join(dir, "tofu.log"))
	if code != 3 || strings.Contains(string(log), "init") || !strings.HasPrefix(string(log), "apply") {
		t.Fatalf("second run: code %d\n%s", code, log)
	}
}

func TestUsage(t *testing.T) {
	code, out, _ := runCmd(t, "--help")
	if code != 0 || !strings.Contains(out, "homelab-secrets push") {
		t.Errorf("%d %s", code, out)
	}
	if code, _, _ := runCmd(t, "nope"); code != 2 {
		t.Errorf("unknown command: %d", code)
	}
}

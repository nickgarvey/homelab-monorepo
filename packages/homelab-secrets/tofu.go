package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The state of pki/openbao is committed, encrypted with this block; its
// passphrase is tofu_state_passphrase in secrets/openbao-admin.yaml.
const encryptionTemplate = `key_provider "pbkdf2" "state" {
  passphrase = "%s"
}
method "aes_gcm" "state" {
  keys = key_provider.pbkdf2.state
}
state {
  method   = method.aes_gcm.state
  enforced = true
}
plan {
  method   = method.aes_gcm.state
  enforced = true
}
`

// cmdTofu runs OpenTofu in pki/openbao with the state key and an OpenBao
// token (VAULT_TOKEN as given, else a fresh login), initialising the working
// directory first if it never was. It returns tofu's exit code.
func cmdTofu(args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	if len(args) == 0 {
		return 2, errors.New("give tofu's arguments, e.g. homelab-secrets tofu plan")
	}
	root, err := repoRoot()
	if err != nil {
		return 1, err
	}
	dir := filepath.Join(root, "pki", "openbao")
	pass, err := sopsDecrypt(filepath.Join(root, "secrets", "openbao-admin.yaml"),
		"--extract", `["tofu_state_passphrase"]`)
	if err != nil {
		return 1, err
	}
	token := os.Getenv("VAULT_TOKEN")
	if token == "" {
		b := newBao()
		if err := b.ensureToken(); err != nil {
			return 1, err
		}
		token = b.token
	}
	environ := append(os.Environ(),
		"TF_ENCRYPTION="+fmt.Sprintf(encryptionTemplate, strings.TrimSpace(string(pass))),
		"VAULT_TOKEN="+token)

	runTofu := func(a ...string) (int, error) {
		cmd := exec.Command("tofu", a...)
		cmd.Dir, cmd.Env = dir, environ
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
		err := cmd.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), nil
		}
		if err != nil {
			return 1, err
		}
		return 0, nil
	}
	if _, err := os.Stat(filepath.Join(dir, ".terraform")); errors.Is(err, os.ErrNotExist) && args[0] != "init" {
		fmt.Fprintln(stderr, "homelab-secrets: pki/openbao has no .terraform/ yet; running tofu init first")
		if code, err := runTofu("init", "-input=false"); err != nil || code != 0 {
			return max(code, 1), err
		}
	}
	return runTofu(args...)
}

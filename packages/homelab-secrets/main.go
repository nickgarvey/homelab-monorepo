// homelab-secrets is the workstation tool for the homelab's secrets and
// OpenBao (docs/openbao.md):
//
//	homelab-secrets login [--key PATH|-]          print an OpenBao admin token
//	homelab-secrets push [--dry-run] [FILE...]    sops files -> OpenBao KV and k8s Secrets
//	homelab-secrets tofu ARGS...                  OpenTofu on pki/openbao with its state key
//
// It runs from anywhere in the repo. sops decrypts with the user's age key;
// kubectl and tofu are run for the parts they own. The Nix package puts all
// three on PATH.
//
// Environment: BAO_ADDR (default https://openbao.home.garvey.sh:8200);
// BAO_TOKEN or VAULT_TOKEN, if set, is used instead of logging in.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const usage = `usage:
  homelab-secrets login [--key PATH|-]         print an OpenBao admin token (key default ~/.ssh/id_rsa)
  homelab-secrets push [--dry-run] [FILE...]   push sops secrets (default: every file under
                                               k8s/secrets/openbao and k8s/secrets/k8s)
  homelab-secrets tofu ARGS...                 run OpenTofu on pki/openbao (e.g. plan, apply)
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, usage)
		return 0
	}
	var err error
	code := 0
	switch args[0] {
	case "login":
		err = cmdLogin(args[1:], stdin, stdout)
	case "push":
		err = cmdPush(args[1:], stdout, stderr)
	case "tofu":
		code, err = cmdTofu(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "homelab-secrets: unknown command %q\n%s", args[0], usage)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "homelab-secrets %s: %v\n", args[0], err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

// repoRoot walks up from the working directory to the directory holding
// flake.nix.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "flake.nix")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("not inside the homelab repo (no flake.nix above the working directory)")
		}
		dir = parent
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

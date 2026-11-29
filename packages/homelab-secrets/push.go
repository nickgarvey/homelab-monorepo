package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// push sends decrypted sops secrets to where the cluster reads them
// (docs/openbao.md, "Pod secrets"):
//
//	k8s/secrets/openbao/<namespace>/<serviceAccount>.yaml -> OpenBao kv/k8s/<ns>/<sa>/<name>,
//	    written only when a value differs, so KV versions record real changes
//	k8s/secrets/k8s/<namespace>/<name>.yaml -> kubectl apply --server-side (Secrets
//	    that controllers read)
//
// It prints paths and actions, never values, and reports KV entries under a
// file's namespace/serviceAccount that the file no longer names (left in
// place).
func cmdPush(args []string, stdout, stderr io.Writer) error {
	fset := flag.NewFlagSet("push", flag.ContinueOnError)
	dry := fset.Bool("dry-run", false, "report what would change, change nothing")
	if err := fset.Parse(args); err != nil {
		return err
	}
	files := fset.Args()
	if len(files) == 0 {
		root, err := repoRoot()
		if err != nil {
			return err
		}
		for _, d := range []string{"k8s/secrets/openbao", "k8s/secrets/k8s"} {
			err := filepath.WalkDir(filepath.Join(root, d), func(p string, e fs.DirEntry, err error) error {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				if err == nil && !e.IsDir() && strings.HasSuffix(p, ".yaml") {
					files = append(files, p)
				}
				return err
			})
			if err != nil {
				return err
			}
		}
		sort.Strings(files)
	}
	p := &pusher{bao: newBao(), dry: *dry, out: stdout, errOut: stderr}
	failed := 0
	for _, f := range files {
		var err error
		switch kindOf(f) {
		case "openbao":
			err = p.pushOpenBao(f)
		case "k8s":
			err = p.pushK8s(f)
		default:
			fmt.Fprintf(stderr, "skipped    %s: not under secrets/openbao/ or secrets/k8s/\n", f)
			continue
		}
		if err != nil {
			fmt.Fprintf(stderr, "failed     %s: %v\n", f, err)
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d files failed", failed, len(files))
	}
	return nil
}

// kindOf classifies a file by the last secrets/<kind>/<a>/<b>.yaml in its path.
func kindOf(path string) string {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(path)), "/")
	n := len(parts)
	if n < 4 || parts[n-4] != "secrets" || !strings.HasSuffix(parts[n-1], ".yaml") {
		return ""
	}
	switch parts[n-3] {
	case "openbao":
		return "openbao"
	case "k8s":
		return "k8s"
	}
	return ""
}

type pusher struct {
	bao    *bao
	dry    bool
	out    io.Writer
	errOut io.Writer
}

func sopsDecrypt(file string, extra ...string) ([]byte, error) {
	args := append([]string{"decrypt"}, extra...)
	args = append(args, file)
	cmd := exec.Command("sops", args...)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("sops decrypt: %v: %s", err, strings.TrimSpace(errb.String()))
	}
	return out, nil
}

// stringMap turns a secret's values into strings, as OpenBao stores them (and
// as the script compared them: jq tostring).
func stringMap(v any) (map[string]string, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("not a mapping of keys to values")
	}
	out := make(map[string]string, len(m))
	for k, x := range m {
		switch s := x.(type) {
		case string:
			out[k] = s
		default:
			b, err := json.Marshal(s)
			if err != nil {
				return nil, err
			}
			out[k] = string(b)
		}
	}
	return out, nil
}

func (p *pusher) pushOpenBao(file string) error {
	raw, err := sopsDecrypt(file, "--output-type", "json")
	if err != nil {
		return err
	}
	var doc struct {
		Namespace      string         `json:"namespace"`
		ServiceAccount string         `json:"serviceAccount"`
		Secrets        map[string]any `json:"secrets"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("decrypted file: %w", err)
	}
	if doc.Namespace == "" || doc.ServiceAccount == "" {
		return errors.New("namespace and serviceAccount are required")
	}
	if err := p.bao.ensureToken(); err != nil {
		return err
	}
	base := "k8s/" + doc.Namespace + "/" + doc.ServiceAccount
	for _, name := range slices.Sorted(maps.Keys(doc.Secrets)) {
		want, err := stringMap(doc.Secrets[name])
		if err != nil {
			return fmt.Errorf("secrets.%s: %w", name, err)
		}
		path := "kv/data/" + base + "/" + name
		cur, err := p.bao.do(http.MethodGet, path, nil)
		if err != nil {
			return err
		}
		var have map[string]string
		if data, ok := cur["data"].(map[string]any); ok {
			have, _ = stringMap(data["data"])
		}
		switch {
		case have != nil && maps.Equal(want, have):
			fmt.Fprintf(p.out, "unchanged  %s\n", path)
		case p.dry:
			fmt.Fprintf(p.out, "would push %s\n", path)
		default:
			if _, err := p.bao.do(http.MethodPost, path, map[string]any{"data": want}); err != nil {
				return err
			}
			fmt.Fprintf(p.out, "pushed     %s\n", path)
		}
	}
	list, err := p.bao.do("LIST", "kv/metadata/"+base+"/", nil)
	if err != nil {
		return err
	}
	if data, ok := list["data"].(map[string]any); ok {
		keys, _ := data["keys"].([]any)
		for _, k := range keys {
			name, _ := k.(string)
			if _, ok := doc.Secrets[name]; name != "" && !ok {
				fmt.Fprintf(p.out, "not in %s: kv/data/%s/%s (left in place)\n", file, base, name)
			}
		}
	}
	return nil
}

// pushK8s applies the decrypted Secret server-side: client-side apply would
// copy the plaintext values into the last-applied-configuration annotation.
func (p *pusher) pushK8s(file string) error {
	raw, err := sopsDecrypt(file)
	if err != nil {
		return err
	}
	verb := "apply"
	if p.dry {
		verb = "diff"
	}
	cmd := exec.Command("kubectl", verb, "--server-side", "--field-manager=push-secrets", "-f", "-")
	cmd.Stdin = bytes.NewReader(raw)
	var outb, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &outb, &errb
	err = cmd.Run()
	if p.dry {
		// kubectl diff exits 1 when there are differences. Its output is a
		// diff of the Secret, values included, so it is never printed.
		var ee *exec.ExitError
		switch {
		case err == nil:
			fmt.Fprintf(p.out, "unchanged  %s\n", file)
		case errors.As(err, &ee) && ee.ExitCode() == 1:
			fmt.Fprintf(p.out, "would apply %s\n", file)
		default:
			return fmt.Errorf("kubectl diff: %v", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("kubectl apply: %v: %s", err, strings.TrimSpace(errb.String()))
	}
	for _, line := range strings.Split(strings.TrimSpace(outb.String()), "\n") {
		if line != "" {
			fmt.Fprintf(p.out, "applied    %s\n", line)
		}
	}
	return nil
}

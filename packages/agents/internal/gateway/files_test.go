package gateway

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// localFake runs each exec on this machine, refusing arguments the gateway
// would refuse.
func localFake(t *testing.T) *Fake {
	f := NewFake()
	f.Sandboxes["sb"] = &FakeSandbox{Phase: PhaseReady}
	f.ExecFunc = func(_ string, argv []string) (ExecResult, error) {
		for i, a := range argv {
			if len(a) > MaxArgBytes || !utf8.ValidString(a) {
				t.Errorf("argument %d: %d bytes, valid UTF-8 %v", i, len(a), utf8.ValidString(a))
				return ExecResult{}, errors.New("refused")
			}
		}
		var out, errb bytes.Buffer
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return ExecResult{Stdout: out.Bytes(), Stderr: errb.Bytes(), ExitCode: exit.ExitCode()}, nil
		}
		return ExecResult{Stdout: out.Bytes(), Stderr: errb.Bytes()}, err
	}
	return f
}

// bigStdin is over two MaxArgBytes, with two-byte characters straddling the
// piece boundaries, and starts with "-" and ends with newlines.
var bigStdin = "-" + strings.Repeat("é", MaxArgBytes) + "\n%s $1 '\"\n\n"

func TestWriteFile(t *testing.T) {
	f := localFake(t)
	path := filepath.Join(t.TempDir(), "f")
	for _, content := range []string{bigStdin, "", "short"} {
		if err := WriteFile(context.Background(), f, "sb", path, content); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("wrote %d bytes, want %d", len(got), len(content))
		}
	}
}

func TestExecStdin(t *testing.T) {
	f := localFake(t)
	before, _ := filepath.Glob("/tmp/stdin-*")
	res, err := f.ExecStdin(context.Background(), "sb", []string{"cat"}, bigStdin)
	if err != nil || res.ExitCode != 0 {
		t.Fatal(err, res.ExitCode, string(res.Stderr))
	}
	if string(res.Stdout) != bigStdin {
		t.Errorf("stdin arrived as %d bytes, want %d", len(res.Stdout), len(bigStdin))
	}
	if after, _ := filepath.Glob("/tmp/stdin-*"); len(after) > len(before) {
		t.Errorf("stdin file left: %v", after)
	}
	res, err = f.ExecStdin(context.Background(), "sb", []string{"sh", "-c", "exit 7"}, "")
	if err != nil || res.ExitCode != 7 {
		t.Errorf("exit %d, %v; want the command's exit 7", res.ExitCode, err)
	}
}

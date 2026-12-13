package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"unicode/utf8"
)

// MaxArgBytes is the most the gateway takes in one exec argument (its
// MAX_EXEC_ARG_LEN): a longer one is refused with InvalidArgument. Text that
// can be longer goes in a file, by WriteFile, or on stdin, by ExecStdin.
const MaxArgBytes = 32 * 1024

// WriteFile writes content to path in the sandbox, replacing the file. It is
// sent in pieces of at most MaxArgBytes, each ending between UTF-8 characters
// since an argument must be valid UTF-8.
func WriteFile(ctx context.Context, g Gateway, name, path, content string) error {
	op := ">"
	for first := true; first || content != ""; first = false {
		piece := content[:cut(content, MaxArgBytes)]
		content = content[len(piece):]
		res, err := g.Exec(ctx, name, []string{"sh", "-c", `printf '%s' "$1" ` + op + ` "$2"`, "sh", piece, path})
		if err != nil {
			return err
		}
		if res.ExitCode != 0 {
			return fmt.Errorf("writing %s in %s: exit %d: %s", path, name, res.ExitCode, res.Stderr)
		}
		op = ">>"
	}
	return nil
}

// cut is the length of the longest prefix of s of at most n bytes that ends
// between UTF-8 characters.
func cut(s string, n int) int {
	if len(s) <= n {
		return len(s)
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}

// execStdin is ExecStdin over Exec: stdin goes to a new file in /tmp, which
// the command gets as its standard input; the file is removed once opened.
func execStdin(ctx context.Context, g Gateway, name string, argv []string, stdin string) (ExecResult, error) {
	b := make([]byte, 8)
	rand.Read(b)
	path := "/tmp/stdin-" + hex.EncodeToString(b)
	if err := WriteFile(ctx, g, name, path, stdin); err != nil {
		return ExecResult{}, err
	}
	return g.Exec(ctx, name, append([]string{"sh", "-c", `exec <"$1" && rm -f "$1" && shift && exec "$@"`, "sh", path}, argv...))
}

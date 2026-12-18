// Runs the embedded SQL files through the duckdb CLI (no cgo driver) and
// decodes its -json output.
package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed sql/*.sql
var sqlFiles embed.FS

// dataRoots are the local copies `wow-trade sync` keeps.
func wowahRoot() string { return envOr("WOWAH_ROOT", filepath.Join(home(), "wow-ah")) }
func wowgdRoot() string { return envOr("WOWGD_ROOT", filepath.Join(home(), "wow-gamedata")) }

func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// sqlValue renders a Go value as a DuckDB literal. Only the types the
// queries take: numbers, strings, times and lists of ints.
func sqlValue(v any) string {
	switch x := v.(type) {
	case int:
		return strconv.Itoa(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case string:
		return "'" + strings.ReplaceAll(x, "'", "''") + "'"
	case time.Time:
		return "TIMESTAMPTZ '" + x.UTC().Format("2006-01-02 15:04:05") + "+00'"
	case []int:
		parts := make([]string, len(x))
		for i, n := range x {
			parts[i] = strconv.Itoa(n)
		}
		return "[" + strings.Join(parts, ",") + "]::INTEGER[]"
	case []int64:
		parts := make([]string, len(x))
		for i, n := range x {
			parts[i] = strconv.FormatInt(n, 10)
		}
		return "[" + strings.Join(parts, ",") + "]::BIGINT[]"
	}
	panic(fmt.Sprintf("sqlValue: unsupported %T", v))
}

// runSQL runs an embedded file with the variables set first and decodes the
// final result's rows into out (a pointer to a slice).
func runSQL(file string, vars map[string]any, out any) error {
	body, err := sqlFiles.ReadFile("sql/" + file)
	if err != nil {
		return err
	}
	return runSQLText(file, body, vars, out)
}

// runSQLText is runSQL for a query given as text; file names it in errors.
func runSQLText(file string, body []byte, vars map[string]any, out any) error {
	var script bytes.Buffer
	names := make([]string, 0, len(vars))
	for k := range vars {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		fmt.Fprintf(&script, "SET VARIABLE %s = %s;\n", k, sqlValue(vars[k]))
	}
	script.Write(body)

	cmd := exec.Command("duckdb", "-json", "-bail", ":memory:")
	cmd.Stdin = &script
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("duckdb %s: %v: %s", file, err, strings.TrimSpace(stderr.String()))
	}
	// duckdb -json prints nothing for an empty result.
	raw := bytes.TrimSpace(stdout.Bytes())
	if len(raw) == 0 {
		raw = []byte("[]")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("duckdb %s: decoding output: %v", file, err)
	}
	return nil
}

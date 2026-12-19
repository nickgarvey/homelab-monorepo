// Command factory-definition validates and resolves the factory's Open
// Factory Spec tree.
//
//	factory-definition validate [--known-packages <file>] <dir>
//	factory-definition resolve [--flake-ref <ref>] <dir>
//	factory-definition resolve [--flake-ref <ref>] --git <repo> --rev <rev> [--path <dir>]
//
// validate exits non-zero and prints every problem when the tree is invalid.
// --known-packages is a JSON list of the flake's packages.<system> names that
// runner images may name. resolve prints the resolved definition as JSON;
// images are named by their flake installable, not built.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"homelab/factory/definition"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func usage() error {
	return errors.New("usage: factory-definition validate [--known-packages <file>] <dir>\n" +
		"       factory-definition resolve [--flake-ref <ref>] <dir>\n" +
		"       factory-definition resolve [--flake-ref <ref>] --git <repo> --rev <rev> [--path <dir>]")
}

func run(args []string) error {
	if len(args) == 0 {
		return usage()
	}
	ctx := context.Background()
	switch args[0] {
	case "validate":
		fl := flag.NewFlagSet("validate", flag.ContinueOnError)
		known := fl.String("known-packages", "", "JSON list of the flake's packages.<system> names")
		if err := fl.Parse(args[1:]); err != nil {
			return err
		}
		if fl.NArg() != 1 {
			return usage()
		}
		var opts definition.Options
		if *known != "" {
			data, err := os.ReadFile(*known)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(data, &opts.KnownPackages); err != nil {
				return fmt.Errorf("%s: %w", *known, err)
			}
		}
		f, err := definition.Resolve(ctx, os.DirFS(fl.Arg(0)), opts)
		if err != nil {
			return fmt.Errorf("the factory definition in %s is invalid:\n%w", fl.Arg(0), err)
		}
		fmt.Printf("factory %s: valid (%d workers, %d runners, %d automations)\n", f.Name, len(f.Workers), len(f.Runners), len(f.Automations))
		return nil
	case "resolve":
		fl := flag.NewFlagSet("resolve", flag.ContinueOnError)
		flakeRef := fl.String("flake-ref", "", "flake the images are built from")
		repo := fl.String("git", "", "git repository to read the definition from")
		rev := fl.String("rev", "HEAD", "commit to read, with --git")
		dir := fl.String("path", "factory", "factory directory in the repository, with --git")
		if err := fl.Parse(args[1:]); err != nil {
			return err
		}
		opts := definition.Options{FlakeRef: *flakeRef}
		var f *definition.Factory
		var err error
		switch {
		case *repo != "" && fl.NArg() == 0:
			abs, aerr := filepath.Abs(*repo)
			if aerr != nil {
				return aerr
			}
			f, err = definition.ResolveCommit(ctx, abs, *rev, *dir, opts)
		case *repo == "" && fl.NArg() == 1:
			f, err = definition.Resolve(ctx, os.DirFS(fl.Arg(0)), opts)
		default:
			return usage()
		}
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(f)
	}
	return usage()
}

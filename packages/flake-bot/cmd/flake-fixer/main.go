// flake-fixer runs the flake-bot fixer's MicroVM (modules/microvm/flake-fixer.nix):
//
//	flake-fixer host            on wabbajack: one boot of the VM for a fix attempt
//	flake-fixer guest-load-db   in the VM: make the host's store paths valid
//	flake-fixer guest-run       in the VM: pi on the job, patches handed back
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"homelab/flake-bot/internal/bot"
	"homelab/flake-bot/internal/fixer"
)

type envList []string

func (e *envList) String() string     { return strings.Join(*e, ",") }
func (e *envList) Set(v string) error { *e = append(*e, v); return nil }

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: flake-fixer host|guest-load-db|guest-run [flags]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	cmd, args := os.Args[1], os.Args[2:]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	var err error
	switch cmd {
	case "host":
		h := fixer.Host{Run: bot.ExecRunner{}}
		fs.StringVar(&h.Systemctl, "systemctl", "systemctl", "systemctl")
		fs.StringVar(&h.NixStore, "nix-store", "nix-store", "nix-store")
		fs.StringVar(&h.VM, "vm", "flake-fixer", "MicroVM name")
		fs.StringVar(&h.Overlay, "overlay", "/var/lib/microvms/flake-fixer/nix-rw-store.img", "The VM's writable store image")
		fs.StringVar(&h.In, "in", "/var/lib/flake-bot/fixer/in", "Job input (the worker's)")
		fs.StringVar(&h.Out, "out", "/var/lib/flake-bot/fixer/out", "Job output (made afresh)")
		fs.StringVar(&h.InOwner, "in-owner", "flake-bot", "Owner of the job input")
		fs.StringVar(&h.NixCache, "nix-cache", "", "The worker's nix cache directory, packed for the guest")
		fs.DurationVar(&h.Poll, "poll", 5*time.Second, "How often the VM's state is checked")
		_ = fs.Parse(args)
		err = h.RunOnce(ctx)
	case "guest-load-db", "guest-run":
		g := fixer.Guest{Run: bot.ExecRunner{}}
		var env envList
		fs.StringVar(&g.Git, "git", "git", "git")
		fs.StringVar(&g.Pi, "pi", "pi", "pi")
		fs.StringVar(&g.NixStore, "nix-store", "nix-store", "nix-store")
		fs.StringVar(&g.In, "in", "/job/in", "Job input (read-only)")
		fs.StringVar(&g.Out, "out", "/job/out", "Job output")
		fs.StringVar(&g.Work, "work", "/work", "The fixer user's home")
		fs.StringVar(&g.User, "user", "fixer", "User git and pi run as")
		fs.StringVar(&g.PiModels, "pi-models", "", "pi's models.json")
		fs.StringVar(&g.PiSettings, "pi-settings", "", "pi's settings.json")
		fs.StringVar(&g.KeyFile, "key", "", "litellm key file")
		fs.Var(&env, "env", "NAME=value added to git's and pi's environment (repeatable)")
		_ = fs.Parse(args)
		g.Env = env
		if cmd == "guest-load-db" {
			err = g.LoadDB(ctx)
		} else {
			err = g.RunOnce(ctx)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		os.Exit(2)
	}
	if err != nil {
		slog.Error("flake-fixer "+cmd, "error", err)
		os.Exit(1)
	}
}

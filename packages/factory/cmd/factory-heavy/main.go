// Command factory-heavy is the factory's heavy runner
// (modules/services/factory-heavy.nix, modules/microvm/factory-heavy.nix):
//
//	factory-heavy worker          on the host: the Temporal worker on the
//	                              factory-heavy queue, and the key proxy
//	factory-heavy host            on the host, as root: one boot of the VM
//	factory-heavy guest-load-db   in the VM: the host's store paths, the job's nix settings
//	factory-heavy guest-run       in the VM: pi on the stage, results handed back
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

	"homelab/factory/heavyrunner"
)

type envList []string

func (e *envList) String() string     { return strings.Join(*e, ",") }
func (e *envList) Set(v string) error { *e = append(*e, v); return nil }

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: factory-heavy worker|host|guest-load-db|guest-run [flags]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	cmd, args := os.Args[1], os.Args[2:]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	var err error
	switch cmd {
	case "worker":
		var w workerConfig
		w.flags(fs)
		_ = fs.Parse(args)
		err = w.run(ctx, log)
	case "host":
		h := heavyrunner.Host{Run: heavyrunner.Exec{}}
		fs.StringVar(&h.Systemctl, "systemctl", "systemctl", "systemctl")
		fs.StringVar(&h.NixStore, "nix-store", "nix-store", "nix-store")
		fs.StringVar(&h.VM, "vm", "factory-heavy", "MicroVM name")
		fs.StringVar(&h.Overlay, "overlay", "/var/lib/microvms/factory-heavy/nix-rw-store.img", "The VM's writable store image")
		fs.StringVar(&h.In, "in", "/var/lib/factory-heavy/vm/in", "Job input (the worker's)")
		fs.StringVar(&h.Out, "out", "/var/lib/factory-heavy/vm/out", "Job output (made afresh)")
		fs.StringVar(&h.InOwner, "in-owner", "factory-heavy", "Owner of the job input")
		fs.DurationVar(&h.Poll, "poll", 5*time.Second, "How often the VM's state is checked")
		_ = fs.Parse(args)
		err = h.RunOnce(ctx)
	case "guest-load-db", "guest-run":
		g := heavyrunner.Guest{Run: heavyrunner.Exec{}}
		var env envList
		fs.StringVar(&g.Git, "git", "git", "git")
		fs.StringVar(&g.Pi, "pi", "pi", "pi")
		fs.StringVar(&g.NixStore, "nix-store", "nix-store", "nix-store")
		fs.StringVar(&g.In, "in", "/job/in", "Job input (read-only)")
		fs.StringVar(&g.Out, "out", "/job/out", "Job output")
		fs.StringVar(&g.Work, "work", "/work", "The agent user's home")
		fs.StringVar(&g.User, "user", "agent", "User git and pi run as")
		fs.StringVar(&g.NixConf, "nix-conf", "/run/factory-heavy/nix.conf", "nix.conf fragment for the job's settings")
		fs.StringVar(&g.ProxyURL, "proxy-url", "http://10.232.0.1:4000/v1", "The key proxy's OpenAI API")
		fs.IntVar(&g.ContextWindow, "context-window", 128000, "The model's context window, for pi")
		fs.IntVar(&g.MaxTokens, "max-tokens", 32000, "The model's output limit, for pi")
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
		log.Error("factory-heavy "+cmd, "error", err)
		os.Exit(1)
	}
}

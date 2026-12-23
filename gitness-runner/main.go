// Command gitness-runner runs the CI jobs of gitness, or of a GitLab.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"gitness-runner/internal/config"
	"gitness-runner/internal/helper"
	"gitness-runner/internal/runner"
)

// Set by the linker.
var (
	version  = "dev"
	revision = "HEAD"
)

// art is made by moul.io/banner, as the one of the command line.
const art = `       _  _
 __ _ (_)| |_  _ _   ___  ___ ___ ___  _ _  _  _  _ _   _ _   ___  _ _
/ _` + "`" + ` || ||  _|| ' \ / -_)(_-<(_-<|___|| '_|| || || ' \ | ' \ / -_)| '_|
\__, ||_| \__||_||_|\___|/__//__/     |_|   \_,_||_||_||_||_|\___||_|
|___/`

const usage = `Runs the CI jobs of gitness, or of a GitLab. It's configured by environment variables only: see gitness-doc/docs/runners.md.

  gitness-runner            takes jobs and runs them
  gitness-runner version    shows the version
  gitness-runner helper     does a stage of a job, for the runner itself
`

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "helper": // in the container next to the job's, or on the machine of the job
			openFiles()
			os.Exit(helper.Main(os.Stdin, os.Stdout))
		case "version": // alone: the runner reads it on the machines of the jobs
			fmt.Println(version)
			return
		case "--version", "-v":
			fmt.Printf("%s\ngitness-runner %s\n", art, version)
			return
		case "help", "--help", "-h":
			fmt.Printf("%s\n%s", art, usage)
			return
		default:
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
	}
	conf := config.Load(version)
	var level slog.Level
	_ = level.UnmarshalText([]byte(conf.LogLevel))
	options := &slog.HandlerOptions{Level: level}
	if strings.EqualFold(conf.LogFormat, "text") {
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, options)))
	} else {
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, options)))
	}

	// The first signal lets the running jobs finish, the second one stops them.
	ctx, stop := context.WithCancel(context.Background())
	abort, kill := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	go func() {
		<-signals
		slog.Info("stopping")
		stop()
		select {
		case <-signals:
		case <-time.After(conf.ShutdownTimeout):
		}
		slog.Warn("stopping the running jobs")
		kill()
	}()

	r, err := runner.New(conf, version, revision)
	if err == nil {
		err = r.Run(ctx, abort)
	}
	if err != nil {
		slog.Error("the runner stops", "error", err)
		os.Exit(1)
	}
}

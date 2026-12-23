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

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "helper": // in the container next to the job's
			syscall.Umask(0) // the image of the job may not be root
			os.Exit(helper.Main(os.Stdin, os.Stdout))
		case "version", "--version":
			fmt.Println(version)
			return
		default:
			fmt.Fprintln(os.Stderr, "gitness-runner has no argument, it's configured by environment variables")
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

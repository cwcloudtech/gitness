// Command gitness-api is the whole server: the API, git over HTTP and SSH, and the
// background jobs.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"gitness-api/internal/config"
	"gitness-api/internal/gitserver"
	"gitness-api/internal/server"
	"gitness-api/internal/storage"
)

func main() {
	// git runs this same binary for its hooks, under their names.
	if name := filepath.Base(os.Args[0]); name == "pre-receive" || name == "post-receive" {
		os.Exit(gitserver.RunHook(name))
	}
	cfg, err := config.Load()
	level := slog.LevelInfo
	_ = level.UnmarshalText([]byte(cfg.LogLevel))
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})))
	if err == nil {
		err = storage.Prepare(&cfg)
	}
	if err == nil {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		err = run(ctx, cfg)
	}
	if err != nil {
		slog.Error("gitness stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config.Config) error {
	handler, wait, err := server.Start(ctx, cfg)
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: ":" + cfg.Port, Handler: handler, ReadHeaderTimeout: 20 * time.Second, IdleTimeout: 2 * time.Minute, Protocols: new(http.Protocols)}
	// HTTP/2 without TLS is for the scion clients (gRPC), behind the reverse proxy.
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)
	go func() {
		<-ctx.Done()
		stop, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = srv.Shutdown(stop)
	}()
	slog.Info("gitness is ready", "port", cfg.Port, "ssh_port", cfg.SSHPort, "version", cfg.Version)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	wait()
	return nil
}

// Package server puts the parts together.
package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"gitness-api/internal/ai"
	"gitness-api/internal/api"
	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/gitserver"
	"gitness-api/internal/notify"
	"gitness-api/internal/telemetry"
)

// Start opens the database, prepares the storage and starts the background work. wait
// returns once the last tasks are done.
func Start(ctx context.Context, cfg config.Config) (handler http.Handler, wait func(), err error) {
	tel, err := telemetry.Start(ctx, cfg.OTELEndpoint, cfg.OTELProto, cfg.Version)
	if err != nil {
		return nil, nil, fmt.Errorf("telemetry: %w", err)
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL, cfg.PoolSize)
	if err != nil {
		return nil, nil, err
	}
	if err := db.EnsurePartitions(ctx, pool); err != nil {
		return nil, nil, err
	}
	for _, dir := range []string{cfg.ReposPath, cfg.ArtifactsPath, cfg.BuildsPath, cfg.UploadsPath, cfg.LFSPath} {
		if err := os.MkdirAll(dir, 0o2770); err != nil {
			return nil, nil, fmt.Errorf("storage: %w", err)
		}
	}
	app := core.New(cfg, pool)
	discord := notify.New(cfg.DiscordToken)
	app.Notify = discord.Notify
	if err := app.EnsureRoot(ctx); err != nil {
		return nil, nil, fmt.Errorf("first administrator: %w", err)
	}
	run := filepath.Join(os.TempDir(), "gitness")
	git, err := gitserver.New(app, run)
	if err != nil {
		return nil, nil, err
	}
	if err := git.ListenSSH(ctx, ":"+cfg.SSHPort, cfg.SSHHostKeyDir); err != nil {
		return nil, nil, fmt.Errorf("SSH: %w", err)
	}
	a := api.New(app, git)
	a.MFARoutes()
	a.SignInRoutes()
	a.OIDCRoutes()
	a.AIRoutes(ai.New(cfg.AIAllowPrivate), tel.Tokens)
	a.IntegrationRoutes()
	a.SystemRoutes(tel.Metrics)
	a.Observe, a.Wrap = tel.Observe, tel.Wrap
	a.UserRoutes()
	a.GroupRoutes()
	a.ProjectRoutes()
	a.RepositoryRoutes()

	app.Hook = a.DiscordHook(discord, app.Hook) // after the webhooks
	discord.Address = a.DiscordAddress
	// gitness: job: app.Handle("discord", discord.Deliver), and discord.Enqueue = app.Enqueue(…, "discord", message, …)
	// gitness: job: app.Every("purge temporary", 10*time.Minute, app.PurgeTemporary), and app.CleanSessions
	app.Notify(fmt.Sprintf("[START] :rocket: gitness-api %s is starting", cfg.Version))
	done, sent := make(chan struct{}), make(chan struct{})
	quiet, stop := context.WithCancel(context.Background())
	go func() { app.Work(ctx, 8); close(done) }()
	go func() { discord.Run(quiet); close(sent) }()
	return a.Handler(), func() { <-done; stop(); <-sent; tel.Stop(); pool.Close() }, nil
}

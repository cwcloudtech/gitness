// Package server puts the parts together.
package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"gitness-api/internal/ai"
	"gitness-api/internal/api"
	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/files"
	"gitness-api/internal/gitserver"
	"gitness-api/internal/httpx"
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
	httpx.TrustedProxies = cfg.TrustedProxies
	stored, err := files.New(cfg)
	if err != nil {
		return nil, nil, err
	}
	go stored.Check(ctx)
	app := core.New(cfg, pool, stored)
	discord := notify.New(cfg.DiscordToken)
	app.Notify = discord.Notify
	// The instances which start together would create the same things.
	if err := app.WithLock(ctx, "start", 5*time.Minute, func(ctx context.Context) error {
		if err := db.EnsurePartitions(ctx, pool); err != nil {
			return err
		}
		if err := app.EnsureSettings(ctx); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
		if err := app.EnsureAdmin(ctx); err != nil {
			return fmt.Errorf("administrator of GITNESS_ADMIN_USERNAME: %w", err)
		}
		if err := app.EnsureRoot(ctx); err != nil {
			return fmt.Errorf("first administrator: %w", err)
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	run := filepath.Join(os.TempDir(), "gitness")
	git, err := gitserver.New(app, run)
	if err != nil {
		return nil, nil, err
	}
	if err := git.ListenSSH(ctx, ":"+cfg.SSHPort); err != nil {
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
	a.CommitSearchRoutes()
	a.GraphRoutes()
	a.SkillRoutes()
	a.IssueRoutes()
	a.PlanningRoutes()
	a.MergeRoutes()
	a.ReleaseRoutes()
	a.SettingRoutes()
	a.ActivityRoutes()
	a.WikiRoutes()
	a.CIRoutes()
	a.ExtraRoutes()
	a.MailRoutes()
	a.AuditRoutes()
	a.BackupRoutes()
	a.StorageRoutes()
	app.OnPush = append(app.OnPush, a.MergesAfterPush)
	app.Hook = a.SendHooks
	a.Jobs()

	app.Hook = a.DiscordHook(discord, app.Hook) // after the webhooks
	discord.Address = a.DiscordAddress
	app.Handle("discord", func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		return discord.Deliver(ctx, t.Data)
	})
	discord.Enqueue = func(m notify.Message) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return app.Enqueue(ctx, app.Pool, "discord", core.Task{Project: m.ProjectID}.With(m), core.Options{})
	}
	app.Every("purge_temporary", 10*time.Minute, app.PurgeTemporary)
	app.Notify(fmt.Sprintf("[START] :rocket: gitness-api %s is starting", cfg.Version))
	done, sent, followed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	quiet, stop := context.WithCancel(context.Background())
	go func() { app.Work(ctx, 8); close(done) }()
	go func() { discord.Run(quiet); close(sent) }()
	go func() { app.Follow(quiet); close(followed) }()
	return a.Handler(), func() {
		<-done
		stop()
		<-sent
		<-followed
		tel.Stop()
		pool.Close()
	}, nil
}

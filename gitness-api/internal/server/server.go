// Package server puts the parts together.
package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"gitness-api/internal/api"
	"gitness-api/internal/config"
	"gitness-api/internal/core"
	"gitness-api/internal/db"
	"gitness-api/internal/gitserver"
)

// Start opens the database, prepares the storage and starts the background work. wait
// returns once the last tasks are done.
func Start(ctx context.Context, cfg config.Config) (handler http.Handler, wait func(), err error) {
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
	a.UserRoutes()
	a.GroupRoutes()
	a.ProjectRoutes()
	a.RepositoryRoutes()
	a.IssueRoutes()
	a.PlanningRoutes()
	a.MergeRoutes()
	a.ReleaseRoutes()
	a.SettingRoutes()
	a.ActivityRoutes()
	a.WikiRoutes()
	app.OnPush = append(app.OnPush, a.MergesAfterPush)
	app.Hook = a.SendHooks

	done := make(chan struct{})
	go func() { app.Work(ctx, 8); close(done) }()
	return a.Handler(), func() { <-done; pool.Close() }, nil
}

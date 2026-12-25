package core

import (
	"context"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/gitn"
	"gitness-api/internal/gitx"
)

// ScionStore keeps the repositories of the scion projects: in the database, without any git repository.
type ScionStore interface {
	// Create makes the repository of a new project, from another one when there's one, or with a first empty
	// changeset on the default branch. It gives the project with its repository.
	Create(ctx context.Context, p *Project, u *User, defaultBranch string, from *gitx.Repo) (*Project, error)
	// Move changes a branch, to a commit which is already in the repository.
	Move(ctx context.Context, p *Project, u *User, c RefChange) error
	// MoveRefs changes branches and tags, all or none.
	MoveRefs(ctx context.Context, p *Project, u *User, list []RefChange) error
	// Native is the repository of a project, or its wiki, as git sees it.
	Native(p *Project, wiki bool) gitn.Database
	// Refresh brings on the disk the packs of the object storages, for a backup.
	Refresh(ctx context.Context) error
	// Forget deletes later the packs of a project which is being deleted.
	Forget(ctx context.Context, p *Project) error
}

// SetScion makes a project a scion one.
func SetScion(ctx context.Context, tx pgx.Tx, project int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO gitness_scion_repositories (project_id) VALUES ($1)`, project)
	return err
}

// The types of repository of a project.
const (
	GitRepository   = "git"
	ScionRepository = "scion"
	// ScionStorage isn't a type: the repository moves between the disk and an object storage.
	ScionStorage = "storage"
)

// RepositoryType is git, or scion.
func (p *Project) RepositoryType() string {
	if p.Scion {
		return ScionRepository
	}
	return GitRepository
}

// TokenByID finds an access token which is still valid.
func (a *App) TokenByID(ctx context.Context, id int64) (*Token, error) {
	return Row[Token](ctx, a.Pool, `SELECT `+tokenColumns+` FROM personal_access_tokens
		WHERE id = $1 AND NOT coalesce(revoked, false) AND (expires_at IS NULL OR expires_at > current_date)
		AND NOT EXISTS (SELECT 1 FROM gitness_token_expirations e WHERE e.token_id = personal_access_tokens.id AND e.expires_at <= now())`, id)
}

// JobByID finds a job which is still running.
func (a *App) JobByID(ctx context.Context, id int64) (*JobAuth, error) {
	return Row[JobAuth](ctx, a.Pool, `SELECT id, project_id, commit_id pipeline_id, partition_id, user_id, coalesce(ref, '') AS ref, coalesce(tag, false) tag
		FROM p_ci_builds WHERE id = $1 AND status IN ('running', 'canceling') AND partition_id = ANY (SELECT id FROM ci_partitions)`, id)
}

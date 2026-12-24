package core

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// ScionStore keeps the repositories of the scion projects, beside their git repository.
type ScionStore interface {
	// Create makes the repository of a new project: from its git branches when it has some, or
	// with a first empty changeset on the default branch.
	Create(ctx context.Context, p *Project, u *User, defaultBranch string) error
	// Move changes a branch, to a commit which is already in the git repository.
	Move(ctx context.Context, p *Project, u *User, c RefChange) error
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

// Package db opens the PostgreSQL database shared with GitLab and keeps its partitions.
package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Q is a pool or a transaction.
type Q interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Open connects, waiting for a database which is still starting. The timestamps without
// time zone of GitLab are in UTC.
func Open(ctx context.Context, url string, poolSize int) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = int32(poolSize) // #nosec G115 -- a setting, small
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	cfg.ConnConfig.RuntimeParams["application_name"] = "gitness"
	// Compiling a query takes hundreds of times longer than running the short ones of gitness,
	// and the planner chooses it too easily with partitioned tables. The URL can still ask for it.
	if _, ok := cfg.ConnConfig.RuntimeParams["jit"]; !ok {
		cfg.ConnConfig.RuntimeParams["jit"] = "off"
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	for i := 0; ; i++ {
		if err = pool.Ping(ctx); err == nil {
			return pool, nil
		}
		if i == 30 {
			return nil, fmt.Errorf("the database doesn't answer: %w", err)
		}
		time.Sleep(time.Second)
	}
}

// HasColumn tells whether a table has a column: the first versions of GitLab 19 don't have all
// the ones of the schema gitness creates.
func HasColumn(ctx context.Context, q Q, table, column string) (ok bool, err error) {
	err = q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1 AND column_name = $2)`, table, column).Scan(&ok)
	return ok, err
}

// NotFound reports a query without any row.
func NotFound(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// UniqueViolation reports a duplicate.
func UniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// Deadlock reports a transaction which PostgreSQL stopped because another one waited for it too.
func Deadlock(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "40P01"
}

// The usages of internal_ids (Enums::InternalId).
const (
	IIDIssues, IIDMergeRequests, IIDDeployments, IIDMilestones = 0, 1, 2, 3
	IIDEpics, IIDPipelines                                     = 4, 5
)

// NextIID gives the next number of a project (or namespace) scope. The existing numbers are the ones of
// table where column is id: a scope which GitLab never counted, or whose counter is late, goes on from them.
func NextIID(ctx context.Context, tx Q, scopeColumn string, scopeID int64, usage int, table, column string, id int64) (int64, error) {
	var iid int64
	last := fmt.Sprintf(`(SELECT coalesce(max(iid), 0) FROM %s WHERE %s = $3::bigint)`, table, column)
	err := tx.QueryRow(ctx, fmt.Sprintf(`UPDATE internal_ids SET last_value = greatest(last_value, %s) + 1
		WHERE %s = $1 AND usage = $2 RETURNING last_value`, last, scopeColumn), scopeID, usage, id).Scan(&iid)
	if !NotFound(err) {
		return iid, err
	}
	err = tx.QueryRow(ctx, fmt.Sprintf(`INSERT INTO internal_ids (%s, usage, last_value)
		VALUES ($1::bigint, $2, %s + 1)
		ON CONFLICT (usage, %s) WHERE %s IS NOT NULL DO UPDATE SET last_value = greatest(internal_ids.last_value + 1, excluded.last_value)
		RETURNING last_value`, scopeColumn, last, scopeColumn, scopeColumn), scopeID, usage, id).Scan(&iid)
	return iid, err
}

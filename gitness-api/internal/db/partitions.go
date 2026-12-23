package db

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// GitLab creates the partitions from the application, not from its migrations. gitness
// does the same: on an existing database it extends what GitLab made, on a new one it
// creates the first ones.

const (
	firstCIPartition  = 100
	idPartitionWidth  = 10_000_000
	hookLogsRetention = 14 * 24 * time.Hour
)

var rangeBound = regexp.MustCompile(`FROM \((.*?)\) TO \((.*?)\)`)

type parentTable struct {
	name, key, keyType string
	list               bool
}

// EnsurePartitions creates the partitions the next days need, and drops the old webhook logs.
func EnsurePartitions(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO gitness_locks (name, token, expires_at) VALUES ('partitions', '', now()) ON CONFLICT (name) DO UPDATE SET expires_at = now()`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ci_partitions (id, status, created_at, updated_at)
			SELECT $1, 2, now(), now() WHERE NOT EXISTS (SELECT 1 FROM ci_partitions)`, firstCIPartition); err != nil {
			return err
		}
		current, err := CurrentCIPartition(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT c.relname, a.attname, format_type(a.atttypid, NULL), p.partstrat = 'l'
			FROM pg_partitioned_table p JOIN pg_class c ON c.oid = p.partrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = 'public'
			JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = p.partattrs[0]
			WHERE p.partstrat IN ('l', 'r') AND p.partnatts = 1 AND a.attname <> 'runner_type'`)
		if err != nil {
			return err
		}
		parents, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (p parentTable, err error) {
			return p, r.Scan(&p.name, &p.key, &p.keyType, &p.list)
		})
		if err != nil {
			return err
		}
		for _, p := range parents {
			if err := ensureTable(ctx, tx, p, current); err != nil {
				return fmt.Errorf("partitions of %s: %w", p.name, err)
			}
		}
		return nil
	})
}

// CurrentCIPartition is the partition_id the new pipelines are written with.
func CurrentCIPartition(ctx context.Context, q Q) (id int64, err error) {
	err = q.QueryRow(ctx, `SELECT id FROM ci_partitions ORDER BY (status = 2) DESC, id DESC LIMIT 1`).Scan(&id)
	return id, err
}

func ensureTable(ctx context.Context, tx pgx.Tx, p parentTable, ciPartition int64) error {
	rows, err := tx.Query(ctx, `SELECT c.oid::regclass::text, pg_get_expr(c.relpartbound, c.oid)
		FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = ('public.' || quote_ident($1))::regclass`, p.name)
	if err != nil {
		return err
	}
	type part struct{ name, bound string }
	parts, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x part, err error) {
		return x, r.Scan(&x.name, &x.bound)
	})
	if err != nil {
		return err
	}
	create := func(suffix, bound string) error {
		name := strings.TrimPrefix(p.name, "p_") + "_" + suffix
		if len(name) > 63 {
			name = name[len(name)-63:]
		}
		_, err := tx.Exec(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS gitlab_partitions_dynamic.%s PARTITION OF public.%s FOR VALUES %s`,
			pgx.Identifier{name}.Sanitize(), pgx.Identifier{p.name}.Sanitize(), bound))
		if err == nil {
			slog.Debug("partition created", "table", name)
		}
		return err
	}

	switch {
	case p.list:
		value := int64(1)
		if p.key == "partition_id" {
			value = ciPartition
		} else if len(parts) > 0 {
			return nil // sliding partitions: the default of the column follows the last one
		}
		for _, x := range parts {
			for _, v := range regexp.MustCompile(`\d+`).FindAllString(x.bound, -1) {
				if v == strconv.FormatInt(value, 10) {
					return nil
				}
			}
		}
		return create(strconv.FormatInt(value, 10), fmt.Sprintf("IN ('%d')", value))

	case strings.HasPrefix(p.keyType, "timestamp"), p.keyType == "date":
		daily := strings.HasSuffix(p.name, "_daily")
		var last time.Time
		for _, x := range parts {
			m := rangeBound.FindStringSubmatch(x.bound)
			if m == nil {
				continue
			}
			to, err := parseBound(m[2])
			if err != nil {
				continue // MAXVALUE
			}
			if p.name == "web_hook_logs_daily" && to.Before(time.Now().Add(-hookLogsRetention)) {
				if _, err := tx.Exec(ctx, "DROP TABLE "+x.name); err != nil {
					return err
				}
				continue
			}
			if to.After(last) {
				last = to
			}
		}
		now := time.Now().UTC()
		step, horizon := func(t time.Time) time.Time { return t.AddDate(0, 1, 0) }, now.AddDate(0, 2, 0)
		start, layout := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC), "200601"
		if daily {
			step, horizon = func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }, now.AddDate(0, 0, 7)
			start, layout = now.Truncate(24*time.Hour), "20060102"
		}
		if last.After(start) {
			start = last
		}
		for from := start; from.Before(horizon); from = step(from) {
			if err := create(from.Format(layout), fmt.Sprintf("FROM ('%s') TO ('%s')", from.Format(time.DateOnly), step(from).Format(time.DateOnly))); err != nil {
				return err
			}
		}
		return nil

	case p.keyType == "bigint" || p.keyType == "integer":
		last, width := int64(0), int64(idPartitionWidth)
		for _, x := range parts {
			m := rangeBound.FindStringSubmatch(x.bound)
			if m == nil {
				continue
			}
			to, err := strconv.ParseInt(strings.Trim(m[2], "'"), 10, 64)
			if err != nil {
				return nil // open-ended
			}
			if to > last {
				last = to
				if from, err := strconv.ParseInt(strings.Trim(m[1], "'"), 10, 64); err == nil {
					width = to - from
				}
			}
		}
		if last == 0 {
			return create("1", fmt.Sprintf("FROM (MINVALUE) TO ('%d')", width))
		}
		// Extended one partition ahead of the ids in use.
		var used int64
		if err := tx.QueryRow(ctx, fmt.Sprintf(`SELECT coalesce(max(%s), 0) FROM public.%s`,
			pgx.Identifier{p.key}.Sanitize(), pgx.Identifier{p.name}.Sanitize())).Scan(&used); err != nil {
			return err
		}
		if used+width < last {
			return nil
		}
		return create(strconv.FormatInt(last, 10), fmt.Sprintf("FROM ('%d') TO ('%d')", last, last+width))
	}
	return nil
}

func parseBound(s string) (time.Time, error) {
	s = strings.Trim(s, "'")
	for _, layout := range []string{"2006-01-02 15:04:05-07", "2006-01-02 15:04:05", time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unknown bound %q", s)
}

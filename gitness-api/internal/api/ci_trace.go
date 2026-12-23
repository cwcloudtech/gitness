package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/db"
)

// The log of a running job is in the database, in GitLab's chunks: the instance which
// answers may change at each request. It becomes a file when the job is over.
const (
	traceChunk    = 128 << 10
	chunkDatabase = 2
	maxTrace      = 100 << 20
)

func traceSize(ctx context.Context, q db.Q, id int64) (int64, error) {
	return core.One[int64](ctx, q, `SELECT coalesce((SELECT chunk_index::bigint * $2 + coalesce(octet_length(raw_data), 0) FROM ci_build_trace_chunks WHERE build_id = $1 AND data_store = $3 ORDER BY chunk_index DESC LIMIT 1), 0)`, id, traceChunk, chunkDatabase)
}

// appendTrace writes a part of a log at its place, and returns the new size. When a part is
// missing before it, nothing is written: the runner sends it again.
func (s *API) appendTrace(ctx context.Context, b *build, start int64, data []byte) (size int64, err error) {
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, ($2 % 2147483647)::int)`, 7203, b.ID); err != nil {
			return err
		}
		if size, err = traceSize(ctx, tx, b.ID); err != nil || start > size || len(data) == 0 && start == size {
			return err
		}
		index := start / traceChunk
		if start < size {
			if _, err := tx.Exec(ctx, `DELETE FROM ci_build_trace_chunks WHERE build_id = $1 AND chunk_index > $2`, b.ID, index); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE ci_build_trace_chunks SET raw_data = substring(raw_data FROM 1 FOR $3) WHERE build_id = $1 AND chunk_index = $2`, b.ID, index, start%traceChunk); err != nil {
				return err
			}
		}
		at := start % traceChunk
		size = start + int64(len(data))
		for len(data) > 0 {
			n := min(int64(len(data)), traceChunk-at)
			if _, err := tx.Exec(ctx, `INSERT INTO ci_build_trace_chunks (chunk_index, data_store, raw_data, build_id, partition_id, project_id) VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (build_id, chunk_index) DO UPDATE SET raw_data = coalesce(ci_build_trace_chunks.raw_data, ''::bytea) || excluded.raw_data, lock_version = ci_build_trace_chunks.lock_version + 1`, index, chunkDatabase, data[:n], b.ID, b.PartitionID, b.ProjectID); err != nil {
				return err
			}
			data, at = data[n:], 0
			index++
		}
		return nil
	})
	return size, err
}

type memory struct{ *bytes.Reader }

func (memory) Close() error { return nil }

// oldTrace is where GitLab wrote the log of a running job when it used files.
func (s *API) oldTrace(b *build) string {
	return filepath.Join(s.Cfg.BuildsPath, b.CreatedAt.UTC().Format("2006_01"), strconv.FormatInt(b.ProjectID, 10), strconv.FormatInt(b.ID, 10)+".log")
}

// openTrace opens the log of a job. An empty one when there's none.
func (s *API) openTrace(ctx context.Context, b *build, from int64) (io.ReadSeekCloser, int64, error) {
	files, err := s.artifactsOf(ctx, []int64{b.ID})
	if err != nil {
		return nil, 0, err
	}
	for _, a := range files[b.ID] {
		if a.FileType == artifactTrace {
			f, err := os.Open(s.artifactPath(&a))
			if errors.Is(err, os.ErrNotExist) {
				return memory{bytes.NewReader(nil)}, 0, nil
			}
			if err != nil {
				return nil, 0, err
			}
			st, err := f.Stat()
			if err != nil {
				f.Close()
				return nil, 0, err
			}
			return f, st.Size(), nil
		}
	}
	size, err := traceSize(ctx, s.Pool, b.ID)
	if err != nil {
		return nil, 0, err
	}
	if size == 0 {
		if f, err := os.Open(s.oldTrace(b)); err == nil {
			st, err := f.Stat()
			return f, st.Size(), err
		}
		return memory{bytes.NewReader(nil)}, 0, nil
	}
	return &chunks{ctx: ctx, s: s, id: b.ID, size: size, at: from, have: -1}, size, nil
}

// chunks reads a log in the database, one chunk at a time.
type chunks struct {
	ctx      context.Context
	s        *API
	id       int64
	size, at int64
	have     int64
	data     []byte
}

func (c *chunks) Read(p []byte) (int, error) {
	if c.at >= c.size {
		return 0, io.EOF
	}
	index := c.at / traceChunk
	if c.have != index {
		data, err := core.One[[]byte](c.ctx, c.s.Pool, `SELECT coalesce((SELECT raw_data FROM ci_build_trace_chunks WHERE build_id = $1 AND chunk_index = $2), ''::bytea)`, c.id, index)
		if err != nil {
			return 0, err
		}
		c.data, c.have = data, index
	}
	at := c.at % traceChunk
	if at >= int64(len(c.data)) {
		return 0, io.EOF // archived or erased meanwhile
	}
	n := copy(p, c.data[at:min(int64(len(c.data)), at+c.size-c.at)])
	c.at += int64(n)
	return n, nil
}

func (c *chunks) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += c.at
	case io.SeekEnd:
		offset += c.size
	}
	if offset < 0 {
		return 0, errors.New("negative position")
	}
	c.at = offset
	return offset, nil
}

func (c *chunks) Close() error { return nil }

// archiveTrace moves the log of a finished job to a file.
func (s *API) archiveTrace(ctx context.Context, b *build) error {
	files, err := s.artifactsOf(ctx, []int64{b.ID})
	if err != nil {
		return err
	}
	for _, a := range files[b.ID] {
		if a.FileType == artifactTrace {
			_, err := s.Pool.Exec(ctx, `DELETE FROM ci_build_trace_chunks WHERE build_id = $1`, b.ID)
			return err
		}
	}
	f, size, err := s.openTrace(ctx, b, 0)
	if err != nil || size == 0 {
		return err
	}
	defer f.Close()
	id, err := s.saveArtifact(ctx, b, f, newArtifact{Type: artifactTrace, Name: "job.log", NoExpiry: true})
	if err != nil {
		return err
	}
	if _, err := s.Pool.Exec(ctx, `INSERT INTO p_ci_build_trace_metadata (build_id, partition_id, project_id, trace_artifact_id, last_archival_attempt_at, archived_at, archival_attempts) VALUES ($1, $2, $3, $4, now(), now(), 1)
		ON CONFLICT (build_id, partition_id) DO UPDATE SET trace_artifact_id = excluded.trace_artifact_id, archived_at = now(), last_archival_attempt_at = now()`, b.ID, b.PartitionID, b.ProjectID, id); err != nil {
		return err
	}
	if _, err := s.Pool.Exec(ctx, `DELETE FROM ci_build_trace_chunks WHERE build_id = $1`, b.ID); err != nil {
		return err
	}
	if err := os.Remove(s.oldTrace(b)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

var (
	ansi     = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	aNumber  = regexp.MustCompile(`\d+(?:\.\d+)?`)
	rubyOpts = regexp.MustCompile(`^/(.*)/([mix]*)$`)
)

// coverageIn finds the last coverage written in a log, with the expression of the job.
func coverageIn(log, expr string) *float64 {
	if m := rubyOpts.FindStringSubmatch(expr); m != nil {
		expr = m[1]
		if strings.Contains(m[2], "i") {
			expr = "(?i)" + expr
		}
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil
	}
	lines := strings.Split(log, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		all := re.FindAllStringSubmatch(ansi.ReplaceAllString(lines[i], ""), -1)
		if len(all) == 0 {
			continue
		}
		m := all[len(all)-1]
		found := m[0]
		if len(m) > 1 {
			found = m[1]
		}
		if v, err := strconv.ParseFloat(aNumber.FindString(found), 64); err == nil {
			return &v
		}
	}
	return nil
}

// jobFinished does what follows the end of a job: its log, its coverage, its environment.
func (s *API) jobFinished(ctx context.Context, id int64) error {
	b, err := buildByID(ctx, s.Pool, id)
	if err != nil || b == nil || !finished(b.Status) {
		return err
	}
	if b.CoverageRegex != nil && b.Coverage == nil {
		f, size, err := s.openTrace(ctx, b, 0)
		if err != nil {
			return err
		}
		if size > maxTrace {
			_, _ = f.Seek(size-maxTrace, io.SeekStart)
		}
		log, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			return err
		}
		if v := coverageIn(string(log), *b.CoverageRegex); v != nil {
			if _, err := s.Pool.Exec(ctx, `UPDATE p_ci_builds SET coverage = $2 WHERE id = $1`, b.ID, *v); err != nil {
				return err
			}
		}
	}
	return s.archiveTrace(ctx, b)
}

type eraser struct{ files []string }

func (e eraser) do() error {
	var errs []error
	for _, f := range e.files {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		_ = os.Remove(filepath.Dir(f)) // when it's empty
	}
	return errors.Join(errs...)
}

// deleteArtifacts removes files of jobs: the rows first, so that nobody sees a file which is gone.
func (s *API) deleteArtifacts(ctx context.Context, cond string, args ...any) (int, error) {
	list, err := core.Rows[artifact](ctx, s.Pool, `DELETE FROM p_ci_job_artifacts a WHERE `+cond+` RETURNING `+artifactCols, args...)
	if err != nil {
		return 0, err
	}
	e := eraser{}
	for i := range list {
		e.files = append(e.files, s.artifactPath(&list[i]))
	}
	return len(list), e.do()
}

func (s *API) eraseJob(ctx context.Context, b *build, u *core.User) error {
	if _, err := s.deleteArtifacts(ctx, `a.job_id = $1`, b.ID); err != nil {
		return err
	}
	if _, err := s.Pool.Exec(ctx, `DELETE FROM ci_build_trace_chunks WHERE build_id = $1`, b.ID); err != nil {
		return err
	}
	if err := os.Remove(s.oldTrace(b)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, err := s.Pool.Exec(ctx, `UPDATE p_ci_builds SET erased_at = now(), erased_by_id = $2, artifacts_expire_at = NULL WHERE id = $1`, b.ID, u.ID)
	return err
}

// hashedPath is GitLab's directory of an artifact.
func hashedPath(at time.Time, project, job, id int64) string {
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(strconv.FormatInt(project, 10))))
	return filepath.Join(sum[:2], sum[2:4], sum, at.UTC().Format("2006_01_02"), strconv.FormatInt(job, 10), strconv.FormatInt(id, 10))
}

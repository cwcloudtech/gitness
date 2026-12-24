package api

import (
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/ci"
	"gitness-api/internal/core"
	"gitness-api/internal/files"
	"gitness-api/internal/httpx"
)

const (
	artifactArchive  = 1
	artifactMetadata = 2
	artifactTrace    = 3
	artifactJUnit    = 4
	artifactDotenv   = 16
	artifactNotes    = 30

	formatRaw  = 1
	formatZip  = 2
	formatGzip = 3
)

type artifactKind struct {
	ID     int
	Format int
	File   string
}

// artifactKinds are the reports of GitLab, with the name of their file.
var artifactKinds = map[string]artifactKind{
	"archive": {1, formatZip, "artifacts.zip"}, "metadata": {2, formatGzip, "metadata.gz"}, "trace": {3, formatRaw, "job.log"}, "junit": {4, formatGzip, "junit.xml"}, "sast": {5, formatRaw, "gl-sast-report.json"},
	"dependency_scanning": {6, formatRaw, "gl-dependency-scanning-report.json"}, "container_scanning": {7, formatRaw, "gl-container-scanning-report.json"}, "dast": {8, formatRaw, "gl-dast-report.json"}, "codequality": {9, formatRaw, "gl-code-quality-report.json"},
	"license_scanning": {101, formatRaw, "gl-license-scanning-report.json"}, "performance": {11, formatRaw, "performance.json"}, "metrics": {12, formatGzip, "metrics.txt"}, "metrics_referee": {13, formatGzip, ""}, "network_referee": {14, formatGzip, ""},
	"lsif": {15, formatZip, "lsif.json"}, "dotenv": {16, formatGzip, ".env"}, "cobertura": {17, formatGzip, "cobertura-coverage.xml"}, "terraform": {18, formatRaw, "tfplan.json"}, "accessibility": {19, formatRaw, "gl-accessibility.json"},
	"cluster_applications": {20, formatGzip, "gl-cluster-applications.json"}, "secret_detection": {21, formatRaw, "gl-secret-detection-report.json"}, "requirements": {22, formatRaw, "requirements.json"}, "coverage_fuzzing": {23, formatRaw, "gl-coverage-fuzzing.json"},
	"browser_performance": {24, formatRaw, "browser-performance.json"}, "load_performance": {25, formatRaw, "load-performance.json"}, "api_fuzzing": {26, formatRaw, "gl-api-fuzzing-report.json"}, "cluster_image_scanning": {27, formatRaw, "gl-cluster-image-scanning-report.json"},
	"cyclonedx": {28, formatGzip, "gl-sbom.cdx.json"}, "requirements_v2": {29, formatRaw, "requirements_v2.json"}, "annotations": {30, formatGzip, "gl-annotations.json"}, "repository_xray": {31, formatGzip, "gl-repository-xray.json"}, "jacoco": {32, formatGzip, "jacoco-coverage.xml"},
	"sarif": {34, formatRaw, "gl-sarif.json"},
}

type artifact struct {
	ID, ProjectID, JobID, PartitionID int64
	FileType                          int
	Size                              int64
	File                              string
	FileFormat, FileLocation          *int16
	FileFinalPath                     *string
	CreatedAt                         time.Time
	ExpireAt                          *time.Time
	Locked, Accessibility             int16
	FileStore                         int
}

const artifactCols = `a.id, a.project_id, a.job_id, a.partition_id, a.file_type, coalesce(a.size, 0) AS size, coalesce(a.file, '') AS file, a.file_format, a.file_location, a.file_final_path, a.created_at, a.expire_at, coalesce(a.locked, 2) AS locked, a.accessibility, a.file_store`

func (a *artifact) kind() string {
	for k, v := range artifactKinds {
		if v.ID == a.FileType {
			return k
		}
	}
	return "unknown"
}

func (a *artifact) format() any {
	if a.FileFormat == nil {
		return nil
	}
	return map[int16]string{formatRaw: "raw", formatZip: "zip", formatGzip: "gzip"}[*a.FileFormat]
}

func (a *artifact) expired() bool { return a.ExpireAt != nil && a.ExpireAt.Before(time.Now()) }

// key is the name of the file, the same on the disk and in a bucket.
func (a *artifact) key() string {
	if a.FileFinalPath != nil && *a.FileFinalPath != "" {
		return *a.FileFinalPath
	}
	if a.FileLocation != nil && *a.FileLocation == 1 {
		return path.Join(a.CreatedAt.UTC().Format("2006_01"), strconv.FormatInt(a.ProjectID, 10), strconv.FormatInt(a.JobID, 10), path.Base(a.File))
	}
	return path.Join(hashedPath(a.CreatedAt, a.ProjectID, a.JobID, a.ID), path.Base(a.File))
}

// finalKey is the name GitLab gives to a file which is in a bucket before its row exists.
func finalKey(project int64) string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	h := hex.EncodeToString(raw)
	return path.Join(filepath.ToSlash(core.HashedDir("", project)), "@final", h[:2], h[2:4], h[4:])
}

func (s *API) openArtifact(ctx context.Context, a *artifact) (files.File, error) {
	return s.Files.Artifacts.In(a.FileStore).Open(ctx, a.key())
}

func (s *API) artifactsOf(ctx context.Context, ids []int64) (map[int64][]artifact, error) {
	out := map[int64][]artifact{}
	if len(ids) == 0 {
		return out, nil
	}
	list, err := core.Rows[artifact](ctx, s.Pool, `SELECT `+artifactCols+` FROM p_ci_job_artifacts a WHERE a.job_id = ANY($1) ORDER BY a.file_type`, ids)
	for _, a := range list {
		out[a.JobID] = append(out[a.JobID], a)
	}
	return out, err
}

func (s *API) artifactOf(ctx context.Context, job int64, kind int) (*artifact, error) {
	return core.Row[artifact](ctx, s.Pool, `SELECT `+artifactCols+` FROM p_ci_job_artifacts a WHERE a.job_id = $1 AND a.file_type = $2`, job, kind)
}

type newArtifact struct {
	Type, Format, Accessibility int
	Name                        string
	ExpireAt                    *time.Time
	NoExpiry                    bool
	ExposedAs                   *string
	ExposedPaths                []string
}

func (s *API) keepsLatest(ctx context.Context, projectID int64) (bool, error) {
	return core.One[bool](ctx, s.Pool, `SELECT coalesce((SELECT keep_latest_artifact FROM application_settings ORDER BY id DESC LIMIT 1), true) AND coalesce((SELECT keep_latest_artifact FROM project_ci_cd_settings WHERE project_id = $1), true)`, projectID)
}

// saveArtifact writes a file of a job at its place, then its row.
func (s *API) saveArtifact(ctx context.Context, b *build, r io.Reader, n newArtifact) (int64, error) {
	in, err := s.Files.Artifacts.Receive(r)
	if err != nil {
		return 0, err
	}
	defer in.Discard()
	if n.Format == 0 {
		n.Format = formatRaw
	}
	a := &artifact{ProjectID: b.ProjectID, JobID: b.ID, CreatedAt: core.Now(), File: n.Name, FileStore: s.Files.Artifacts.Target()}
	store := s.Files.Artifacts.In(a.FileStore)
	if a.FileStore == files.Bucket {
		// The file first, under a name without the id: no transaction waits for the bucket.
		a.FileFinalPath = core.Ptr(finalKey(b.ProjectID))
		if err := store.Put(ctx, a.key(), in.Path); err != nil {
			return 0, err
		}
	}
	inserted := false
	err = s.Tx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO p_ci_job_artifacts (project_id, file_type, size, created_at, updated_at, expire_at, file, file_store, file_sha256, file_format, file_location, job_id, locked, partition_id, accessibility, exposed_as, exposed_paths, file_final_path)
			VALUES ($1, $2, $3, $4, $4, $5, $6, $15, $7, $8, 2, $9, coalesce((SELECT CASE WHEN p.locked = 1 THEN 1 ELSE 0 END FROM p_ci_pipelines p WHERE p.id = $13), 0), $10, $11, $12, $14, $16) RETURNING id`,
			b.ProjectID, n.Type, in.Size, a.CreatedAt, n.ExpireAt, n.Name, in.SHA256, n.Format, b.ID, b.PartitionID, n.Accessibility, n.ExposedAs, b.PipelineID, n.ExposedPaths, a.FileStore, a.FileFinalPath).Scan(&a.ID); err != nil {
			return err
		}
		if n.Type == artifactArchive {
			if _, err := tx.Exec(ctx, `UPDATE p_ci_builds SET artifacts_expire_at = $2 WHERE id = $1`, b.ID, n.ExpireAt); err != nil {
				return err
			}
		}
		inserted = true
		if a.FileStore == files.Bucket {
			return nil
		}
		return store.Put(ctx, a.key(), in.Path)
	})
	if err != nil && !inserted && a.FileStore == files.Bucket {
		err = errors.Join(err, store.Remove(context.WithoutCancel(ctx), a.key()))
	}
	return a.ID, err
}

type openZip struct {
	*zip.Reader
	io.Closer
}

// zipMetadata writes the list of the files of an archive, in the format of GitLab's Workhorse.
func zipMetadata(w io.Writer, archive *zip.Reader) error {
	out := gzip.NewWriter(w)
	write := func(b []byte) error {
		if err := binary.Write(out, binary.BigEndian, uint32(len(b))); err != nil { // #nosec G115 -- a line of a few bytes
			return err
		}
		_, err := out.Write(b)
		return err
	}
	if err := errors.Join(write([]byte("GitLab Build Artifacts Metadata 0.0.2\n")), write([]byte("{}"))); err != nil {
		return err
	}
	all := map[string]*zip.File{}
	for _, f := range archive.File {
		all[f.Name] = f
		for d := path.Dir(f.Name); d != "." && d != "/"; d = path.Dir(d) {
			if _, ok := all[d+"/"]; !ok {
				all[d+"/"] = nil
			}
		}
	}
	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}
	sort.Strings(names)
	type entry struct {
		Modified int64  `json:"modified,omitempty"`
		Mode     string `json:"mode,omitempty"`
		CRC      uint32 `json:"crc"`
		Size     uint64 `json:"size"`
		Zipped   uint64 `json:"zipped"`
		Comment  string `json:"comment,omitempty"`
	}
	for _, n := range names {
		var e entry
		if f := all[n]; f != nil {
			e = entry{f.Modified.Unix(), strconv.FormatUint(uint64(f.Mode().Perm()), 8), f.CRC32, f.UncompressedSize64, f.CompressedSize64, f.Comment}
		}
		raw, err := json.Marshal(e)
		if err == nil {
			err = errors.Join(write([]byte(n)), write(append(raw, '\n')))
		}
		if err != nil {
			return err
		}
	}
	return out.Close()
}

// openArchive opens the archive of a job. nil when there's none.
func (s *API) openArchive(ctx context.Context, job int64) (*openZip, *artifact, error) {
	a, err := s.artifactOf(ctx, job, artifactArchive)
	if err != nil || a == nil {
		return nil, nil, err
	}
	f, err := s.openArtifact(ctx, a)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	z, err := zip.NewReader(f, f.Size())
	if err != nil {
		return nil, nil, errors.Join(err, f.Close())
	}
	return &openZip{z, f}, a, nil
}

// artifactEntry reads a file of the archive of a job. nil when it isn't there.
func (s *API) artifactEntry(ctx context.Context, job int64, name string, limit int64) ([]byte, error) {
	z, _, err := s.openArchive(ctx, job)
	if err != nil || z == nil {
		return nil, err
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name == name && !f.FileInfo().IsDir() {
			r, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer r.Close()
			raw, err := io.ReadAll(io.LimitReader(r, limit))
			if raw == nil {
				raw = []byte{}
			}
			return raw, err
		}
	}
	return nil, nil
}

// readReport reads a report, unpacked.
func (s *API) readReport(ctx context.Context, a *artifact, limit int64) ([]byte, error) {
	f, err := s.openArtifact(ctx, a)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var r io.Reader = f
	if a.FileFormat != nil && *a.FileFormat == formatGzip {
		// The runner sends one gzip member per file.
		z, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer z.Close()
		r = z
	}
	return io.ReadAll(io.LimitReader(r, limit))
}

func (s *API) maxArtifact(ctx context.Context, p *core.Project) (int64, error) {
	n, err := core.One[int64](ctx, s.Pool, `SELECT coalesce((SELECT max_artifacts_size FROM projects WHERE id = $1), (SELECT n.max_artifacts_size FROM unnest($2::bigint[]) WITH ORDINALITY AS t(id, n) JOIN namespaces n ON n.id = t.id WHERE n.max_artifacts_size IS NOT NULL ORDER BY t.n DESC LIMIT 1),
		(SELECT max_artifacts_size FROM application_settings ORDER BY id DESC LIMIT 1), 100)::bigint`, p.ID, p.TraversalIDs)
	return n << 20, err
}

func tooLarge() error { return httpx.Fail(413, "413 Request Entity Too Large") }

// uploadArtifact is POST /jobs/:id/artifacts.
func (s *API) uploadArtifact(c *C) error {
	ctx := c.R.Context()
	b, err := s.runningJob(c)
	if err != nil {
		return err
	}
	p, err := s.ProjectByID(ctx, b.ProjectID)
	if err != nil {
		return err
	}
	limit, err := s.maxArtifact(ctx, p)
	if err != nil {
		return err
	}
	if httpx.Late(c.R) {
		if err := c.ReadForm(limit + 1<<20); err != nil {
			return err
		}
	}
	kind := c.P.Str("artifact_type")
	if kind == "" {
		kind = "archive"
	}
	k, ok := artifactKinds[kind]
	if !ok {
		return httpx.Invalid(M{"error": "artifact_type does not have a valid value"})
	}
	f := c.P.File("file")
	if f == nil {
		return httpx.BadRequest("- Missing artifacts file!")
	}
	if f.Size > limit {
		return tooLarge()
	}
	n := newArtifact{Type: k.ID, Format: k.Format, Name: path.Base(strings.ReplaceAll(f.Filename, "\\", "/"))}
	if v := c.P.Str("artifact_format"); v != "" {
		n.Format = map[string]int{"raw": formatRaw, "zip": formatZip, "gzip": formatGzip}[v]
	}
	if n.Name == "." || n.Name == "/" || n.Name == "" {
		n.Name = k.File
	}
	access := c.P.Str("accessibility")
	if a := b.conf().Options.at("artifacts"); access == "" && a != nil {
		access = a.str("access")
		if a["public"] == false {
			access = "none"
		}
	}
	n.Accessibility = map[string]int{"private": 1, "developer": 1, "none": 2, "maintainer": 3}[access]
	expire := c.P.Str("expire_in")
	if expire == "" {
		if expire, err = core.One[string](ctx, s.Pool, `SELECT coalesce((SELECT default_artifacts_expire_in FROM application_settings ORDER BY id DESC LIMIT 1), '30 days')`); err != nil {
			return err
		}
	}
	if d, ok := ci.ParseDuration(expire); ok && d > 0 {
		n.ExpireAt = core.Ptr(core.Now().Add(d))
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	old, err := s.artifactOf(ctx, b.ID, k.ID)
	if err != nil {
		return err
	}
	if old != nil {
		// The runner may send twice a file whose first answer was lost.
		if old.Size == f.Size {
			return c.Created(M{"message": "201 Created"})
		}
		return httpx.BadRequest("another artifact of the same type already exists")
	}
	var archive *zip.Reader
	if k.ID == artifactArchive && n.Format == formatZip {
		if archive, err = zip.NewReader(src, f.Size); err != nil {
			return httpx.BadRequest("the archive can't be read")
		}
	}
	if k.ID == artifactDotenv {
		if err := s.saveDotenv(ctx, b, src); err != nil {
			return err
		}
		if _, err := src.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	if _, err := s.saveArtifact(ctx, b, src, n); err != nil {
		return err
	}
	if archive != nil {
		pr, pw := io.Pipe()
		go func() { pw.CloseWithError(zipMetadata(pw, archive)) }()
		m := newArtifact{Type: artifactMetadata, Format: formatGzip, Name: "metadata.gz", ExpireAt: n.ExpireAt, Accessibility: n.Accessibility}
		if a := b.conf().Options.at("artifacts"); a != nil && a.str("expose_as") != "" {
			m.ExposedAs, m.ExposedPaths = core.Ptr(a.str("expose_as")), a.strs("paths")
		}
		_, err := s.saveArtifact(ctx, b, pr, m)
		pr.Close()
		if err != nil {
			return err
		}
	}
	return c.Created(M{"message": "201 Created"})
}

var dotenvLine = regexp.MustCompile(`^\s*([A-Za-z0-9_]+)=(.*)$`)

// saveDotenv keeps the variables a job gives to the next ones.
func (s *API) saveDotenv(ctx context.Context, b *build, r io.Reader) error {
	z, err := gzip.NewReader(r)
	if err != nil {
		return httpx.BadRequest("Invalid Format")
	}
	raw, err := io.ReadAll(io.LimitReader(z, 5<<10+1))
	if err != nil {
		return httpx.BadRequest("Invalid Format")
	}
	if len(raw) > 5<<10 {
		return httpx.BadRequest("Dotenv Artifact Too Big. Maximum Allowable Size: 5120")
	}
	vars := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		m := dotenvLine.FindStringSubmatch(line)
		if m == nil {
			return httpx.BadRequest("Invalid Format")
		}
		vars[m[1]] = m[2]
	}
	if len(vars) > 20*10 {
		return httpx.BadRequest("Dotenv files cannot have more than 200 variables")
	}
	return s.Tx(ctx, func(tx pgx.Tx) error {
		for k, v := range vars {
			value, iv := s.Box.SealGCM(v)
			if _, err := tx.Exec(ctx, `INSERT INTO ci_job_variables (key, encrypted_value, encrypted_value_iv, job_id, variable_type, source, partition_id, project_id) VALUES ($1, $2, $3, $4, 1, 1, $5, $6)
				ON CONFLICT (key, job_id) DO UPDATE SET encrypted_value = excluded.encrypted_value, encrypted_value_iv = excluded.encrypted_value_iv`, k, value, iv, b.ID, b.PartitionID, b.ProjectID); err != nil {
				return err
			}
		}
		return nil
	})
}

// jobVariables are the variables given to jobs (0: by hand, 1: by a dotenv report).
func (s *API) jobVariables(ctx context.Context, ids []int64, source int) (varList, error) {
	type row struct {
		Key           string
		Encrypted, IV *string
		VariableType  int
		Raw           bool
	}
	list, err := core.Rows[row](ctx, s.Pool, `SELECT key, encrypted_value AS encrypted, encrypted_value_iv AS iv, variable_type, raw FROM ci_job_variables WHERE job_id = ANY($1) AND source = $2 ORDER BY id`, ids, source)
	if err != nil {
		return nil, err
	}
	out := varList{}
	for _, r := range list {
		v := ""
		if r.Encrypted != nil && r.IV != nil {
			if v, err = s.Box.OpenGCM(*r.Encrypted, *r.IV); err != nil {
				return nil, fmt.Errorf("variable %s: %w", r.Key, err)
			}
		}
		out = append(out, ciVar{Key: r.Key, Value: v, File: r.VariableType == 2, Raw: r.Raw})
	}
	return out, nil
}

// dependency is a job whose files another one receives.
type dependency struct {
	ID, PartitionID, ProjectID int64
	Name, Status               string
	ErasedAt                   *time.Time
	TokenEncrypted             *string
	Artifacts                  bool
}

// dependencies are the jobs whose files and variables a job receives.
func (s *API) dependencies(ctx context.Context, b *build) ([]dependency, error) {
	o := b.conf().Options
	const cols = `SELECT b.id, b.partition_id, b.project_id, b.name, b.status, b.erased_at, b.token_encrypted`
	var out []dependency
	only, limited := o.strs("dependencies"), o["dependencies"] != nil
	if !limited || len(only) > 0 {
		var err error
		if b.dag() {
			out, err = core.Rows[dependency](ctx, s.Pool, cols+`, n.artifacts FROM p_ci_build_needs n JOIN p_ci_builds b ON b.name = n.name AND b.commit_id = $2 AND b.partition_id = $3 WHERE n.build_id = $1 AND n.partition_id = $3 AND n.artifacts AND b.type = 'Ci::Build' AND NOT coalesce(b.retried, false) ORDER BY b.id`, b.ID, b.PipelineID, b.PartitionID)
		} else {
			out, err = core.Rows[dependency](ctx, s.Pool, cols+`, true AS artifacts FROM p_ci_builds b WHERE b.commit_id = $1 AND b.partition_id = $2 AND b.stage_idx < $3 AND b.type = 'Ci::Build' AND NOT coalesce(b.retried, false) ORDER BY b.stage_idx, b.id`, b.PipelineID, b.PartitionID, b.StageIdx)
		}
		if err != nil {
			return nil, err
		}
		if limited {
			out = slices.DeleteFunc(out, func(d dependency) bool { return !slices.Contains(only, d.Name) })
		}
	}
	// needs:pipeline:job, in the same family of pipelines.
	for _, x := range o.list("cross_dependencies") {
		m, _ := x.(map[string]any)
		c := opts(m)
		if c["pipeline"] == nil || c["artifacts"] == false {
			continue
		}
		id, name := c.str("pipeline"), c.str("job")
		if strings.ContainsAny(id, "$") {
			run := &ciRun{s: s}
			vars, err := s.varsOf(ctx, run, b, false)
			if err != nil {
				return nil, err
			}
			id, name = ci.Expand(id, vars.hash(), false), ci.Expand(name, vars.hash(), false)
		}
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			continue
		}
		list, err := core.Rows[dependency](ctx, s.Pool, `WITH RECURSIVE up(id) AS (SELECT $1::bigint UNION SELECT l.source_pipeline_id FROM ci_sources_pipelines l JOIN up ON l.pipeline_id = up.id WHERE l.source_project_id = l.project_id),
			family(id) AS (SELECT id FROM up UNION SELECT l.pipeline_id FROM ci_sources_pipelines l JOIN family f ON l.source_pipeline_id = f.id WHERE l.source_project_id = l.project_id)
			`+cols+`, true AS artifacts FROM p_ci_builds b WHERE b.commit_id = $2 AND b.commit_id IN (SELECT id FROM family) AND b.name = $3 AND b.type = 'Ci::Build' AND b.status = 'success' AND NOT coalesce(b.retried, false)`, b.PipelineID, n, name)
		if err != nil {
			return nil, err
		}
		out = append(out, list...)
	}
	return out, nil
}

func (s *API) dotenvOf(ctx context.Context, b *build) (varList, error) {
	deps, err := s.dependencies(ctx, b)
	if err != nil || len(deps) == 0 {
		return nil, err
	}
	var ids []int64
	for _, d := range deps {
		ids = append(ids, d.ID)
	}
	return s.jobVariables(ctx, ids, 1)
}

// mayReadArtifacts applies artifacts:access.
func (p *Project) mayReadArtifacts(a *artifact) bool {
	switch a.Accessibility {
	case 1:
		return p.Can(Develop)
	case 2:
		return false
	case 3:
		return p.Can(Maintain)
	}
	return p.Can(ReadBuilds)
}

func (s *API) sendFile(c *C, store files.Store, key, name, contentType string) error {
	f, err := store.Open(c.R.Context(), key)
	if errors.Is(err, fs.ErrNotExist) {
		return httpx.NotFound("")
	}
	if err != nil {
		return err
	}
	defer f.Close()
	c.W.Header().Set("Content-Type", contentType)
	c.W.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(c.W, c.R, name, f.ModTime(), f)
	return nil
}

// sendArtifacts sends the archive of a job, or one of its reports.
func (s *API) sendArtifacts(c *C, p *Project, b *build) error {
	kind := c.P.Str("file_type")
	if kind == "" {
		kind = "archive"
	}
	k, ok := artifactKinds[kind]
	if !ok {
		return httpx.Invalid(M{"error": "file_type does not have a valid value"})
	}
	a, err := s.artifactOf(c.R.Context(), b.ID, k.ID)
	if err != nil {
		return err
	}
	if a == nil || a.expired() && a.Locked == 0 {
		return httpx.NotFound("")
	}
	if !p.mayReadArtifacts(a) {
		return httpx.Forbidden("")
	}
	ct := map[string]string{"zip": "application/zip", "gzip": "application/gzip"}[fmt.Sprint(a.format())]
	if ct == "" {
		ct = "application/octet-stream"
	}
	return s.sendFile(c, s.Files.Artifacts.In(a.FileStore), a.key(), a.File, ct)
}

func (s *API) sendEntry(c *C, p *Project, b *build, name string) error {
	z, a, err := s.openArchive(c.R.Context(), b.ID)
	if err != nil {
		return err
	}
	if z == nil {
		return httpx.NotFound("")
	}
	defer z.Close()
	if !p.mayReadArtifacts(a) {
		return httpx.Forbidden("")
	}
	for _, f := range z.File {
		if f.Name != name || f.FileInfo().IsDir() {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		defer r.Close()
		ct := mime.TypeByExtension(path.Ext(name))
		if ct == "" || strings.HasPrefix(ct, "text/html") || strings.Contains(ct, "xml") || strings.Contains(ct, "javascript") {
			ct = "text/plain; charset=utf-8" // never a page of our own site
		}
		c.W.Header().Set("Content-Type", ct)
		c.W.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		c.W.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}))
		c.W.Header().Set("Content-Length", strconv.FormatUint(f.UncompressedSize64, 10))
		_, _ = io.Copy(c.W, r) // #nosec G110 -- sent as it goes, never kept in memory
		return nil
	}
	return httpx.NotFound("")
}

// artifactTree lists a directory of the archive.
func (s *API) artifactTree(c *C, p *Project, b *build) error {
	z, a, err := s.openArchive(c.R.Context(), b.ID)
	if err != nil {
		return err
	}
	if z == nil {
		return httpx.NotFound("")
	}
	defer z.Close()
	if !p.mayReadArtifacts(a) {
		return httpx.Forbidden("")
	}
	dir := strings.Trim(c.P.Str("path"), "/")
	if dir != "" {
		dir += "/"
	}
	recursive := c.P.Bool("recursive", false)
	seen := map[string]M{}
	for _, f := range z.File {
		rest, ok := strings.CutPrefix(strings.TrimPrefix(f.Name, "./"), dir)
		if !ok || rest == "" {
			continue
		}
		parts := strings.Split(strings.TrimSuffix(rest, "/"), "/")
		isDir := strings.HasSuffix(rest, "/")
		for i := range parts {
			if i > 0 && !recursive {
				break
			}
			full := dir + strings.Join(parts[:i+1], "/")
			if i < len(parts)-1 || isDir {
				if seen[full+"/"] == nil {
					seen[full+"/"] = M{"name": parts[i], "path": full + "/", "type": "directory"}
				}
				continue
			}
			seen[full] = M{"name": parts[i], "path": full, "type": "file", "size": f.UncompressedSize64, "mode": fmt.Sprintf("100%o", f.Mode().Perm())}
		}
	}
	if dir != "" && len(seen) == 0 {
		return httpx.NotFound("Path")
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := strings.HasSuffix(names[i], "/"), strings.HasSuffix(names[j], "/")
		if a != b && !recursive {
			return a
		}
		return names[i] < names[j]
	})
	out := make([]M, len(names))
	for i, n := range names {
		out[i] = seen[n]
	}
	return httpx.Slice(c, out)
}

// The JUnit reports, for the tests of a pipeline.
type junitCase struct {
	Name      string     `xml:"name,attr"`
	Class     string     `xml:"classname,attr"`
	File      string     `xml:"file,attr"`
	Time      string     `xml:"time,attr"`
	Failure   *junitText `xml:"failure"`
	Error     *junitText `xml:"error"`
	Skipped   *junitText `xml:"skipped"`
	SystemOut string     `xml:"system-out"`
	SystemErr string     `xml:"system-err"`
}

type junitText struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

type junitSuite struct {
	Cases  []junitCase  `xml:"testcase"`
	Suites []junitSuite `xml:"testsuite"`
}

func (s junitSuite) all() []junitCase {
	out := s.Cases
	for _, x := range s.Suites {
		out = append(out, x.all()...)
	}
	return out
}

// testReport sums up the JUnit reports of a pipeline.
func (s *API) testReport(ctx context.Context, p *core.Project, pipe *pipeline, cases bool) (M, error) {
	type row struct {
		artifact
		JobName string
	}
	list, err := core.Rows[row](ctx, s.Pool, `SELECT `+artifactCols+`, b.name AS job_name FROM p_ci_job_artifacts a JOIN p_ci_builds b ON b.id = a.job_id AND b.partition_id = a.partition_id WHERE b.commit_id = $1 AND b.partition_id = $2 AND a.file_type = $3 AND NOT coalesce(b.retried, false) ORDER BY b.stage_idx, b.id`, pipe.ID, pipe.PartitionID, artifactJUnit)
	if err != nil {
		return nil, err
	}
	total := struct {
		time                             float64
		count, ok, failed, skipped, errs int
	}{}
	suites := []M{}
	at := map[string]int{}
	for i := range list {
		name := groupOf(list[i].JobName)
		var problem any
		var found []junitCase
		raw, err := s.readReport(ctx, &list[i].artifact, 100<<20)
		if err == nil {
			// The reports of a job are put one after the other in the same file.
			dec := xml.NewDecoder(strings.NewReader(string(raw)))
			dec.Strict = false
			for {
				var x junitSuite
				if err = dec.Decode(&x); err != nil {
					break
				}
				found = append(found, x.all()...)
			}
			if errors.Is(err, io.EOF) {
				err = nil
			}
		}
		if err != nil {
			problem = "JUnit data parsing failed: " + err.Error()
		}
		j, ok := at[name]
		if !ok {
			j = len(suites)
			at[name] = j
			suites = append(suites, M{"name": name, "total_time": 0.0, "total_count": 0, "success_count": 0, "failed_count": 0, "skipped_count": 0, "error_count": 0, "suite_error": problem, "build_ids": []int64{}, "test_cases": []M{}})
		}
		x := suites[j]
		x["build_ids"] = append(x["build_ids"].([]int64), list[i].JobID)
		for _, t := range found {
			sec, _ := strconv.ParseFloat(strings.ReplaceAll(t.Time, ",", ""), 64)
			status, output := "success", any(nil)
			detail := func(v *junitText) any {
				if strings.TrimSpace(v.Text) == "" {
					return v.Message
				}
				return strings.TrimSpace(strings.TrimSpace(v.Message) + "\n" + v.Text)
			}
			switch {
			case t.Failure != nil:
				status, output = "failed", detail(t.Failure)
				total.failed++
			case t.Error != nil:
				status, output = "error", detail(t.Error)
				total.errs++
			case t.Skipped != nil:
				status, output = "skipped", detail(t.Skipped)
				total.skipped++
			default:
				total.ok++
			}
			total.count++
			total.time += sec
			x["total_count"], x["total_time"] = x["total_count"].(int)+1, x["total_time"].(float64)+sec
			x[status+"_count"] = x[status+"_count"].(int) + 1
			var file any
			if t.File != "" {
				file = t.File
			}
			x["test_cases"] = append(x["test_cases"].([]M), M{"status": status, "name": t.Name, "classname": t.Class, "file": file, "execution_time": sec, "system_output": output, "stack_trace": nil, "recent_failures": nil, "attachment_url": nil})
		}
	}
	if !cases {
		for _, x := range suites {
			delete(x, "test_cases")
		}
		return M{"total": M{"time": total.time, "count": total.count, "success": total.ok, "failed": total.failed, "skipped": total.skipped, "error": total.errs, "suite_error": nil}, "test_suites": suites}, nil
	}
	for _, x := range suites {
		delete(x, "build_ids")
	}
	return M{"total_time": total.time, "total_count": total.count, "success_count": total.ok, "failed_count": total.failed, "skipped_count": total.skipped, "error_count": total.errs, "test_suites": suites}, nil
}

// purgeArtifacts deletes the files whose time has come, except the last ones of each branch.
func (s *API) purgeArtifacts(ctx context.Context) error {
	for range 50 {
		n, err := s.deleteArtifacts(ctx, `(a.id, a.partition_id) IN (SELECT x.id, x.partition_id FROM p_ci_job_artifacts x JOIN p_ci_builds b ON b.id = x.job_id AND b.partition_id = x.partition_id JOIN p_ci_pipelines p ON p.id = b.commit_id AND p.partition_id = b.partition_id
			WHERE x.expire_at < now() AND x.file_type <> 3 AND (x.locked = 0 OR p.locked = 0) LIMIT 200)`)
		if err != nil || n < 200 {
			return err
		}
	}
	return nil
}

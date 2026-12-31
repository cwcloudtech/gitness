package api

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/scionserver"
)

const (
	onDisk     = "disk"
	onS3       = "s3"
	bucketBody = "type* disk|s3 The disk of the instance, or a bucket with an S3 API\nendpoint string Address of the storage, https://s3.amazonaws.com by default\nregion string us-east-1 by default\n" +
		"bucket string Name of the bucket, which must exist. Required for s3\nfolder string Folder in the bucket\npath_style auto|true|false Whether the bucket is in the path of the addresses\n" +
		"access_key string Required for s3\nsecret_key string Required for s3, unless it doesn't change. It's encrypted and never shown\n" +
		"create_bucket boolean The infrastructure provider of the instance creates the bucket: only the cloud and the region are read. Its name is the path of the project or of the group, with a few characters which make it unique: the answer has the real one, and comes once it's ready, which may take a few minutes. When there is no key for it, a 422 with the code bucket_without_key has the endpoint, the region and the bucket: send them again with a key, without create_bucket\n" +
		"cloud string One of GET /v1/infrastructure/clouds, with create_bucket, when the provider has several of them\n" +
		"existing string Import this bucket of the infrastructure provider, one of GET /v1/infrastructure/existing: nothing else is read. Only for the administrators of the instance"
)

func showBucket(b *scionserver.Bucket) M {
	if b == nil {
		return M{"type": onDisk}
	}
	return M{"type": onS3, "endpoint": b.Endpoint, "region": b.Region, "bucket": b.Bucket, "folder": b.Folder, "path_style": b.PathStyle}
}

// scionStorage is the setting of a project or a group: its own or the inherited one. The key is only
// shown where it was given.
func (s *API) scionStorage(ctx context.Context, project int64, groups []int64) (M, *scionserver.Storage, error) {
	x, err := s.Changesets.StorageOf(ctx, project, groups)
	if err != nil {
		return nil, nil, err
	}
	m := M{"type": onDisk, "own": false, "inherited_from": nil}
	if x == nil {
		return m, nil, nil
	}
	merge(m, showBucket(x.Bucket))
	own := x.ProjectID != nil || project == 0 && x.GroupID != nil && *x.GroupID == groups[len(groups)-1]
	if m["own"] = own; !own {
		m["inherited_from"] = x.FullPath
	} else if x.Bucket != nil {
		m["access_key"] = x.Bucket.AccessKey
	}
	return m, x, nil
}

func (s *API) projectScionStorage(ctx context.Context, p *core.Project) (M, error) {
	m, want, err := s.scionStorage(ctx, p.ID, p.TraversalIDs)
	if err != nil {
		return nil, err
	}
	m["current"], m["status"], m["error"] = nil, "none", nil
	if p.Scion {
		use, err := s.Changesets.UsageOf(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		if use != nil {
			now := M{"type": onDisk}
			if use.BucketID != nil {
				b, err := s.Changesets.BucketByID(ctx, *use.BucketID)
				if err != nil {
					return nil, err
				}
				now = showBucket(b)
			}
			merge(now, M{"packs": use.Packs, "packs_size": use.PackBytes, "journal_rows": use.Rows, "journal_size": use.RowsBytes})
			m["current"] = now
		}
		var wanted *int64
		if want != nil {
			wanted = want.BucketID
		}
		if m["settled"], err = s.Changesets.Settled(ctx, p.ID, wanted); err != nil {
			return nil, err
		}
	}
	c, err := s.Conversion(ctx, p.ID)
	if err == nil && c != nil && c.Target == core.ScionStorage {
		m["status"], m["error"] = c.Status, c.Error
	}
	return m, err
}

// readBucket reads the settings of a request. old is the bucket they replace: its secret may stay.
func (s *API) readBucket(ctx context.Context, in httpx.Params, old *scionserver.Bucket) (*scionserver.Bucket, error) {
	switch in.Str("type") {
	case onDisk:
		return nil, nil
	case onS3:
	default:
		return nil, httpx.Invalid("type: disk or s3")
	}
	b := &scionserver.Bucket{Endpoint: bucketEndpoint(in), Region: first(strings.TrimSpace(in.Str("region")), "us-east-1"),
		Bucket: bucketPath(in, "bucket"), Folder: bucketPath(in, "folder"),
		PathStyle: first(in.Str("path_style"), "auto"), AccessKey: strings.TrimSpace(in.Str("access_key"))}
	if b.Bucket == "" || strings.Contains(b.Bucket, "/") {
		return nil, httpx.Invalid("bucket: the name of a bucket")
	}
	if strings.Contains("/"+b.Folder+"/", "/../") {
		return nil, httpx.Invalid("folder: a folder of the bucket")
	}
	if b.PathStyle != "auto" && b.PathStyle != "true" && b.PathStyle != "false" {
		return nil, httpx.Invalid("path_style: auto, true or false")
	}
	if b.AccessKey == "" {
		return nil, httpx.Missing("access_key")
	}
	if secret := in.Str("secret_key"); secret != "" {
		b.SecretKey = s.Box.EncryptToken(secret)
	} else if old != nil && old.AccessKey == b.AccessKey && old.Endpoint == b.Endpoint { // never sent to another address
		b.SecretKey = old.SecretKey
	} else {
		return nil, httpx.Missing("secret_key")
	}
	err := s.Changesets.CheckBucket(ctx, b)
	var refused core.InputError
	if errors.As(err, &refused) {
		err = httpx.Invalid(refused.Error())
	}
	return b, err
}

// sameBucket tells whether a request only changes how to reach the bucket, such as its key: nothing moves.
func sameBucket(in httpx.Params, old *scionserver.Bucket) bool {
	return old != nil && in.Str("type") == onS3 && !newBucket(in) && old.Endpoint == bucketEndpoint(in) && old.Bucket == bucketPath(in, "bucket") && old.Folder == bucketPath(in, "folder")
}

func bucketEndpoint(in httpx.Params) string {
	return strings.TrimRight(first(strings.TrimSpace(in.Str("endpoint")), "https://s3.amazonaws.com"), "/")
}

func bucketPath(in httpx.Params, name string) string {
	return strings.Trim(strings.TrimSpace(in.Str(name)), "/")
}

// firstStorage is the storage which was asked for a new scion project, nil when it follows its groups.
// As in the settings, it takes an owner to choose it.
func (s *API) firstStorage(ctx context.Context, u *core.User, n *core.Namespace, in httpx.Params) (func(context.Context, int64) error, error) {
	if n.Type == "Group" && !u.Admin {
		if level, err := s.GroupAccess(ctx, u, n.ID); err != nil {
			return nil, err
		} else if level < core.Owner {
			return nil, httpx.Forbidden("scion_storage: only an owner of the group can choose the storage of a project")
		}
	}
	if newBucket(in) { // once the project exists: its path may be taken
		by, err := s.mustInfrastructure(ctx)
		if err != nil {
			return nil, err
		}
		if existingID(in) != "" {
			err = mayImport(u)
		} else {
			err = said(by.check(orderOf(in, n.Path)))
		}
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, project int64) error {
			p, err := s.ProjectByID(ctx, project)
			if err != nil {
				return err
			}
			b, err := s.bucketFrom(ctx, u, by, in, p.Path)
			if err != nil {
				return err
			}
			return s.Changesets.SetStorage(ctx, u, nil, &project, b)
		}, nil
	}
	b, err := s.readBucket(ctx, in, nil)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, project int64) error {
		return s.Changesets.SetStorage(ctx, u, nil, &project, b)
	}, nil
}

// setScionStorage writes the setting, then moves what has to, unless still.
func (s *API) setScionStorage(c *C, u *core.User, group, project *int64, path string, old *scionserver.Storage, own, still bool) (moving int, err error) {
	var b *scionserver.Bucket
	if newBucket(c.P) {
		by, err := s.mustInfrastructure(c.R.Context())
		if err != nil {
			return 0, err
		}
		untilTheEnd(c)
		if b, err = s.bucketFrom(c.R.Context(), u, by, c.P, path); err != nil {
			return 0, err
		}
	} else {
		var now *scionserver.Bucket
		if own && old != nil {
			now = old.Bucket
		}
		if b, err = s.readBucket(c.R.Context(), c.P, now); err != nil {
			return 0, err
		}
	}
	if b != nil {
		if at, err := url.Parse(b.Endpoint); err == nil {
			core.TrailOf(c.R.Context()).Target += " → " + at.Host + "/" + b.Bucket
		}
	}
	ctx := c.R.Context()
	if err := s.Changesets.SetStorage(ctx, u, group, project, b); err != nil {
		return 0, err
	}
	if still {
		return 0, nil
	}
	return s.Changesets.MoveAll(ctx, u, group, project)
}

// ScionStorageRoutes adds where the scion repositories are kept.
func (s *API) ScionStorageRoutes() {
	const tag = "Projects"
	const groups = "Groups"
	show := func(c *C, p *Project, status int, moving int) error {
		fresh, err := s.ProjectByID(c.R.Context(), p.ID)
		if err != nil || fresh == nil {
			return err
		}
		m, err := s.projectScionStorage(c.R.Context(), fresh)
		if err != nil {
			return err
		}
		m["moving"] = moving
		return c.JSON(status, m)
	}
	busy := func(c *C, p *Project) error {
		if p.Archived {
			return httpx.Invalid("The project is archived: it's read-only")
		}
		if s.Writable(c.R.Context(), p.ID) == core.ErrConverting {
			return httpx.Conflict("The repository is already being converted or moved")
		}
		return nil
	}
	s.Add("GET", "/projects/:id/scion_storage", tag, "Where the scion repository of the project is, and where its settings or the ones of its groups want it", "", "ScionStorage", s.project(Own, func(c *C, p *Project) error {
		return show(c, p, 200, 0)
	}))
	s.Add("PUT", "/projects/:id/scion_storage", tag, "Choose where the scion repository of the project is kept. It moves there in the background, and is read-only meanwhile", bucketBody, "ScionStorage", s.project(Own, func(c *C, p *Project) error {
		m, old, err := s.scionStorage(c.R.Context(), p.ID, p.TraversalIDs)
		if err != nil {
			return err
		}
		// The key of the bucket can always be replaced, or a move whose key has expired would never end.
		own := m["own"] == true
		err = busy(c, p)
		if err != nil && (!own || old == nil || !sameBucket(c.P, old.Bucket)) {
			return err
		}
		n, err := s.setScionStorage(c, p.User, nil, &p.ID, p.Path, old, own, err != nil)
		if err != nil {
			return err
		}
		return show(c, p, 200, n)
	}))
	s.Add("DELETE", "/projects/:id/scion_storage", tag, "Follow the settings of the groups of the project again, for its scion repository", "", "ScionStorage", s.project(Own, func(c *C, p *Project) error {
		if err := busy(c, p); err != nil {
			return err
		}
		if err := s.Changesets.DropStorage(c.R.Context(), nil, &p.ID); err != nil {
			return err
		}
		n, err := s.Changesets.MoveAll(c.R.Context(), p.User, nil, &p.ID)
		if err != nil {
			return err
		}
		return show(c, p, 200, n)
	}))
	s.Add("POST", "/projects/:id/scion_storage/move", tag, "Move the scion repository of the project where its settings want it, after a failure or a transfer", "", "ScionStorage", s.project(Own, func(c *C, p *Project) error {
		if err := busy(c, p); err != nil {
			return err
		}
		n, err := s.Changesets.MoveAll(c.R.Context(), p.User, nil, &p.ID)
		if err != nil {
			return err
		}
		return show(c, p, 202, n)
	}))
	const renewed = "Have the infrastructure provider replace the key of the bucket, and keep the new one. The former stops working at once. The bucket must be one of this provider"
	s.Add("POST", "/projects/:id/scion_storage/key", tag, renewed, "", "ScionStorage", s.project(Own, func(c *C, p *Project) error {
		m, x, err := s.scionStorage(c.R.Context(), p.ID, p.TraversalIDs)
		if err != nil {
			return err
		}
		if err := s.renewKey(c, x, m["own"] == true); err != nil {
			return err
		}
		return show(c, p, 200, 0)
	}))
	group := func(c *C, g *Group, moving int) error {
		m, _, err := s.scionStorage(c.R.Context(), 0, g.TraversalIDs)
		if err != nil {
			return err
		}
		m["moving"] = moving
		return c.OK(m)
	}
	s.Add("GET", "/groups/:id/scion_storage", groups, "Where the scion repositories of the group are kept", "", "ScionStorage", s.group(core.Owner, func(c *C, g *Group) error { return group(c, g, 0) }))
	s.Add("PUT", "/groups/:id/scion_storage", groups, "Choose where the scion repositories of the group are kept. The projects and the subgroups without a setting of their own follow it, and move in the background", bucketBody, "ScionStorage", s.group(core.Owner, func(c *C, g *Group) error {
		m, old, err := s.scionStorage(c.R.Context(), 0, g.TraversalIDs)
		if err != nil {
			return err
		}
		n, err := s.setScionStorage(c, g.User, &g.ID, nil, g.Path, old, m["own"] == true, false)
		if err != nil {
			return err
		}
		return group(c, g, n)
	}))
	s.Add("POST", "/groups/:id/scion_storage/key", groups, renewed, "", "ScionStorage", s.group(core.Owner, func(c *C, g *Group) error {
		m, x, err := s.scionStorage(c.R.Context(), 0, g.TraversalIDs)
		if err != nil {
			return err
		}
		if err := s.renewKey(c, x, m["own"] == true); err != nil {
			return err
		}
		return group(c, g, 0)
	}))
	s.Add("DELETE", "/groups/:id/scion_storage", groups, "Follow the settings of the parent group again, for the scion repositories", "", "ScionStorage", s.group(core.Owner, func(c *C, g *Group) error {
		if err := s.Changesets.DropStorage(c.R.Context(), &g.ID, nil); err != nil {
			return err
		}
		n, err := s.Changesets.MoveAll(c.R.Context(), g.User, &g.ID, nil)
		if err != nil {
			return err
		}
		return group(c, g, n)
	}))
}

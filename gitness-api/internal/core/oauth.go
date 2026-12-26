package core

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
)

// OAuthTokenTTL is the life of an access token of an application, as in GitLab.
const OAuthTokenTTL = 2 * time.Hour

// OAuthApp is an application which signs its users in with their gitness account.
type OAuthApp struct {
	ID                    int64
	Name, UID, Secret     string
	RedirectURI, Scopes   string
	OwnerID               *int64
	OwnerType             *string // User, Namespace (a group), or nil for the ones of the instance
	Trusted, Confidential bool
	CreatedAt             *time.Time
}

const oauthAppColumns = `id, name, uid, secret, redirect_uri, scopes, owner_id, owner_type, trusted, confidential, created_at`

// OAuthApps lists applications.
func (a *App) OAuthApps(ctx context.Context, w *Where) ([]OAuthApp, error) {
	return Rows[OAuthApp](ctx, a.Pool, `SELECT `+oauthAppColumns+` FROM oauth_applications WHERE `+w.SQL()+` ORDER BY id DESC`, w.Args...)
}

// OAuthAppByUID finds the application of a client_id.
func (a *App) OAuthAppByUID(ctx context.Context, uid string) (*OAuthApp, error) {
	return Row[OAuthApp](ctx, a.Pool, `SELECT `+oauthAppColumns+` FROM oauth_applications WHERE uid = $1`, uid)
}

// OAuthDigest is how GitLab stores the codes, the tokens and the secrets of the applications: they
// go on working after a migration.
func OAuthDigest(v string) string {
	sum := sha512.Sum512([]byte(v))
	return hex.EncodeToString(sum[:])
}

// OAuthToken is a token given to an application.
type OAuthToken struct {
	ID              int64
	ResourceOwnerID *int64
	ApplicationID   *int64
	ExpiresIn       int
	Scopes          string
	CreatedAt       time.Time
}

// End is when the token stops.
func (t *OAuthToken) End() time.Time {
	return t.CreatedAt.Add(time.Duration(t.ExpiresIn) * time.Second)
}

const oauthTokenColumns = `id, resource_owner_id, application_id, coalesce(expires_in, 0) AS expires_in, coalesce(scopes, '') AS scopes, created_at`

// OAuthTokenByValue finds a valid token of an application.
func (a *App) OAuthTokenByValue(ctx context.Context, value string) (*OAuthToken, error) {
	return Row[OAuthToken](ctx, a.Pool, `SELECT `+oauthTokenColumns+` FROM oauth_access_tokens
		WHERE token = $1 AND revoked_at IS NULL AND created_at + make_interval(secs => expires_in) > now() AT TIME ZONE 'UTC'`, OAuthDigest(value))
}

// NewOAuthToken gives an application a token, and the one which renews it.
func NewOAuthToken(ctx context.Context, q db.Q, app, user int64, scopes string) (t *OAuthToken, access, refresh string, err error) {
	access, refresh = crypt.RandomToken("", 64), crypt.RandomToken("", 64)
	t, err = Row[OAuthToken](ctx, q, `INSERT INTO oauth_access_tokens (application_id, resource_owner_id, token, refresh_token, expires_in, scopes, created_at, organization_id)
		SELECT $1, id, $3, $4, $5, $6, now() AT TIME ZONE 'UTC', organization_id FROM users WHERE id = $2 RETURNING `+oauthTokenColumns,
		app, user, OAuthDigest(access), OAuthDigest(refresh), int(OAuthTokenTTL.Seconds()), scopes)
	return t, access, refresh, err
}

// RevokeOAuth takes back everything an application got from a user.
func (a *App) RevokeOAuth(ctx context.Context, app, user int64) (int64, error) {
	var n int64
	err := a.Tx(ctx, func(tx pgx.Tx) error {
		for _, table := range []string{"oauth_access_grants", "oauth_access_tokens"} {
			tag, err := tx.Exec(ctx, `UPDATE `+table+` SET revoked_at = now() AT TIME ZONE 'UTC' WHERE application_id = $1 AND resource_owner_id = $2 AND revoked_at IS NULL`, app, user)
			if err != nil {
				return err
			}
			n += tag.RowsAffected()
		}
		return nil
	})
	return n, err
}

// asToken gives the scopes of a token of an application to the API.
func (t *OAuthToken) asToken() *Token {
	yaml := ""
	for _, s := range strings.Fields(t.Scopes) {
		yaml += "- " + s + "\n"
	}
	end := t.End()
	return &Token{UserID: Deref(t.ResourceOwnerID), Name: "oauth", Scopes: yaml, EndsAt: &end, CreatedAt: &t.CreatedAt, OAuth: true}
}

// EmailProved reports that a user showed that their address is theirs: an application may trust it.
func (a *App) EmailProved(ctx context.Context, u *User) (bool, error) {
	if u.ConfirmedAt == nil {
		return false, nil
	}
	return One[bool](ctx, a.Pool, `SELECT NOT EXISTS (SELECT 1 FROM gitness_unverified_emails WHERE user_id = $1)`, u.ID)
}

// GroupsOf are the paths of the groups of a user: the ones they were added to, by role, and all the
// ones it opens, with their subgroups.
type GroupsOf struct {
	All, Direct                  []string
	Owner, Maintainer, Developer []string
}

// UserGroups reads them for the applications, which give rights from them.
func (a *App) UserGroups(ctx context.Context, userID int64) (*GroupsOf, error) {
	type row struct {
		Path   string
		Level  int // 0: from a group above only
		Direct bool
	}
	list, err := Rows[row](ctx, a.Pool, `WITH mine AS (
			SELECT m.source_id AS id, max(m.access_level) AS level FROM members m
			WHERE m.type = 'GroupMember' AND m.source_type = 'Namespace' AND m.user_id = $1 AND m.requested_at IS NULL AND m.access_level >= 10
				AND (m.expires_at IS NULL OR m.expires_at > current_date) GROUP BY m.source_id)
		SELECT r.path, coalesce(o.level, 0)::int AS level, o.id IS NOT NULL AS direct
		FROM namespaces n JOIN routes r ON r.source_type = 'Namespace' AND r.source_id = n.id LEFT JOIN mine o ON o.id = n.id
		WHERE n.type = 'Group' AND n.traversal_ids && ARRAY(SELECT id FROM mine)::bigint[] ORDER BY r.path`, userID)
	if err != nil {
		return nil, err
	}
	g := &GroupsOf{All: []string{}, Direct: []string{}}
	for _, x := range list {
		g.All = append(g.All, x.Path)
		if x.Direct {
			g.Direct = append(g.Direct, x.Path)
		}
		switch x.Level {
		case Owner:
			g.Owner = append(g.Owner, x.Path)
		case Maintainer:
			g.Maintainer = append(g.Maintainer, x.Path)
		case Developer:
			g.Developer = append(g.Developer, x.Path)
		}
	}
	return g, nil
}

// ScopesWithin reports that every scope of a list is in another.
func ScopesWithin(asked, given string) bool {
	all := strings.Fields(given)
	return !slices.ContainsFunc(strings.Fields(asked), func(s string) bool { return !slices.Contains(all, s) })
}

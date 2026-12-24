package api

import (
	"context"
	"log/slog"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
)

// runnersToken is the registration token of a project or of a group (table "namespaces"), made at its first
// reading as in GitLab. It's nil when the instance doesn't accept these tokens anymore.
func (s *API) runnersToken(ctx context.Context, table string, id int64) any {
	type row struct {
		Allowed          bool
		Encrypted, Plain *string
	}
	read := `SELECT coalesce((SELECT allow_runner_registration_token FROM application_settings ORDER BY id DESC LIMIT 1), true) AS allowed,
		nullif(runners_token_encrypted, '') AS encrypted, nullif(runners_token, '') AS plain FROM ` + table + ` WHERE id = $1`
	r, err := core.Row[row](ctx, s.Pool, read, id)
	if err == nil && r != nil && r.Allowed && r.Encrypted == nil && r.Plain == nil {
		if _, err = s.Pool.Exec(ctx, `UPDATE `+table+` SET runners_token_encrypted = $1 WHERE id = $2 AND nullif(runners_token_encrypted, '') IS NULL AND nullif(runners_token, '') IS NULL`,
			s.Box.EncryptToken(crypt.RandomToken("GR1348941", 20)), id); err == nil {
			r, err = core.Row[row](ctx, s.Pool, read, id) // another request may have made it first
		}
	}
	if err != nil {
		slog.Error("the registration token of the runners isn't read", "table", table, "id", id, "error", err)
		return nil
	}
	switch {
	case r == nil || !r.Allowed:
		return nil
	case r.Encrypted == nil:
		return core.Deref(r.Plain)
	}
	token, err := s.Box.DecryptToken(*r.Encrypted)
	if err != nil {
		slog.Error("the registration token of the runners can't be decrypted: GITNESS_DB_KEY_BASE isn't the key it was saved with", "table", table, "id", id)
		return nil
	}
	return token
}

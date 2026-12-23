package core

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/crypt"
	"gitness-api/internal/totp"
)

// MFA is an authenticator app of a user.
type MFA struct {
	ID              int64
	UserID          int64
	Name            string
	SecretEncrypted string
	RecoveryHashes  []string
	LastStep        int64
	ConfirmedAt     *time.Time
	CreatedAt       time.Time
}

// The refusals of a second factor.
var (
	ErrCode        = errors.New("invalid code")
	ErrTooManyCode = errors.New("too many wrong codes, wait a quarter of an hour")
	// ErrMFAReset is GitLab's own second factor, which can't be verified without its key.
	ErrMFAReset = errors.New("this second factor was registered in GitLab and can't be verified here: ask an administrator to reset it")
)

const maxCodes = 10

// MFAs lists the authenticator apps of a user.
func (a *App) MFAs(ctx context.Context, userID int64) ([]MFA, error) {
	return Rows[MFA](ctx, a.Pool, `SELECT * FROM gitness_mfa WHERE user_id = $1 ORDER BY id`, userID)
}

// NewMFA registers an authenticator app, used once it's confirmed by a first code.
func (a *App) NewMFA(ctx context.Context, userID int64, name string) (id int64, secret string, err error) {
	secret = totp.NewSecret()
	err = a.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM gitness_mfa WHERE user_id = $1 AND confirmed_at IS NULL`, userID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO gitness_mfa (user_id, name, secret_encrypted) VALUES ($1, $2, $3) RETURNING id`, userID, name, a.Box.EncryptToken(secret)).Scan(&id)
	})
	return id, secret, err
}

// countCode limits the attempts. It counts before the check, so parallel ones don't help.
func (a *App) countCode(ctx context.Context, userID int64) error {
	n, err := One[int](ctx, a.Pool, `INSERT INTO gitness_mfa_failures (user_id, failures) VALUES ($1, 1) ON CONFLICT (user_id) DO UPDATE SET
		failures = CASE WHEN gitness_mfa_failures.since < now() - interval '15 minutes' THEN 1 ELSE gitness_mfa_failures.failures + 1 END,
		since = CASE WHEN gitness_mfa_failures.since < now() - interval '15 minutes' THEN now() ELSE gitness_mfa_failures.since END RETURNING failures`, userID)
	if err == nil && n > maxCodes {
		return ErrTooManyCode
	}
	return err
}

func (a *App) forgetCodes(ctx context.Context, userID int64) error {
	_, err := a.Pool.Exec(ctx, `DELETE FROM gitness_mfa_failures WHERE user_id = $1`, userID)
	return err
}

// useCode checks a code of an app and burns it.
func (a *App) useCode(ctx context.Context, m *MFA, code string) (bool, error) {
	secret, err := a.Box.DecryptToken(m.SecretEncrypted)
	if err != nil {
		return false, err
	}
	step := totp.Verify(secret, code, m.LastStep, time.Now())
	if step == 0 {
		return false, nil
	}
	tag, err := a.Pool.Exec(ctx, `UPDATE gitness_mfa SET last_step = $2, confirmed_at = coalesce(confirmed_at, now()) WHERE id = $1 AND last_step < $2`, m.ID, step)
	return err == nil && tag.RowsAffected() == 1, err
}

// ConfirmMFA ends a registration. The recovery codes are given when the user has none left.
func (a *App) ConfirmMFA(ctx context.Context, m *MFA, code string) (recovery []string, err error) {
	if err := a.countCode(ctx, m.UserID); err != nil {
		return nil, err
	}
	if ok, err := a.useCode(ctx, m, code); err != nil || !ok {
		return nil, errors.Join(err, pick(err == nil, ErrCode))
	}
	if err := a.forgetCodes(ctx, m.UserID); err != nil {
		return nil, err
	}
	codes, hashes := totp.NewRecoveryCodes()
	tag, err := a.Pool.Exec(ctx, `UPDATE gitness_mfa SET recovery_hashes = $2 WHERE id = $1
		AND NOT EXISTS (SELECT 1 FROM gitness_mfa o WHERE o.user_id = $3 AND o.recovery_hashes <> '{}')`, m.ID, hashes, m.UserID)
	if err != nil || tag.RowsAffected() == 0 {
		return nil, err
	}
	return codes, nil
}

// DeleteMFA removes an authenticator app. Its recovery codes go to another one, if any.
func (a *App) DeleteMFA(ctx context.Context, userID, id int64) (bool, error) {
	found := false
	err := a.Tx(ctx, func(tx pgx.Tx) error {
		var hashes []string
		if err := tx.QueryRow(ctx, `DELETE FROM gitness_mfa WHERE id = $1 AND user_id = $2 RETURNING recovery_hashes`, id, userID).Scan(&hashes); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		found = true
		_, err := tx.Exec(ctx, `UPDATE gitness_mfa SET recovery_hashes = recovery_hashes || $2 WHERE id =
			(SELECT min(id) FROM gitness_mfa WHERE user_id = $1 AND confirmed_at IS NOT NULL)`, userID, hashes)
		return err
	})
	return found, err
}

// ResetMFA removes every second factor of an account, GitLab's included.
func (a *App) ResetMFA(ctx context.Context, userID int64) error {
	return a.Tx(ctx, func(tx pgx.Tx) error {
		for _, sql := range []string{
			`DELETE FROM gitness_mfa WHERE user_id = $1`,
			`DELETE FROM gitness_mfa_failures WHERE user_id = $1`,
			`DELETE FROM webauthn_registrations WHERE user_id = $1`,
			`UPDATE users SET otp_required_for_login = false, encrypted_otp_secret = NULL, encrypted_otp_secret_iv = NULL, encrypted_otp_secret_salt = NULL,
				otp_secret = NULL, otp_backup_codes = NULL, otp_grace_period_started_at = NULL, consumed_timestep = NULL, updated_at = now() WHERE id = $1`,
		} {
			if _, err := tx.Exec(ctx, sql, userID); err != nil {
				return err
			}
		}
		return nil
	})
}

// CheckMFA verifies the second factor of a sign-in: a code of an app or a recovery code, of
// gitness or of GitLab. Each one works once.
func (a *App) CheckMFA(ctx context.Context, userID int64, code string) error {
	if err := a.countCode(ctx, userID); err != nil {
		return err
	}
	ok, verifiable, err := a.checkOwn(ctx, userID, code)
	if err != nil {
		return err
	}
	if !ok {
		var gitlab bool
		if ok, gitlab, err = a.checkGitLab(ctx, userID, code); err != nil {
			return err
		}
		verifiable = verifiable || gitlab
	}
	switch {
	case ok:
		return a.forgetCodes(ctx, userID)
	case !verifiable:
		return ErrMFAReset
	}
	return ErrCode
}

func (a *App) checkOwn(ctx context.Context, userID int64, code string) (ok, any bool, err error) {
	list, err := a.MFAs(ctx, userID)
	if err != nil {
		return false, false, err
	}
	for i := range list {
		if list[i].ConfirmedAt == nil {
			continue
		}
		any = true
		if ok, err := a.useCode(ctx, &list[i], code); err != nil || ok {
			return ok, true, err
		}
	}
	tag, err := a.Pool.Exec(ctx, `UPDATE gitness_mfa SET recovery_hashes = array_remove(recovery_hashes, $2)
		WHERE user_id = $1 AND confirmed_at IS NOT NULL AND $2 = ANY (recovery_hashes)`, userID, totp.HashRecovery(code))
	return err == nil && tag.RowsAffected() > 0, any, err
}

// checkGitLab verifies the second factor registered in GitLab. Its secret needs GitLab's
// otp_key_base, its recovery codes are only hashed.
func (a *App) checkGitLab(ctx context.Context, userID int64, code string) (ok, verifiable bool, err error) {
	type row struct {
		Secret, IV, Salt, Backup string
		Step                     int64
	}
	r, err := Row[row](ctx, a.Pool, `SELECT coalesce(encrypted_otp_secret, '') secret, coalesce(encrypted_otp_secret_iv, '') iv, coalesce(encrypted_otp_secret_salt, '') salt,
		coalesce(otp_backup_codes, '') backup, coalesce(consumed_timestep, 0)::bigint step FROM users WHERE id = $1 AND otp_required_for_login`, userID)
	if err != nil || r == nil {
		return false, false, err
	}
	if r.Secret != "" && len(a.Cfg.OTPKeyBase) >= 32 {
		secret, err := crypt.New(a.Cfg.OTPKeyBase).OpenSalted(r.Secret, r.IV, r.Salt)
		if err != nil {
			slog.Warn("a GitLab second factor can't be read: check GITNESS_OTP_KEY_BASE", "user_id", userID)
		} else {
			verifiable = true
			if step := totp.Verify(secret, code, r.Step, time.Now()); step != 0 {
				tag, err := a.Pool.Exec(ctx, `UPDATE users SET consumed_timestep = $2 WHERE id = $1 AND coalesce(consumed_timestep, 0) < $2`, userID, step)
				return err == nil && tag.RowsAffected() == 1, true, err
			}
		}
	}
	var hashes []string
	if json.Unmarshal([]byte(r.Backup), &hashes) != nil {
		return false, verifiable, nil
	}
	code = strings.TrimSpace(code)
	for i, h := range hashes {
		if !crypt.CheckPassword(h, code) {
			continue
		}
		left, _ := json.Marshal(append(hashes[:i:i], hashes[i+1:]...))
		tag, err := a.Pool.Exec(ctx, `UPDATE users SET otp_backup_codes = $2 WHERE id = $1 AND otp_backup_codes = $3`, userID, string(left), r.Backup)
		return err == nil && tag.RowsAffected() == 1, true, err
	}
	return false, verifiable, nil
}

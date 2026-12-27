package scionserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/zeebo/blake3"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/scion"
)

const sessionTTL = 12 * time.Hour

// key signs the tokens. It comes from the key of the instance, so that every copy of gitness has it.
func (s *Store) key() ed25519.PrivateKey {
	h := hmac.New(sha256.New, []byte(s.Box.Base()))
	_, _ = h.Write([]byte("gitness-scion-token-v1"))
	return ed25519.NewKeyFromSeed(h.Sum(nil))
}

func keyID(pub ed25519.PublicKey) string {
	sum := blake3.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

// sign makes a PASETO v4.public token, the one the protocol asks for.
func (s *Store) sign(subject string, from, to time.Time) string {
	const header = "v4.public."
	key := s.key()
	payload, _ := json.Marshal(struct {
		Sub string `json:"sub"`
		Iat string `json:"iat"`
		Exp string `json:"exp"`
	}{subject, from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339)})
	footer := []byte(`{"kid":"` + keyID(key.Public().(ed25519.PublicKey)) + `"}`)
	parts := [][]byte{[]byte(header), payload, footer, nil}
	signed := binary.LittleEndian.AppendUint64(nil, uint64(len(parts)))
	for _, p := range parts {
		signed = append(binary.LittleEndian.AppendUint64(signed, uint64(len(p))), p...)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	return header + b64(append(bytes.Clone(payload), ed25519.Sign(key, signed)...)) + "." + b64(footer)
}

// Session is a signed-in scion client: it works on one project.
type Session struct {
	Token   string
	By      By
	Project *core.Project
	Level   int
	// Write is false when the credentials can only read.
	Write   bool
	Expires time.Time
	// With is the name of the access token which signed it in.
	With string
}

// errLogin says the same for a project which doesn't exist and for wrong credentials.
var errLogin = scion.Errorf(scion.Unauthenticated, "the project or the token is wrong: sign in with the path of the project (group/project) and an access token which has the scope api, read_repository or write_repository")

// NewSession signs a client in, for the caller who proved who they are.
func (s *Store) NewSession(ctx context.Context, x *core.Auth, project string) (*Session, error) {
	if x == nil || x.User == nil || x.Deploy != nil || x.Token != nil && x.Token.OAuth {
		return nil, errLogin
	}
	p, level, err := s.Access(ctx, x, project, false)
	if err != nil || !p.Scion {
		if err == nil {
			err = scion.Errorf(scion.NotFound, "%s isn't a scion project: use git", p.FullPath)
		}
		return nil, err
	}
	out := &Session{By: ByUser(x.User), Project: p, Level: level, Expires: time.Now().Add(sessionTTL).Truncate(time.Second)}
	_, _, err = s.Access(ctx, x, project, true)
	out.Write = err == nil
	// Two sessions of the same second would have the same token: each has its own beginning.
	var token, job *int64
	if x.Token != nil {
		token = &x.Token.ID
	}
	if x.Job != nil {
		job = &x.Job.ID
	}
	for back := range 3600 {
		out.Token = s.sign(out.By.Name, time.Now().Add(-time.Duration(back)*time.Second), out.Expires)
		tag, err := s.Pool.Exec(ctx, `INSERT INTO gitness_scion_sessions (token_sha256, project_id, user_id, access_token_id, job_id, read_only, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT DO NOTHING`, crypt.SHA256Hex(out.Token), p.ID, x.User.ID, token, job, !out.Write, out.Expires)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() > 0 {
			return out, nil
		}
	}
	return nil, scion.Errorf(scion.Unavailable, "too many sign-ins at once")
}

var errSession = scion.Errorf(scion.Unauthenticated, "the session is over: sign in again")

// session reads a token, with the rights its owner has now.
func (s *Store) session(ctx context.Context, token string) (*Session, error) {
	type row struct {
		ProjectID, UserID    int64
		AccessTokenID, JobID *int64
		ReadOnly             bool
		ExpiresAt            time.Time
	}
	w, err := core.Row[row](ctx, s.Pool, `SELECT project_id, user_id, access_token_id, job_id, read_only, expires_at FROM gitness_scion_sessions WHERE token_sha256 = $1 AND expires_at > now()`, crypt.SHA256Hex(token))
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, errSession
	}
	x := &core.Auth{}
	if x.User, err = s.UserByID(ctx, w.UserID); err != nil {
		return nil, err
	}
	if x.User == nil || !x.User.Active() {
		return nil, errSession
	}
	if w.AccessTokenID != nil {
		if x.Token, err = s.TokenByID(ctx, *w.AccessTokenID); err != nil {
			return nil, err
		}
		if x.Token == nil {
			return nil, errSession
		}
		x.Scopes = x.Token.ScopeList()
	}
	if w.JobID != nil {
		if x.Job, err = s.JobByID(ctx, *w.JobID); err != nil {
			return nil, err
		}
		if x.Job == nil {
			return nil, errSession
		}
	}
	id := strconv.FormatInt(w.ProjectID, 10)
	p, level, err := s.Access(ctx, x, id, false)
	if err != nil {
		return nil, notFound(err)
	}
	out := &Session{Token: token, By: ByUser(x.User), Project: p, Level: level, Expires: w.ExpiresAt}
	if x.Token != nil {
		out.With = x.Token.Name
	}
	if !w.ReadOnly {
		_, _, err := s.Access(ctx, x, id, true)
		out.Write = err == nil
	}
	return out, nil
}

func notFound(err error) error {
	if errors.Is(err, errNoProject) {
		return errSession
	}
	return err
}

// Login signs a client in from what it sent: the path of the project with an access token (or the
// token of a job), or what the approval in the browser gave.
func (s *Store) Login(ctx context.Context, project, secret string) (*Session, error) {
	x, err := s.GitLogin(ctx, "oauth2", secret)
	if err != nil {
		return nil, err
	}
	out, err := s.NewSession(ctx, x, project)
	if errors.Is(err, errNoProject) {
		return nil, errLogin
	}
	return out, err
}

const devicePrefix = "scion-"

func splitDevice(token string) (project, secret string) {
	rest, _ := strings.CutPrefix(token, devicePrefix)
	project, secret, _ = strings.Cut(rest, "-")
	return project, secret
}

// CleanSessions deletes what is over.
func (s *Store) CleanSessions(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM gitness_scion_sessions WHERE expires_at < now()`)
	_, err2 := s.Pool.Exec(ctx, `DELETE FROM gitness_scion_devices WHERE expires_at < now()`)
	return errors.Join(err, err2)
}

const deviceTTL = 10 * time.Minute

// Device is a sign-in which waits in the browser.
type Device struct {
	Code, UserCode string
	Expires        time.Duration
}

// NewDevice starts a sign-in.
func (s *Store) NewDevice(ctx context.Context) (*Device, error) {
	const letters = "BCDFGHJKLMNPQRSTVWXZ"
	d := &Device{Code: crypt.RandomToken("", 32), Expires: deviceTTL}
	for i, b := range sha256.Sum256([]byte(d.Code)) {
		if i == 8 {
			break
		}
		if i == 4 {
			d.UserCode += "-"
		}
		d.UserCode += string(letters[int(b)%len(letters)])
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO gitness_scion_devices (device_sha256, user_code, expires_at) VALUES ($1, $2, $3)`, crypt.SHA256Hex(d.Code), d.UserCode, time.Now().Add(deviceTTL))
	return d, err
}

// AnswerDevice is the choice of the user in the browser. It's false when the code isn't known.
func (s *Store) AnswerDevice(ctx context.Context, u *core.User, userCode string, p *core.Project) (bool, error) {
	var project *int64
	if p != nil {
		project = &p.ID
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE gitness_scion_devices SET user_id = $2, project_id = $3, refused = $4 WHERE user_code = $1 AND user_id IS NULL AND expires_at > now()`,
		strings.ToUpper(strings.TrimSpace(userCode)), u.ID, project, p == nil)
	return tag.RowsAffected() > 0, err
}

// PollDevice gives the token of an approved sign-in, once. The error is the one of the OAuth device flow.
func (s *Store) PollDevice(ctx context.Context, code string) (token, problem string, err error) {
	type row struct {
		UserID, ProjectID *int64
		Refused, Over     bool
	}
	sum := crypt.SHA256Hex(code)
	w, err := core.Row[row](ctx, s.Pool, `SELECT user_id, project_id, refused, expires_at < now() AS over FROM gitness_scion_devices WHERE device_sha256 = $1`, sum)
	switch {
	case err != nil:
		return "", "", err
	case w == nil || w.Over:
		return "", "expired_token", nil
	case w.UserID == nil:
		return "", "authorization_pending", nil
	}
	tag, err := s.Pool.Exec(ctx, `DELETE FROM gitness_scion_devices WHERE device_sha256 = $1`, sum)
	switch {
	case err != nil:
		return "", "", err
	case tag.RowsAffected() == 0:
		return "", "expired_token", nil
	case w.Refused || w.ProjectID == nil:
		return "", "access_denied", nil
	}
	p, err := s.ProjectByID(ctx, *w.ProjectID)
	if err != nil {
		return "", "", err
	}
	if p == nil {
		return "", "access_denied", nil
	}
	end := time.Now().AddDate(0, 0, 90)
	_, value, err := s.CreateToken(ctx, *w.UserID, "scion ("+p.FullPath+")", "Made by scion login", []string{"read_repository", "write_repository"}, &end, nil)
	return devicePrefix + strconv.FormatInt(p.ID, 10) + "-" + value, "", err
}

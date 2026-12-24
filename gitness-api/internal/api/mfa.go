package api

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/skip2/go-qrcode"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/totp"
)

// webSession asks for the interface's own session: neither a token nor sudo.
func (s *API) webSession(h func(c *C, u *core.User) error) httpx.Handler {
	return s.signedIn(func(c *C, u *core.User) error {
		if x := core.AuthOf(c); x.Session == nil || x.Session.UserID != u.ID {
			return httpx.Forbidden("sign in with the interface to do this")
		}
		return h(c, u)
	})
}

// pendingSession is the session which waits for the second factor.
func (s *API) pendingSession(c *C) (*core.Session, error) {
	cookie, err := c.R.Cookie(core.SessionCookie)
	if err != nil {
		return nil, nil
	}
	x, err := s.SessionByToken(c.R.Context(), cookie.Value)
	if err != nil || x == nil || !x.MfaPending {
		return nil, err
	}
	return x, nil
}

func mfaError(err error) error {
	switch {
	case errors.Is(err, core.ErrCode):
		return httpx.Fail(422, "Invalid code")
	case errors.Is(err, core.ErrTooManyCode):
		return httpx.Fail(429, core.ErrTooManyCode.Error())
	case errors.Is(err, core.ErrMFAReset):
		return &httpx.Error{Status: 409, Body: M{"message": core.ErrMFAReset.Error(), "code": "mfa_reset_needed"}}
	}
	return err
}

func mfaView(m core.MFA) M {
	return M{"id": m.ID, "name": m.Name, "confirmed": m.ConfirmedAt != nil, "recovery_codes_left": len(m.RecoveryHashes), "created_at": httpx.Time(&m.CreatedAt)}
}

// MFARoutes adds the second factor by one-time codes.
func (s *API) MFARoutes() {
	s.Add("GET", "/v1/session", "Session", "Who is signed in", "", "SessionState", func(c *C) error {
		if x := core.AuthOf(c); x.User != nil {
			me, err := s.ownView(c.R.Context(), x.User)
			if err != nil {
				return err
			}
			return c.OK(M{"mfa_required": false, "user": me, "mfa_setup": setupView(x.Setup)})
		}
		x, err := s.pendingSession(c)
		if err != nil {
			return err
		}
		return c.OK(M{"mfa_required": x != nil, "user": nil})
	})
	s.Add("POST", "/v1/session/mfa", "Session", "Give the second factor of a sign-in", "code* string One-time code or recovery code", "SessionState", func(c *C) error {
		if c.R.Header.Get(core.CSRFHeader) == "" {
			return httpx.Forbidden("the " + core.CSRFHeader + " header is missing")
		}
		x, err := s.pendingSession(c)
		if err != nil {
			return err
		}
		if x == nil {
			return httpx.Unauthorized()
		}
		code, err := need(c, "code")
		if err != nil {
			return err
		}
		if err := s.CheckMFA(c.R.Context(), x.UserID, code); err != nil {
			if errors.Is(err, core.ErrCode) || errors.Is(err, core.ErrTooManyCode) {
				s.Notify(fmt.Sprintf("[SECURITY] :no_entry: second factor refused, user = %d, ip = %s", x.UserID, c.ClientIP()))
				if tried, err := s.UserByID(c.R.Context(), x.UserID); err == nil && tried != nil {
					core.TrailOf(c.R.Context()).Target = "@" + tried.Username
				}
			}
			return mfaError(err)
		}
		u, err := s.UserByID(c.R.Context(), x.UserID)
		if err != nil {
			return err
		}
		if u == nil || !u.Active() {
			return httpx.Fail(403, "This account is blocked")
		}
		// The half-open session is replaced: its token was known before the second factor.
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_sessions WHERE id = $1`, x.ID); err != nil {
			return err
		}
		return s.openSession(c, u, false)
	})
	s.Add("GET", "/v1/mfa", "MFA", "List my authenticator apps", "", "MFA[]", s.webSession(func(c *C, u *core.User) error {
		list, err := s.MFAs(c.R.Context(), u.ID)
		if err != nil {
			return err
		}
		out := []M{}
		for _, m := range list {
			out = append(out, mfaView(m))
		}
		return c.OK(out)
	}))
	s.Add("POST", "/v1/mfa", "MFA", "Register an authenticator app, to confirm with a first code", "name string Name of the app", "MFASetup", s.webSession(func(c *C, u *core.User) error {
		name := strings.TrimSpace(c.P.Str("name"))
		if name == "" {
			name = "Authenticator"
		}
		if len(name) > 100 {
			return httpx.Invalid("name is too long (100 characters at most)")
		}
		id, secret, err := s.NewMFA(c.R.Context(), u.ID, name)
		if err != nil {
			return err
		}
		address := totp.URL("gitness", u.Email, secret)
		png, err := qrcode.Encode(address, qrcode.Medium, 256)
		if err != nil {
			return err
		}
		c.W.Header().Set("Cache-Control", "no-store")
		return c.Created(M{"id": id, "name": name, "confirmed": false, "secret": secret, "otpauth_url": address, "qr_code": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)})
	}))
	s.Add("POST", "/v1/mfa/:mfa_id/confirm", "MFA", "Turn on an authenticator app with its first code", "code* string One-time code", "MFAConfirmed", s.webSession(func(c *C, u *core.User) error {
		id, err := c.ID("mfa_id")
		if err != nil {
			return err
		}
		code, err := need(c, "code")
		if err != nil {
			return err
		}
		m, err := core.Row[core.MFA](c.R.Context(), s.Pool, `SELECT * FROM gitness_mfa WHERE id = $1 AND user_id = $2 AND confirmed_at IS NULL`, id, u.ID)
		if err != nil {
			return err
		}
		if m == nil {
			return httpx.NotFound("MFA")
		}
		codes, err := s.ConfirmMFA(c.R.Context(), m, code)
		if err != nil {
			return mfaError(err)
		}
		s.Notify(fmt.Sprintf("[SECURITY] :lock: second factor turned on, user = %s", u.Username))
		c.W.Header().Set("Cache-Control", "no-store")
		return c.OK(M{"id": m.ID, "name": m.Name, "confirmed": true, "recovery_codes": codes})
	}))
	s.Add("DELETE", "/v1/mfa/:mfa_id", "MFA", "Remove an authenticator app", "", "", s.webSession(func(c *C, u *core.User) error {
		id, err := c.ID("mfa_id")
		if err != nil {
			return err
		}
		found, err := s.DeleteMFA(c.R.Context(), u.ID, id)
		if err != nil {
			return err
		}
		if !found {
			return httpx.NotFound("MFA")
		}
		s.Notify(fmt.Sprintf("[SECURITY] :unlock: second factor removed, user = %s", u.Username))
		return c.NoContent()
	}))
	s.Add("DELETE", "/v1/admin/users/:id/mfa", "MFA", "Remove every second factor of a user, GitLab's included (administrators)", "", "", s.admin(func(c *C, me *core.User) error {
		u, err := s.userParam(c)
		if err != nil {
			return err
		}
		if err := s.ResetMFA(c.R.Context(), u.ID); err != nil {
			return err
		}
		s.Notify(fmt.Sprintf("[SECURITY] :unlock: second factors reset by %s, user = %s", me.Username, u.Username))
		return c.NoContent()
	}))
}

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"gitness-api/internal/core"
	"gitness-api/internal/crypt"
	"gitness-api/internal/db"
	"gitness-api/internal/httpx"
	"gitness-api/internal/mail"
)

// The e-mails: how they are sent, all of it in the database. The administration follows
// cwmerch's, the adapters are in the package mail.

var errNoMail = &httpx.Error{Status: 409, Body: M{"message": "this instance can't send e-mails: an administrator has to set a provider", "code": "mail_not_configured"}}

type mailProvider struct {
	Provider  string
	Settings  mail.Settings
	Secrets   string
	SecretsIV string `db:"secrets_iv"`
}

type mailSender struct{ FromEmail, FromName, ReplyTo string }

// mailProviders are the ones which are set, by name.
func (s *API) mailProviders(ctx context.Context) (map[string]mail.Settings, error) {
	list, err := core.Rows[mailProvider](ctx, s.Pool, `SELECT provider, settings, secrets, secrets_iv FROM gitness_mail_providers`)
	out := map[string]mail.Settings{}
	for _, p := range list {
		raw, err := s.Box.OpenGCM(p.Secrets, p.SecretsIV)
		if err != nil {
			return nil, fmt.Errorf("the secret of the e-mail provider %s can't be read: %w", p.Provider, err)
		}
		p.Settings.Secret = raw
		out[p.Provider] = p.Settings
	}
	return out, err
}

// activeMail is the provider which sends: the first one which is set, nil without any.
func activeMail(set map[string]mail.Settings) *mail.Provider {
	for i := range mail.Providers {
		if _, ok := set[mail.Providers[i].ID]; ok {
			return &mail.Providers[i]
		}
	}
	return nil
}

func (s *API) mailHost() string {
	if u, err := url.Parse(s.Cfg.ExternalURL); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return "localhost"
}

// mailSender is who the e-mails come from.
func (s *API) mailSender(ctx context.Context) (mailSender, error) {
	x, err := core.Row[mailSender](ctx, s.Pool, `SELECT from_email, from_name, reply_to FROM gitness_mail_settings`)
	return core.Deref(x), err
}

// sendMail gives a message to the provider which is set now.
func (s *API) sendMail(ctx context.Context, m mail.Message, id string) (string, error) {
	set, err := s.mailProviders(ctx)
	if err != nil {
		return "", err
	}
	p := activeMail(set)
	if id != "" {
		p = mail.Find(id)
	}
	if p == nil {
		return "", core.Final{Err: errors.New("no e-mail provider is set")}
	}
	x, ok := set[p.ID]
	if !ok {
		return "", core.Final{Err: errors.New("this e-mail provider isn't set")}
	}
	from, err := s.mailSender(ctx)
	if err != nil {
		return "", err
	}
	m.From = mail.Address{Name: first(m.From.Name, from.FromName, "gitness"), Email: first(from.FromEmail, "gitness@"+s.mailHost())}
	if m.ReplyTo == nil && from.ReplyTo != "" {
		m.ReplyTo = &mail.Address{Email: from.ReplyTo}
	}
	if err = p.Adapter(x).Send(ctx, m); err != nil {
		if errors.As(err, new(*mail.Refused)) {
			err = core.Final{Err: err}
		}
		return p.ID, err
	}
	return p.ID, nil
}

// message prepares an e-mail: the sender is added when it leaves.
func (s *API) message(to, author, subject string, page mail.Page) (mail.Message, error) {
	page.Logo = s.WebURL("logo.png")
	html, text, err := mail.Render(page)
	return mail.Message{From: mail.Address{Name: author}, To: to, Subject: subject, HTML: html, Text: text}, err
}

// queueMails keeps messages in the database: all of them, or none.
func (s *API) queueMails(ctx context.Context, list []mail.Message) error {
	if len(list) == 0 {
		return nil
	}
	return s.Tx(ctx, func(tx pgx.Tx) error {
		for _, m := range list {
			if err := s.queueMail(ctx, tx, m); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *API) queueMail(ctx context.Context, q db.Q, m mail.Message) error {
	return s.Enqueue(ctx, q, "mail", core.Task{}.With(m), core.Options{Attempts: mailAttempts})
}

const mailAttempts = 12 // for more than half an hour

func (s *API) mailJobs() {
	s.HandleSlow("mail", func(ctx context.Context, t core.Task, _ *core.Project, _ *core.User) error {
		var m mail.Message
		if err := json.Unmarshal(t.Data, &m); err != nil {
			return err
		}
		provider, err := s.sendMail(ctx, m, "")
		if errors.As(err, new(core.Final)) {
			s.Notify(fmt.Sprintf("[ERROR] :envelope: an e-mail isn't sent, provider = %s: the reason is in the administration", first(provider, "none")))
		}
		return err
	})
	s.HandleSlow("account_mail", func(ctx context.Context, t core.Task, _ *core.Project, u *core.User) error {
		return s.sendAccountMail(ctx, t, u)
	})
	s.Handle("event_mail", func(ctx context.Context, t core.Task, p *core.Project, u *core.User) error {
		return s.eventMails(ctx, t, p, u)
	})
	s.Every("issues_due", 24*time.Hour, s.issuesDue)
}

// failedMails are the jobs which gave up. Their content isn't shown: it may be private.
const failedMails = ` FROM gitness_jobs WHERE kind IN ('mail', 'account_mail') AND failed_at IS NOT NULL`

func (s *API) mailView(ctx context.Context) (M, error) {
	set, err := s.mailProviders(ctx)
	if err != nil {
		return nil, err
	}
	from, err := s.mailSender(ctx)
	if err != nil {
		return nil, err
	}
	rules, err := s.SignInSettings(ctx)
	if err != nil {
		return nil, err
	}
	type counts struct{ Waiting, Failed int }
	n, err := core.Row[counts](ctx, s.Pool, `SELECT count(*) FILTER (WHERE failed_at IS NULL)::int waiting, count(*) FILTER (WHERE failed_at IS NOT NULL)::int failed FROM gitness_jobs WHERE kind IN ('mail', 'account_mail')`)
	if err != nil {
		return nil, err
	}
	type failure struct {
		LastError *string
		FailedAt  *time.Time
	}
	failures, err := core.Rows[failure](ctx, s.Pool, `SELECT last_error, max(failed_at) failed_at`+failedMails+` GROUP BY last_error ORDER BY 2 DESC LIMIT 5`)
	if err != nil {
		return nil, err
	}
	active, list := "", []M{}
	if p := activeMail(set); p != nil {
		active = p.ID
	}
	for _, p := range mail.Providers {
		x, ok := set[p.ID]
		v := M{"id": p.ID, "name": p.Name, "configured": ok, "active": p.ID == active, "secret_set": x.Secret != ""}
		if p.URL != "" {
			merge(v, M{"url": x.URL, "default_url": p.URL})
		} else {
			merge(v, M{"host": x.Host, "port": x.Port, "username": x.Username, "security": first(x.Security, mail.StartTLS), "insecure": x.Insecure})
		}
		list = append(list, v)
	}
	return M{"active": active, "providers": list, "from_email": from.FromEmail, "from_name": from.FromName, "reply_to": from.ReplyTo, "default_from": "gitness@" + s.mailHost(),
		"email_confirmation_setting": confirmations[rules.EmailConfirmationSetting], "signup_role": rules.SignupRole, "waiting": n.Waiting, "failed": n.Failed,
		"failures": views(failures, func(f failure) M {
			return M{"error": core.Deref(f.LastError), "failed_at": httpx.Time(f.FailedAt)}
		})}, nil
}

// MailRoutes adds the settings of the e-mails, the links they hold and the notifications.
func (s *API) MailRoutes() {
	const tag = "E-mails"
	s.mailJobs()
	s.accountMailRoutes(tag)
	s.notificationRoutes()
	show := func(c *C) error {
		v, err := s.mailView(c.R.Context())
		if err != nil {
			return err
		}
		return c.OK(v)
	}
	s.Add("GET", "/v1/mail", tag, "How the e-mails are sent, without the secrets (administrators)", "", "MailSettings", s.admin(func(c *C, _ *core.User) error { return show(c) }))
	s.Add("PUT", "/v1/mail", tag, "Change who the e-mails come from (administrators)", "from_email string Address, one which the provider accepts\nfrom_name string Name\nreply_to string Address for the answers", "MailSettings", s.admin(func(c *C, _ *core.User) error {
		ctx := c.R.Context()
		x, err := s.mailSender(ctx)
		if err != nil {
			return err
		}
		for k, v := range map[string]*string{"from_email": &x.FromEmail, "reply_to": &x.ReplyTo} {
			if !c.P.Has(k) {
				continue
			}
			if *v = c.P.Str(k); *v != "" {
				if *v, err = mail.Parse(*v); err != nil {
					return httpx.Invalid(k + ": " + err.Error())
				}
			}
		}
		if c.P.Has("from_name") {
			if x.FromName = c.P.Str("from_name"); len(x.FromName) > 200 {
				return httpx.Invalid("from_name is too long")
			}
		}
		if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_mail_settings (from_email, from_name, reply_to) VALUES ($1, $2, $3) ON CONFLICT (id) DO UPDATE SET from_email = $1, from_name = $2, reply_to = $3, updated_at = now()`, x.FromEmail, x.FromName, x.ReplyTo); err != nil {
			return err
		}
		return show(c)
	}))
	provider := func(h func(c *C, p *mail.Provider, u *core.User) error) httpx.Handler {
		return s.admin(func(c *C, u *core.User) error {
			p := mail.Find(c.Param("provider"))
			if p == nil {
				return httpx.NotFound("Provider")
			}
			return h(c, p, u)
		})
	}
	s.Add("PUT", "/v1/mail/providers/:provider", tag, "Set a provider: cwcloud, brevo, sendgrid or smtp, the first one of them which is set sends (administrators)", "api_key string Key of the API (cwcloud, brevo, sendgrid): the stored one is kept without it\nurl string Address of the API, the provider's own by default\nhost string SMTP server\nport integer Port, 587 or 465 by default\nusername string Account of the SMTP server\npassword string Its password: the stored one is kept without it\nsecurity starttls|tls|none Protection of the connection\ninsecure boolean Accept a certificate which can't be checked", "MailSettings",
		provider(func(c *C, p *mail.Provider, u *core.User) error {
			ctx := c.R.Context()
			set, err := s.mailProviders(ctx)
			if err != nil {
				return err
			}
			old := set[p.ID]
			x, secret := old, c.P.Str("api_key")
			if c.P.Has("url") {
				x.URL = c.P.Str("url")
			}
			if p.URL == "" {
				secret = c.P.Str("password")
				x.Host, x.Username, x.Security = c.P.Str("host"), c.P.Str("username"), c.P.Str("security")
				x.Port, x.Insecure = c.P.Int("port", 0), c.P.Bool("insecure", false)
			}
			if secret != "" {
				x.Secret = secret
			}
			if p.URL == "" && x.Username == "" {
				x.Secret = ""
			}
			if x, err = p.Check(x); err != nil {
				return httpx.Invalid(err.Error())
			}
			if secret == "" && x.Secret != "" && x.Target() != old.Target() {
				return httpx.Invalid("the server has changed: type the key or the password again")
			}
			value, iv := s.Box.SealGCM(x.Secret)
			if _, err := s.Pool.Exec(ctx, `INSERT INTO gitness_mail_providers (provider, settings, secrets, secrets_iv) VALUES ($1, $2, $3, $4) ON CONFLICT (provider) DO UPDATE SET settings = $2, secrets = $3, secrets_iv = $4, updated_at = now()`, p.ID, x, value, iv); err != nil {
				return err
			}
			s.Notify(fmt.Sprintf("[SECURITY] :envelope: e-mail provider changed, provider = %s, user = %s", p.ID, u.Username))
			return show(c)
		}))
	s.Add("DELETE", "/v1/mail/providers/:provider", tag, "Forget a provider and its secret (administrators)", "", "MailSettings", provider(func(c *C, p *mail.Provider, u *core.User) error {
		if _, err := s.Pool.Exec(c.R.Context(), `DELETE FROM gitness_mail_providers WHERE provider = $1`, p.ID); err != nil {
			return err
		}
		s.Notify(fmt.Sprintf("[SECURITY] :envelope: e-mail provider removed, provider = %s, user = %s", p.ID, u.Username))
		return show(c)
	}))
	s.Add("POST", "/v1/mail/test", tag, "Send a test e-mail at once (administrators)", "to string Address, the caller's by default\nprovider cwcloud|brevo|sendgrid|smtp Provider, the one which sends by default", "MailTest", s.admin(func(c *C, u *core.User) error {
		to, err := mail.Parse(first(c.P.Str("to"), u.Email))
		if err != nil {
			return httpx.Invalid("to: " + err.Error())
		}
		lang := mail.Language(core.Deref(u.PreferredLanguage))
		title := mail.T(lang, "Your e-mails work")
		m, err := s.message(to, "", title, mail.Page{Lang: lang, Title: title, Lines: []string{mail.T(lang, "This is the test asked from the administration of {host}.", "host", s.mailHost())}})
		if err != nil {
			return err
		}
		used, err := s.sendMail(c.R.Context(), m, c.P.Str("provider"))
		if err != nil {
			return &httpx.Error{Status: 422, Body: M{"message": err.Error(), "code": "mail_not_sent", "provider": used}}
		}
		return c.OK(M{"sent": true, "provider": used, "to": to})
	}))
	s.Add("POST", "/v1/mail/retry", tag, "Send again the e-mails which failed (administrators)", "", "MailSettings", s.admin(func(c *C, _ *core.User) error {
		if _, err := s.Pool.Exec(c.R.Context(), `UPDATE gitness_jobs SET failed_at = NULL, attempts = 0, last_error = NULL, run_at = now() WHERE id IN (SELECT id`+failedMails+`)`); err != nil {
			return err
		}
		return show(c)
	}))
}

// The links and the notices of an account.
const (
	mailConfirm  = "confirm"  // prove the address
	mailEmail    = "email"    // prove a new address
	mailReset    = "reset"    // forgotten password
	mailWelcome  = "welcome"  // account made by an administrator
	mailApproval = "approval" // told to the administrators
	mailApproved = "approved"
	mailPassword = "password"
	mailKey      = "key"
	mailToken    = "token"
	mailMember   = "member"
)

// accountMail sends a mail about an account, once the work of the request is done.
func (s *API) accountMail(ctx context.Context, userID int64, kind, text string, data ...any) {
	ready, err := s.MailReady(ctx)
	if err != nil || !ready {
		s.Warn("account e-mail", err)
		return
	}
	t := core.Task{User: userID, Action: kind, Text: text}
	if len(data) > 0 {
		t = t.With(data[0])
	}
	s.Warn("account e-mail", s.Enqueue(context.WithoutCancel(ctx), s.Pool, "account_mail", t, core.Options{Attempts: mailAttempts}))
}

// mailLink makes the link of an account: only its hash is stored, and it replaces the one before.
func (s *API) mailLink(ctx context.Context, userID int64, kind, email, page string, ttl time.Duration) (string, error) {
	token := crypt.RandomToken("", 40)
	_, err := s.Pool.Exec(ctx, `INSERT INTO gitness_mail_tokens (user_id, kind, token_hash, email, expires_at) VALUES ($1, $2, $3, $4, now() + make_interval(secs => $5))
		ON CONFLICT (user_id, kind) DO UPDATE SET token_hash = $3, email = $4, created_at = now(), expires_at = excluded.expires_at`, userID, kind, crypt.SHA256Hex(token), email, ttl.Seconds())
	return s.WebURL("%s=%s", page, token), err
}

// sendAccountMail writes and sends at once: the link is never in the queue.
func (s *API) sendAccountMail(ctx context.Context, t core.Task, u *core.User) error {
	lang, to := mail.Language(core.Deref(u.PreferredLanguage)), u.Email
	tr := func(text string, values ...string) string { return mail.T(lang, text, values...) }
	if u.IsBot() {
		return nil
	}
	host := s.mailHost()
	p := mail.Page{Lang: lang}
	var err error
	ignore := tr("If you didn't ask for it, ignore this e-mail: nothing changes.")
	alarm := tr("If it wasn't you, change your password at once and tell an administrator.")
	resetPage := "users/password/edit?reset_password_token"
	switch t.Action {
	case mailConfirm:
		if u.ConfirmedAt != nil {
			return nil
		}
		p.Title, p.Button, p.Notes = tr("Confirm your e-mail address"), tr("Confirm my address"), []string{tr("This link works once, for three days."), ignore}
		p.Lines = []string{tr("Welcome to {host}, {name}!", "host", host, "name", u.Name), tr("Open this link to confirm that this address is yours.")}
		p.Link, err = s.mailLink(ctx, u.ID, mailConfirm, u.Email, "users/confirmation?confirmation_token", 72*time.Hour)
	case mailEmail:
		pending, e := core.One[*string](ctx, s.Pool, `SELECT unconfirmed_email FROM users WHERE id = $1`, u.ID)
		if e != nil || core.Deref(pending) != t.Text {
			return e
		}
		to = t.Text
		p.Title, p.Button, p.Notes = tr("Confirm your new e-mail address"), tr("Confirm my address"), []string{tr("This link works once, for three days."), ignore}
		p.Lines = []string{tr("Open this link to use this address for the account @{username}. Until then, the current one stays.", "username", u.Username)}
		p.Link, err = s.mailLink(ctx, u.ID, mailEmail, to, "users/confirmation?confirmation_token", 72*time.Hour)
	case mailReset:
		if !u.Active() {
			return nil
		}
		p.Title, p.Button, p.Notes = tr("Choose a new password"), tr("Change my password"), []string{tr("This link works once, for six hours."), ignore}
		p.Lines = []string{tr("Someone asked for a new password for the account @{username} on {host}.", "username", u.Username, "host", host)}
		p.Link, err = s.mailLink(ctx, u.ID, mailReset, u.Email, resetPage, 6*time.Hour)
	case mailWelcome:
		p.Title, p.Button, p.Notes = tr("An account was created for you"), tr("Choose my password"), []string{tr("This link works once, for seven days. Later, ask for a new password on the sign-in page.")}
		p.Lines = []string{tr("Welcome to {host}, {name}!", "host", host, "name", u.Name)}
		p.Facts = [][2]string{{tr("Username"), u.Username}, {tr("E-mail"), u.Email}}
		p.Link, err = s.mailLink(ctx, u.ID, mailReset, u.Email, resetPage, 7*24*time.Hour)
	case mailApproval:
		return s.tellAdmins(ctx, u)
	case mailApproved:
		p.Title, p.Button, p.Link = tr("Your account is approved"), tr("Sign in"), s.WebURL("users/sign_in")
		p.Lines = []string{tr("You can now sign in to {host}.", "host", host)}
	case mailPassword:
		p.Title, p.Lines, p.Notes = tr("Your password was changed"), []string{tr("The password of the account @{username} on {host} was just changed.", "username", u.Username, "host", host)}, []string{alarm}
	case "email_changed":
		to = t.Text
		p.Title, p.Lines, p.Notes = tr("Your e-mail address was changed"), []string{tr("The account @{username} on {host} now uses another address.", "username", u.Username, "host", host)}, []string{alarm}
	case mailKey:
		p.Title, p.Button, p.Link = tr("An SSH key was added to your account"), tr("See my SSH keys"), s.WebURL("-/user_settings/ssh_keys")
		p.Lines, p.Notes = []string{tr("The key “{name}” now gives access to the account @{username} on {host}.", "name", t.Text, "username", u.Username, "host", host)}, []string{alarm}
	case mailToken:
		p.Title, p.Button, p.Link = tr("An access token was created for your account"), tr("See my access tokens"), s.WebURL("-/user_settings/personal_access_tokens")
		p.Lines, p.Notes = []string{tr("The token “{name}” now gives access to the account @{username} on {host}.", "name", t.Text, "username", u.Username, "host", host)}, []string{alarm}
	case mailMember:
		var x memberMail
		if err := json.Unmarshal(t.Data, &x); err != nil {
			return err
		}
		if !u.Active() {
			return nil
		}
		p.Title, p.Button, p.Link = tr("You now have access to {name}", "name", x.Name), tr("Open"), s.WebURL("%s", x.Path)
		p.Lines = []string{tr("{author} gave you the role “{role}”.", "author", x.Author, "role", tr(x.Role))}
	default:
		return core.Final{Err: errors.New("unknown e-mail " + t.Action)}
	}
	if err != nil {
		return err
	}
	m, err := s.message(to, "", p.Title, p)
	if err != nil {
		return err
	}
	_, err = s.sendMail(ctx, m, "")
	return err
}

type memberMail struct{ Name, Path, Role, Author string }

// memberMail tells someone that they now have access.
func (s *API) memberMail(ctx context.Context, src *memberSource, userID int64, level int) error {
	x := memberMail{Role: roleNames[level], Author: src.caller.Name}
	if src.project != nil {
		x.Name, x.Path = src.project.FullName, src.project.FullPath
	} else {
		n, err := s.NamespaceByRef(ctx, fmt.Sprint(src.id))
		if err != nil || n == nil {
			return err
		}
		x.Name, x.Path = n.FullName, "groups/"+n.FullPath
	}
	s.accountMail(ctx, userID, mailMember, "", x)
	return nil
}

var roleNames = map[int]string{core.Guest: "Guest", core.Planner: "Planner", core.Reporter: "Reporter", core.Developer: "Developer", core.Maintainer: "Maintainer", core.Owner: "Owner"}

// tellAdmins says that an account waits for an approval.
func (s *API) tellAdmins(ctx context.Context, u *core.User) error {
	w := &core.Where{}
	w.Add("u.admin AND u.state = 'active' AND u.user_type = 0 AND u.confirmed_at IS NOT NULL")
	admins, err := s.FindUsers(ctx, w, "ORDER BY u.id LIMIT 50")
	if err != nil {
		return err
	}
	list := []mail.Message{}
	for _, a := range admins {
		lang := mail.Language(core.Deref(a.PreferredLanguage))
		title := mail.T(lang, "An account waits for your approval")
		m, err := s.message(a.Email, "", title, mail.Page{Lang: lang, Title: title, Lines: []string{mail.T(lang, "{name} (@{username}) asks for an account on {host}.", "name", u.Name, "username", u.Username, "host", s.mailHost())},
			Facts: [][2]string{{mail.T(lang, "E-mail"), u.Email}}, Button: mail.T(lang, "See the account"), Link: s.WebURL("admin/users/%s", u.Username)})
		if err != nil {
			return err
		}
		list = append(list, m)
	}
	return s.queueMails(ctx, list)
}

// errLink doesn't say why: a stranger learns nothing.
var errLink = &httpx.Error{Status: 422, Body: M{"message": "this link is invalid, already used or too old: ask for another one", "code": "invalid_link"}}

type linkToken struct {
	UserID      int64
	Kind, Email string
}

func (s *API) accountMailRoutes(tag string) {
	ready := func(c *C) error {
		ok, err := s.MailReady(c.R.Context())
		if err == nil && !ok {
			return errNoMail
		}
		return err
	}
	// ask sends a link if the address is one of an account, and always answers the same thing.
	ask := func(kind string) httpx.Handler {
		return func(c *C) error {
			if err := ready(c); err != nil {
				return err
			}
			ctx := c.R.Context()
			email, err := mail.Parse(c.P.Str("email"))
			if err != nil {
				return httpx.Invalid("email: " + err.Error())
			}
			u, err := s.UserByLogin(ctx, email)
			if err != nil {
				return err
			}
			done := func() error {
				return c.JSON(202, M{"message": "if an account has this address, an e-mail is on its way"})
			}
			if u == nil || u.IsBot() || kind == mailConfirm && u.ConfirmedAt != nil {
				return done()
			}
			if kind == mailReset {
				if allowed, err := s.PasswordAllowed(ctx, u.ID, false); err != nil || !allowed {
					s.Warn("forgotten password", err)
					return done()
				}
			}
			recent, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM gitness_mail_tokens WHERE user_id = $1 AND kind = $2 AND created_at > now() - interval '1 minute')`, u.ID, kind)
			if err != nil {
				return err
			}
			if !recent {
				if err := s.Enqueue(ctx, s.Pool, "account_mail", core.Task{User: u.ID, Action: kind}, core.Options{Key: fmt.Sprintf("mail:%s:%d", kind, u.ID), Attempts: mailAttempts}); err != nil {
					return err
				}
			}
			return done()
		}
	}
	s.Add("POST", "/v1/password/forgot", tag, "Ask for a link to choose a new password", "email* string Address of the account", "Message", ask(mailReset))
	s.Add("POST", "/v1/password/reset", tag, "Choose a new password with the link of the e-mail", "token* string Token of the link\npassword* string New password", "", func(c *C) error {
		ctx := c.R.Context()
		if n := len(c.P.Str("password")); n < 8 || n > 72 { // before the link is used
			return httpx.Invalid("The password must have between 8 and 72 characters")
		}
		x, err := s.useLink(ctx, s.Pool, c.P.Str("token"), mailReset)
		if err != nil {
			return err
		}
		if err := s.passwordAllowed(c, x.UserID); err != nil {
			return err
		}
		if err := s.setPassword(ctx, x.UserID, c.P.Str("password"), 0); err != nil {
			return err
		}
		if _, err := s.Pool.Exec(ctx, `UPDATE users SET failed_attempts = 0, locked_at = NULL WHERE id = $1`, x.UserID); err != nil {
			return err
		}
		s.accountMail(ctx, x.UserID, mailPassword, "")
		s.Notify(fmt.Sprintf("[SECURITY] :key: password changed by e-mail, user id = %d, ip = %s", x.UserID, c.ClientIP()))
		return c.NoContent()
	})
	s.Add("POST", "/v1/confirmation", tag, "Confirm an address with the link of the e-mail", "token* string Token of the link", "Confirmation", func(c *C) error {
		ctx, kind, old := c.R.Context(), "", ""
		var x *linkToken
		if err := s.Tx(ctx, func(tx pgx.Tx) (err error) {
			if x, err = s.useLink(ctx, tx, c.P.Str("token"), mailConfirm, mailEmail); err != nil {
				return err
			}
			kind = x.Kind
			if kind == mailEmail {
				if old, err = core.One[string](ctx, tx, `SELECT email FROM users WHERE id = $1 FOR UPDATE`, x.UserID); err != nil {
					return err
				}
				taken, err := core.One[bool](ctx, tx, `SELECT EXISTS (SELECT 1 FROM users WHERE lower(email) = lower($1) AND id <> $2) OR EXISTS (SELECT 1 FROM emails WHERE lower(email) = lower($1) AND user_id <> $2)`, x.Email, x.UserID)
				if err != nil {
					return err
				}
				if taken {
					return httpx.Conflict("Email has already been taken")
				}
				// The notifications sent to the old address go to the new one.
				if _, err := tx.Exec(ctx, `UPDATE users SET email = $2, unconfirmed_email = NULL, notification_email = CASE WHEN lower(notification_email) = lower(email) THEN '' ELSE notification_email END WHERE id = $1 AND lower(unconfirmed_email) = lower($2)`, x.UserID, x.Email); err != nil {
					return err
				}
			}
			tag, err := tx.Exec(ctx, `UPDATE users SET confirmed_at = now() AT TIME ZONE 'UTC', updated_at = now() WHERE id = $1 AND lower(email) = lower($2)`, x.UserID, x.Email)
			if err == nil && tag.RowsAffected() == 0 {
				return errLink
			}
			if err == nil {
				_, err = tx.Exec(ctx, `DELETE FROM gitness_unverified_emails WHERE user_id = $1`, x.UserID)
			}
			return err
		}); err != nil {
			return err
		}
		if old != "" {
			s.accountMail(ctx, x.UserID, "email_changed", old)
		}
		return c.OK(M{"kind": kind, "email": x.Email})
	})
	s.Add("POST", "/v1/confirmation/resend", tag, "Send again the link which confirms an account", "email* string Address of the account", "Message", ask(mailConfirm))
	s.Add("PUT", "/v1/user/email", "Users", "Change my address: a link is sent to the new one, which replaces the old one once it's opened", "email* string New address\ncurrent_password string Current password, when the account has one", "Message", s.signedIn(func(c *C, u *core.User) error {
		ctx := c.R.Context()
		if core.AuthOf(c).Session == nil {
			return httpx.Forbidden("sign in to change the address")
		}
		if err := ready(c); err != nil {
			return err
		}
		email, err := mail.Parse(strings.ToLower(c.P.Str("email")))
		if err != nil {
			return httpx.Invalid("email: " + err.Error())
		}
		rules, err := s.SignInSettings(ctx)
		if err != nil {
			return err
		}
		if ok, err := rules.EmailAllowed(email); err != nil || !ok {
			if err == nil {
				err = signupError(core.ErrEmailRefused)
			}
			return err
		}
		known, err := core.One[bool](ctx, s.Pool, `SELECT NOT coalesce(password_automatically_set, false) FROM users WHERE id = $1`, u.ID)
		if err != nil {
			return err
		}
		allowed, err := s.PasswordAllowed(ctx, u.ID, false)
		if err != nil {
			return err
		}
		if known && allowed && !crypt.CheckPassword(u.EncryptedPassword, c.P.Str("current_password")) {
			return httpx.Invalid("The current password is wrong")
		}
		taken, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM users WHERE lower(email) = lower($1)) OR EXISTS (SELECT 1 FROM emails WHERE lower(email) = lower($1) AND user_id <> $2)`, email, u.ID)
		if err != nil {
			return err
		}
		if taken {
			return httpx.Conflict("Email has already been taken")
		}
		if _, err := s.Pool.Exec(ctx, `UPDATE users SET unconfirmed_email = $2, updated_at = now() WHERE id = $1`, u.ID, email); err != nil {
			return err
		}
		s.accountMail(ctx, u.ID, mailEmail, email)
		return c.JSON(202, M{"message": "open the link sent to " + email + " to use it"})
	}))
}

// useLink takes the token of a link, once.
func (s *API) useLink(ctx context.Context, q db.Q, token string, kinds ...string) (*linkToken, error) {
	x, err := core.Row[linkToken](ctx, q, `DELETE FROM gitness_mail_tokens t USING users u WHERE t.token_hash = $1 AND t.kind = ANY($2) AND t.expires_at > now() AND u.id = t.user_id AND u.state IN ('active', 'blocked_pending_approval')
		AND (t.kind = 'email' OR lower(u.email) = lower(t.email)) RETURNING t.user_id, t.kind, t.email`, crypt.SHA256Hex(token), kinds)
	if err == nil && x == nil {
		return nil, errLink
	}
	return x, err
}

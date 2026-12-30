// Package mail sends the e-mails. Each way of sending is an Adapter, registered under its name
// like in CWCloud's API. As in cwmerch, the first one which is set sends:
// cwcloud > brevo > sendgrid > smtp.
//
// To add one: implement Adapter in a new file, and register it in providers.
package mail

import (
	"context"
	"errors"
	"net/mail"
	"net/url"
	"slices"
	"strings"
)

// Address is someone's name and e-mail.
type Address struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

func (a Address) String() string { return (&mail.Address{Name: a.Name, Address: a.Email}).String() }

// Message is an e-mail to one person.
type Message struct {
	From    Address  `json:"from"`
	To      string   `json:"to"`
	ReplyTo *Address `json:"reply_to,omitempty"`
	Subject string   `json:"subject"`
	HTML    string   `json:"html"`
	Text    string   `json:"text"`
	// Headers are the ones which group the messages of a discussion. CWCloud's API has none.
	Headers map[string]string `json:"headers,omitempty"`
}

// Settings are what a provider needs. The secrets are stored apart, encrypted.
type Settings struct {
	// URL is the address of the API, the provider's own by default.
	URL string `json:"url,omitempty"`
	// Host, Port, Username, Security and Insecure are the ones of an SMTP server.
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Username string `json:"username,omitempty"`
	Security string `json:"security,omitempty"`
	// Insecure accepts any certificate, for a relay which signs its own.
	Insecure bool `json:"insecure,omitempty"`

	Secret string `json:"-"`
}

// Adapter is a way of sending.
type Adapter interface {
	Send(ctx context.Context, m Message) error
}

// Provider describes an adapter.
type Provider struct {
	ID, Name string
	// URL is the default address of its API, empty for SMTP.
	URL string
	New func(Settings) Adapter
}

// Providers are the adapters, by priority.
var Providers = []Provider{
	{"cwcloud", "CWCloud", "https://api.cwcloud.tech", newCWCloud},
	{"brevo", "Brevo", "https://api.brevo.com/v3", newBrevo},
	{"sendgrid", "SendGrid", "https://api.sendgrid.com/v3", newSendGrid},
	{"smtp", "SMTP", "", newSMTP},
}

// Find is the provider of a name, nil when there's none.
func Find(id string) *Provider {
	if i := slices.IndexFunc(Providers, func(p Provider) bool { return p.ID == id }); i >= 0 {
		return &Providers[i]
	}
	return nil
}

// Adapter prepares the provider with its settings.
func (p *Provider) Adapter(s Settings) Adapter {
	if s.URL == "" {
		s.URL = p.URL
	}
	s.URL = strings.TrimRight(s.URL, "/")
	return p.New(s)
}

// APIAddress cleans the address of an API: it's empty for the usual one.
func APIAddress(address, usual string) (string, error) {
	address = strings.TrimRight(strings.TrimSpace(address), "/")
	if address == "" || address == usual {
		return "", nil
	}
	if u, err := url.Parse(address); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return address, errors.New("url must be an http or https address")
	}
	return address, nil
}

// Check cleans the settings and refuses the ones which can't work.
func (p *Provider) Check(s Settings) (Settings, error) {
	if p.URL != "" {
		address, err := APIAddress(s.URL, p.URL)
		if s = (Settings{URL: address, Secret: strings.TrimSpace(s.Secret)}); err != nil {
			return s, err
		}
		if s.Secret == "" {
			return s, errors.New("api_key is missing")
		}
		return s, nil
	}
	s.URL, s.Host, s.Username = "", strings.TrimSpace(s.Host), strings.TrimSpace(s.Username)
	switch {
	case s.Host == "" || strings.ContainsAny(s.Host, " /@\r\n"):
		return s, errors.New("host must be the name of a server, like smtp.example.com, without its port")
	case s.Port < 0 || s.Port > 65535:
		return s, errors.New("port is invalid")
	case !slices.Contains([]string{"", StartTLS, TLS, None}, s.Security):
		return s, errors.New("security must be starttls, tls or none")
	case strings.ContainsAny(s.Username+s.Secret, "\r\n"):
		return s, errors.New("the username or the password is invalid")
	}
	if s.Security == "" {
		s.Security = StartTLS
	}
	return s, nil
}

// Target is where the secret goes: one typed for a server isn't sent to another.
func (s Settings) Target() string { return s.URL + "|" + strings.ToLower(s.Host) }

// Parse reads an address, alone.
func Parse(s string) (string, error) {
	s = strings.TrimSpace(s)
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || len(s) > 254 {
		return "", errors.New("this isn't an e-mail address")
	}
	return s, nil
}

// Refused is an answer which would be the same another time: a wrong key, an invalid address...
type Refused struct{ Reason string }

func (e *Refused) Error() string { return e.Reason }

// line keeps a text on one line, as a header needs.
func line(s string) string { return strings.Join(strings.Fields(s), " ") }

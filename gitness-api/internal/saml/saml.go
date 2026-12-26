// Package saml signs in with a SAML 2.0 identity provider, and is one for other applications.
package saml

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
	dsig "github.com/russellhaering/goxmldsig"

	"gitness-api/internal/config"
)

const keyYears = 20

// Keys sign what gitness sends, and open what was encrypted for it.
type Keys struct {
	Key  *rsa.PrivateKey
	Cert *x509.Certificate
}

// NewKeys makes a key and its certificate, both in PEM. It signs itself: the other side trusts it because
// an administrator gave it, not because of who issued it.
func NewKeys(host string) (key, cert string, err error) {
	k, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return "", "", err
	}
	now := time.Now()
	t := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(keyYears, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, BasicConstraintsValid: true}
	raw, err := x509.CreateCertificate(rand.Reader, t, t, &k.PublicKey, k)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})),
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})), nil
}

// ReadKeys is the opposite of NewKeys.
func ReadKeys(key, cert string) (*Keys, error) {
	block, _ := pem.Decode([]byte(key))
	if block == nil {
		return nil, errors.New("saml: the key isn't in PEM")
	}
	k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	c, err := ReadCertificate(cert)
	return &Keys{Key: k, Cert: c}, err
}

// ReadCertificate reads a certificate in PEM, or only its base64.
func ReadCertificate(text string) (*x509.Certificate, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, `\n`, "\n"))
	var raw []byte
	if block, _ := pem.Decode([]byte(text)); block != nil {
		raw = block.Bytes
	} else {
		var err error
		if raw, err = base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), "")); err != nil {
			return nil, errors.New("this isn't a certificate in PEM")
		}
	}
	return x509.ParseCertificate(raw)
}

func keyInfo(c *x509.Certificate) saml.KeyInfo {
	return saml.KeyInfo{X509Data: saml.X509Data{X509Certificates: []saml.X509Certificate{{Data: base64.StdEncoding.EncodeToString(c.Raw)}}}}
}

// formats are the names of name_identifier_format, GitLab's setting.
var formats = map[string]saml.NameIDFormat{"persistent": saml.PersistentNameIDFormat, "email": saml.EmailAddressNameIDFormat, "username": saml.UnspecifiedNameIDFormat, "unspecified": saml.UnspecifiedNameIDFormat}

// Identity is who signed in with the provider.
type Identity struct {
	Subject, Email, Username, Name string
}

// ErrGroup refuses someone who isn't in a group of the configuration.
var ErrGroup = errors.New("this account isn't in an allowed group")

// Provider signs in to gitness.
type Provider struct {
	conf     config.SAMLProvider
	external string
	client   *http.Client

	mu       sync.Mutex
	metadata *saml.EntityDescriptor
	read     time.Time
}

// NewProvider prepares the provider of the configuration, and checks it.
func NewProvider(conf config.SAMLProvider, external string) (*Provider, error) {
	p := &Provider{conf: conf, external: external, client: &http.Client{Timeout: 15 * time.Second}}
	if formats[conf.NameIDFormat] == "" || conf.NameIDFormat == "username" {
		return nil, errors.New("GITNESS_SAML_NAME_ID_FORMAT must be persistent, email or unspecified")
	}
	if conf.MetadataURL != "" {
		if u, err := url.Parse(conf.MetadataURL); err != nil || u.Host == "" {
			return nil, errors.New("GITNESS_SAML_IDP_METADATA_URL must be an absolute address")
		}
		return p, nil // read at the first sign-in: the provider may start after gitness
	}
	if conf.EntityID == "" || conf.SSOURL == "" || conf.Certificate == "" {
		return nil, errors.New("SAML needs GITNESS_SAML_IDP_METADATA_URL, or GITNESS_SAML_IDP_ENTITY_ID, GITNESS_SAML_IDP_SSO_URL and GITNESS_SAML_IDP_CERT")
	}
	if _, err := p.describe(context.Background()); err != nil {
		return nil, fmt.Errorf("GITNESS_SAML_IDP_CERT: %w", err)
	}
	return p, nil
}

// The addresses are GitLab's: a provider which knew GitLab has nothing to change.
const (
	callbackPath = "/users/auth/saml/callback"
	metadataPath = "/users/auth/saml/metadata"
	refresh      = time.Hour
)

// describe gives the addresses and the certificates of the provider: from its metadata, read again each hour,
// or from the configuration.
func (p *Provider) describe(ctx context.Context) (*saml.EntityDescriptor, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.metadata != nil && time.Since(p.read) < refresh {
		return p.metadata, nil
	}
	if p.conf.MetadataURL != "" {
		u, err := url.Parse(p.conf.MetadataURL)
		if err != nil {
			return nil, err
		}
		m, err := samlsp.FetchMetadata(ctx, p.client, *u)
		switch {
		case err == nil && len(m.IDPSSODescriptors) == 0:
			err = errors.New("saml: the metadata isn't the one of an identity provider")
			fallthrough
		case err != nil:
			if p.metadata != nil { // the last one is better than nobody signed in
				p.read = time.Now().Add(time.Minute - refresh)
				return p.metadata, nil
			}
			return nil, err
		}
		p.metadata, p.read = m, time.Now()
		return m, nil
	}
	keys := []saml.KeyDescriptor{}
	for _, text := range strings.SplitAfter(p.conf.Certificate, "-----END CERTIFICATE-----") {
		if strings.TrimSpace(text) == "" {
			continue
		}
		c, err := ReadCertificate(text)
		if err != nil {
			return nil, err
		}
		keys = append(keys, saml.KeyDescriptor{Use: "signing", KeyInfo: keyInfo(c)})
	}
	p.metadata = &saml.EntityDescriptor{EntityID: p.conf.EntityID, IDPSSODescriptors: []saml.IDPSSODescriptor{{
		SSODescriptor:        saml.SSODescriptor{RoleDescriptor: saml.RoleDescriptor{ProtocolSupportEnumeration: "urn:oasis:names:tc:SAML:2.0:protocol", KeyDescriptors: keys}},
		SingleSignOnServices: []saml.Endpoint{{Binding: saml.HTTPRedirectBinding, Location: p.conf.SSOURL}}}}}
	p.read = time.Now()
	return p.metadata, nil
}

func address(text string) url.URL {
	u, err := url.Parse(text)
	if err != nil {
		return url.URL{}
	}
	return *u
}

func (p *Provider) service(k *Keys, idp *saml.EntityDescriptor) *saml.ServiceProvider {
	return &saml.ServiceProvider{EntityID: p.conf.Issuer, Key: k.Key, Certificate: k.Cert, MetadataURL: address(p.external + metadataPath), AcsURL: address(p.external + callbackPath), IDPMetadata: idp,
		AuthnNameIDFormat: formats[p.conf.NameIDFormat], SignatureMethod: dsig.RSASHA256SignatureMethod, MetadataValidDuration: time.Until(k.Cert.NotAfter),
		AssertionConsumerServiceBindings: []string{saml.HTTPPostBinding},
		// The address which the provider saw may be the one of a proxy.
		ClientAddress: func(*http.Request) string { return "" }}
}

// Describe is the metadata of gitness, for the provider.
func (p *Provider) Describe(k *Keys) *saml.EntityDescriptor {
	return daily(p.service(k, nil).Metadata())
}

// daily asks to read the metadata again each day: the certificate is valid for years, the addresses may change.
func daily(e *saml.EntityDescriptor) *saml.EntityDescriptor {
	e.CacheDuration = 24 * time.Hour
	return e
}

// LoginURL is the page of the provider. The id of the request comes back in the answer.
func (p *Provider) LoginURL(ctx context.Context, k *Keys, relay string) (address, id string, err error) {
	idp, err := p.describe(ctx)
	if err != nil {
		return "", "", err
	}
	sp := p.service(k, idp)
	at := sp.GetSSOBindingLocation(saml.HTTPRedirectBinding)
	if at == "" {
		return "", "", errors.New("saml: the provider has no address for the HTTP-Redirect binding")
	}
	req, err := sp.MakeAuthenticationRequest(at, saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		return "", "", err
	}
	u, err := req.Redirect(relay, sp)
	if err != nil {
		return "", "", err
	}
	return u.String(), req.ID, nil
}

// The names under which the providers send each value, the ones of omniauth-saml first.
var (
	emailNames    = []string{"email", "mail", "urn:oid:0.9.2342.19200300.100.1.3", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress"}
	usernameNames = []string{"username", "nickname", "uid", "urn:oid:0.9.2342.19200300.100.1.1", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/upn"}
	nameNames     = []string{"name", "displayName", "cn", "urn:oid:2.16.840.1.113730.3.1.241", "urn:oid:2.5.4.3", "http://schemas.microsoft.com/identity/claims/displayname"}
	firstNames    = []string{"first_name", "firstname", "firstName", "givenName", "urn:oid:2.5.4.42", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/givenname"}
	lastNames     = []string{"last_name", "lastname", "lastName", "surname", "sn", "urn:oid:2.5.4.4", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/surname"}
)

// Check reads the answer of the provider to a request: its signature, who it's for, its dates, and who signed in.
func (p *Provider) Check(ctx context.Context, k *Keys, r *http.Request, id string) (*Identity, error) {
	if r.Form.Has("SAMLart") {
		return nil, errors.New("saml: the HTTP-Artifact binding isn't supported")
	}
	idp, err := p.describe(ctx)
	if err != nil {
		return nil, err
	}
	a, err := p.service(k, idp).ParseResponse(r, []string{id})
	if err != nil {
		var refused *saml.InvalidResponseError
		if errors.As(err, &refused) {
			return nil, refused.PrivateErr // for the logs: the public one says nothing
		}
		return nil, err
	}
	return p.identity(a)
}

func (p *Provider) identity(a *saml.Assertion) (*Identity, error) {
	values := map[string][]string{}
	for _, s := range a.AttributeStatements {
		for _, x := range s.Attributes {
			for _, v := range x.Values {
				text := strings.TrimSpace(v.Value)
				if text == "" {
					continue
				}
				values[x.Name] = append(values[x.Name], text)
				if x.FriendlyName != "" && x.FriendlyName != x.Name {
					values[x.FriendlyName] = append(values[x.FriendlyName], text)
				}
			}
		}
	}
	first := func(chosen string, names []string) string {
		if chosen != "" {
			names = []string{chosen}
		}
		for _, n := range names {
			if v := values[n]; len(v) > 0 {
				return v[0]
			}
		}
		return ""
	}
	if len(p.conf.Groups) > 0 && !slices.ContainsFunc(values[p.conf.GroupsAttribute], func(g string) bool { return slices.Contains(p.conf.Groups, strings.TrimPrefix(g, "/")) }) {
		return nil, ErrGroup
	}
	id := &Identity{Email: first(p.conf.EmailAttribute, emailNames), Username: first(p.conf.UsernameAttribute, usernameNames), Name: first(p.conf.NameAttribute, nameNames)}
	if id.Name == "" {
		id.Name = strings.TrimSpace(first("", firstNames) + " " + first("", lastNames))
	}
	var subject saml.NameID
	if a.Subject != nil && a.Subject.NameID != nil {
		subject = *a.Subject.NameID
	}
	if id.Email == "" && subject.Format == string(saml.EmailAddressNameIDFormat) {
		id.Email = subject.Value
	}
	switch {
	case p.conf.UIDAttribute != "":
		id.Subject = first(p.conf.UIDAttribute, nil)
	case subject.Format == string(saml.TransientNameIDFormat):
		return nil, errors.New("saml: the NameID is transient, another one each time: choose a persistent one, or an attribute with GITNESS_SAML_UID_ATTRIBUTE")
	default:
		id.Subject = strings.TrimSpace(subject.Value)
	}
	if id.Subject == "" {
		return nil, errors.New("saml: the answer doesn't tell who the user is")
	}
	return id, nil
}

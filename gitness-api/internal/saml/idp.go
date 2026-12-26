package saml

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/beevik/etree"
	"github.com/crewjam/saml"
	dsig "github.com/russellhaering/goxmldsig"
)

// The addresses of gitness as an identity provider.
const (
	IdentityMetadataPath = "/v1/saml/idp/metadata"
	IdentityLoginPath    = "/v1/saml/idp/sso"
)

// Application is one which signs its users in with gitness.
type Application struct {
	Name, EntityID, ACSURL string
	// NameID is persistent, email or username.
	NameID string
	// Certificate encrypts the assertions, when there's one.
	Certificate string
}

// ReadApplication reads the metadata of an application.
func ReadApplication(text string) (*Application, error) {
	var e saml.EntityDescriptor
	if err := xml.Unmarshal([]byte(text), &e); err != nil || e.EntityID == "" || len(e.SPSSODescriptors) == 0 {
		return nil, errors.New("this isn't the metadata of a service provider")
	}
	a, sp := &Application{EntityID: e.EntityID, NameID: "persistent"}, e.SPSSODescriptors[0]
	other := ""
	for _, x := range sp.AssertionConsumerServices {
		switch {
		case x.Binding == saml.HTTPPostBinding && (a.ACSURL == "" || x.IsDefault != nil && *x.IsDefault):
			a.ACSURL = x.Location
		case x.Binding == saml.HTTPRedirectBinding && other == "": // Keycloak says so for an address which gets both
			other = x.Location
		}
	}
	if a.ACSURL == "" {
		a.ACSURL = other
	}
	if a.ACSURL == "" {
		return nil, errors.New("this service provider can't get an answer with the HTTP-POST binding")
	}
	for _, f := range sp.NameIDFormats {
		if f == saml.PersistentNameIDFormat {
			a.NameID = "persistent"
			break
		}
		if f == saml.EmailAddressNameIDFormat {
			a.NameID = "email"
		}
	}
	for _, k := range sp.KeyDescriptors {
		if k.Use == "encryption" && len(k.KeyInfo.X509Data.X509Certificates) > 0 {
			a.Certificate = strings.TrimSpace(k.KeyInfo.X509Data.X509Certificates[0].Data)
		}
	}
	return a, nil
}

// Check validates an application before it's kept.
func (a *Application) Check() error {
	u, err := url.Parse(a.ACSURL)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("the assertion consumer service must be an http or https address")
	}
	if a.EntityID == "" || len(a.EntityID) > 1024 {
		return errors.New("the entity ID must have 1 to 1024 characters")
	}
	if formats[a.NameID] == "" || a.NameID == "unspecified" {
		return errors.New("the name identifier must be persistent, email or username")
	}
	if a.Certificate != "" {
		if _, err := ReadCertificate(a.Certificate); err != nil {
			return errors.New("the certificate must be in PEM")
		}
	}
	return nil
}

// Person is who signs in to an application.
type Person struct {
	ID, Username, Name, Email string
	Groups                    []string
	// Since is when they signed in to gitness.
	Since time.Time
}

const submit = `document.forms[0].submit()`

var form = template.Must(template.New("saml").Parse(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Signing in…</title></head><body>
<form method="post" action="{{.URL}}"><input type="hidden" name="SAMLResponse" value="{{.SAMLResponse}}"><input type="hidden" name="RelayState" value="{{.RelayState}}">
<noscript><button type="submit">Continue</button></noscript></form><script>` + submit + `</script></body></html>`))

// FormPolicy is the Content-Security-Policy of the page which Answer writes: only its script runs.
var FormPolicy = func() string {
	sum := sha256.Sum256([]byte(submit))
	return "default-src 'none'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; base-uri 'none'; frame-ancestors 'none'"
}()

// IdentityProvider answers the applications. find gives the one of an entity ID, nil when it's unknown.
type IdentityProvider struct {
	idp  *saml.IdentityProvider
	find func(entityID string) (*Application, error)
}

// NewIdentityProvider is made for one request.
func NewIdentityProvider(external string, k *Keys, find func(entityID string) (*Application, error)) *IdentityProvider {
	valid := time.Until(k.Cert.NotAfter)
	p := &IdentityProvider{find: find}
	p.idp = &saml.IdentityProvider{Key: k.Key, Certificate: k.Cert, MetadataURL: address(external + IdentityMetadataPath), SSOURL: address(external + IdentityLoginPath), ServiceProviderProvider: p, ResponseFormTemplate: form,
		SignatureMethod: dsig.RSASHA256SignatureMethod, ValidDuration: &valid, NameIDFormats: []saml.NameIDFormat{saml.PersistentNameIDFormat, saml.EmailAddressNameIDFormat, saml.UnspecifiedNameIDFormat}}
	return p
}

// Describe is the metadata of gitness, for the applications.
func (p *IdentityProvider) Describe() *saml.EntityDescriptor { return daily(p.idp.Metadata()) }

// GetServiceProvider is asked by the library.
func (p *IdentityProvider) GetServiceProvider(_ *http.Request, id string) (*saml.EntityDescriptor, error) {
	a, err := p.find(id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, os.ErrNotExist
	}
	sp := saml.SPSSODescriptor{SSODescriptor: saml.SSODescriptor{NameIDFormats: []saml.NameIDFormat{formats[a.NameID]}, RoleDescriptor: saml.RoleDescriptor{ProtocolSupportEnumeration: "urn:oasis:names:tc:SAML:2.0:protocol"}},
		AssertionConsumerServices: []saml.IndexedEndpoint{{Binding: saml.HTTPPostBinding, Location: a.ACSURL, Index: 0}}}
	if a.Certificate != "" {
		c, err := ReadCertificate(a.Certificate)
		if err != nil {
			return nil, err
		}
		sp.KeyDescriptors = []saml.KeyDescriptor{{Use: "encryption", KeyInfo: keyInfo(c)}}
	}
	return &saml.EntityDescriptor{EntityID: a.EntityID, SPSSODescriptors: []saml.SPSSODescriptor{sp}}, nil
}

// Request is a sign-in asked by an application. It's kept while the user signs in to gitness.
type Request struct {
	XML     []byte    `json:"x"`
	Relay   string    `json:"r"`
	At      time.Time `json:"a"`
	Force   bool      `json:"f"` // the user has to sign in again
	Passive bool      `json:"p"` // without showing anything
	// EntityID is the application.
	EntityID string `json:"e"`
}

// ErrUnknown is an application which isn't registered.
var ErrUnknown = errors.New("saml: unknown application")

func known(err error) error {
	if errors.Is(err, saml.ErrUnknownServiceProvider) {
		return ErrUnknown
	}
	return err
}

// unsigned takes the signature of a request away. Anyone may write a request, signed or not: it only leads to
// the address which an administrator registered. So nobody has to give the certificate which signs them.
func unsigned(text []byte) ([]byte, error) {
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(text); err != nil {
		return nil, err
	}
	root := doc.Root()
	if root == nil {
		return nil, errors.New("saml: the request is empty")
	}
	for _, x := range root.ChildElements() {
		if x.Tag == "Signature" && x.NamespaceURI() == dsig.Namespace {
			root.RemoveChild(x)
		}
	}
	return doc.WriteToBytes()
}

// Read checks what an application sent with the browser of the user.
func (p *IdentityProvider) Read(r *http.Request) (*Request, error) {
	sent, err := saml.NewIdpAuthnRequest(p.idp, r)
	if err != nil {
		return nil, err
	}
	text, err := unsigned(sent.RequestBuffer)
	if err != nil {
		return nil, err
	}
	req := &saml.IdpAuthnRequest{IDP: p.idp, HTTPRequest: r, RelayState: sent.RelayState, RequestBuffer: text, Now: sent.Now}
	if err := req.Validate(); err != nil {
		return nil, known(err)
	}
	yes := func(b *bool) bool { return b != nil && *b }
	return &Request{XML: req.RequestBuffer, Relay: req.RelayState, At: req.Now, Force: yes(req.Request.ForceAuthn), Passive: yes(req.Request.IsPassive), EntityID: req.Request.Issuer.Value}, nil
}

func (p *IdentityProvider) again(r *http.Request, q *Request) (*saml.IdpAuthnRequest, error) {
	req := &saml.IdpAuthnRequest{IDP: p.idp, HTTPRequest: r, RelayState: q.Relay, RequestBuffer: q.XML, Now: q.At}
	if err := req.Validate(); err != nil { // the application may have changed since
		return nil, known(err)
	}
	req.Now = time.Now()
	return req, nil
}

// Refuse tells the application that the user would have to do something, which it doesn't want.
func (p *IdentityProvider) Refuse(w http.ResponseWriter, r *http.Request, q *Request) error {
	req, err := p.again(r, q)
	if err != nil {
		return err
	}
	return p.idp.SendErrorResponse(w, req, &saml.StatusError{TopLevel: saml.StatusResponder, SecondLevel: saml.StatusNoPassive})
}

// Answer writes the page which sends the user back to the application, with a signed assertion.
func (p *IdentityProvider) Answer(w http.ResponseWriter, r *http.Request, q *Request, who Person) error {
	req, err := p.again(r, q)
	if err != nil {
		return err
	}
	a, err := p.find(q.EntityID)
	if err != nil {
		return err
	}
	if a == nil {
		return ErrUnknown
	}
	if err := (saml.DefaultAssertionMaker{}).MakeAssertion(req, session(a, who)); err != nil {
		return err
	}
	// The library writes the address of the proxy: some applications would refuse it.
	for i := range req.Assertion.Subject.SubjectConfirmations {
		if d := req.Assertion.Subject.SubjectConfirmations[i].SubjectConfirmationData; d != nil {
			d.Address = ""
		}
	}
	for i := range req.Assertion.AuthnStatements {
		req.Assertion.AuthnStatements[i].SubjectLocality = nil
	}
	return req.WriteResponse(w)
}

func session(a *Application, who Person) *saml.Session {
	s := &saml.Session{CreateTime: who.Since, NameID: map[string]string{"persistent": who.ID, "email": who.Email, "username": who.Username}[a.NameID], NameIDFormat: string(formats[a.NameID])}
	first, last, _ := strings.Cut(strings.TrimSpace(who.Name), " ")
	add := func(name string, values ...string) {
		x := saml.Attribute{FriendlyName: name, Name: name, NameFormat: "urn:oasis:names:tc:SAML:2.0:attrname-format:basic"}
		for _, v := range values {
			if v != "" {
				x.Values = append(x.Values, saml.AttributeValue{Type: "xs:string", Value: v})
			}
		}
		if len(x.Values) > 0 {
			s.CustomAttributes = append(s.CustomAttributes, x)
		}
	}
	add("username", who.Username)
	add("email", who.Email)
	add("name", who.Name)
	add("first_name", first)
	add("last_name", strings.TrimSpace(last))
	add("groups", who.Groups...)
	return s
}

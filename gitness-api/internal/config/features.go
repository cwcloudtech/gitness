package config

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Features configures the sign-in providers, the second factor and the assistant.
type Features struct {
	// OTPKeyBase is GitLab's otp_key_base (gitlab-secrets.json): with it, the
	// authenticator apps registered in GitLab still work.
	OTPKeyBase string

	// Signup opens or closes the sign-up, nil to follow GitLab's settings.
	Signup *bool
	// NoIndex asks the search engines not to index the instance, until an administrator chooses.
	NoIndex bool

	OIDC           []OIDCProvider
	OIDCAutoCreate bool
	// SAML is the SAML 2.0 provider, nil without one.
	SAML *SAMLProvider

	// AITokenTTL is the life of the assistant's temporary token, revoked after each answer.
	AITokenTTL time.Duration
	// AICodeTokenTTL is the life of the token given to a code harness, which revokes it when its work is done.
	AICodeTokenTTL time.Duration
	// AIAllowPrivate lets the AI subscriptions reach private addresses (a gateway or a
	// local model). The link-local ones are always refused.
	AIAllowPrivate bool
	// S3AllowPrivate is the same for the object storages of the groups and of the projects.
	S3AllowPrivate bool
	// PagesURL is the address of the websites which the jobs publish: https://pages.example.com gives
	// https://acme.pages.example.com/shop. Empty: they aren't served.
	PagesURL string
	// PagesInPath has them all on one host: https://pages.example.com/acme/shop.
	PagesInPath bool
	// PackageSize is the largest file of a package, in bytes.
	PackageSize int64
	// ScionCache is where the packs which were read in the buckets are kept, and ScionCacheSize how many bytes at most.
	ScionCache     string
	ScionCacheSize int64
	// ScionFrames is how many bytes of compressed files are kept there at most, for the clients.
	ScionFrames int64

	// Audit records who changed what, AuditDays is how long it's kept (0: for ever).
	Audit     bool
	AuditDays int
	// IPGuard records the addresses of the visitors and refuses the banned ones.
	IPGuard bool
	// Geo asks ip-api.com and ipinfo.io where the addresses are.
	Geo         bool
	IPInfoToken string
	// DiscordToken ("id/token") gives the notices of the instance to Discord when the administration doesn't.
	DiscordToken string
}

// OIDCProvider is a sign-in provider: Google and Keycloak speak OIDC, GitHub OAuth2 only.
type OIDCProvider struct {
	ID, Name               string
	ClientID, ClientSecret string
	// Issuer is the OIDC issuer, or GitHub's address.
	Issuer string
	// APIURL is GitHub's API.
	APIURL string
	// Identity is the provider's name in GitLab's identities table.
	Identity string
	// UIDField is the claim which identifies a user, GitLab's uid_field.
	UIDField string
	// Groups restricts the sign-in to the members of these groups (the groups claim).
	Groups []string
}

// SAMLProvider is the SAML 2.0 identity provider of the sign-in, with the settings of GitLab.
type SAMLProvider struct {
	Name string
	// Identity is the provider's name in GitLab's identities table.
	Identity string
	// MetadataURL describes the provider. Without it: EntityID, SSOURL and Certificate.
	MetadataURL, EntityID, SSOURL, Certificate string
	// Issuer is the name of gitness for the provider, GitLab's issuer.
	Issuer string
	// NameIDFormat is persistent, email or unspecified.
	NameIDFormat string
	// UIDAttribute identifies a user, instead of the NameID.
	UIDAttribute string
	// EmailAttribute and the next ones replace the usual names.
	EmailAttribute, UsernameAttribute, NameAttribute, GroupsAttribute string
	// Groups restricts the sign-in to the members of these groups.
	Groups []string
	// AutoCreate creates the account of a new user, AutoLink links an existing one by its e-mail address.
	AutoCreate, AutoLink bool
}

func loadSAML() *SAMLProvider {
	const prefix = "GITNESS_SAML_"
	p := &SAMLProvider{Name: Env(prefix+"NAME", "SAML"), Identity: Env(prefix+"IDENTITY", "saml"), MetadataURL: Env(prefix+"IDP_METADATA_URL", ""), EntityID: Env(prefix+"IDP_ENTITY_ID", ""), SSOURL: Env(prefix+"IDP_SSO_URL", ""),
		Certificate: Env(prefix+"IDP_CERT", ""), Issuer: Env(prefix+"ISSUER", strings.TrimRight(Env("GITNESS_EXTERNAL_URL", "http://localhost:3000"), "/")), NameIDFormat: Env(prefix+"NAME_ID_FORMAT", "persistent"),
		UIDAttribute: Env(prefix+"UID_ATTRIBUTE", ""), EmailAttribute: Env(prefix+"EMAIL_ATTRIBUTE", ""), UsernameAttribute: Env(prefix+"USERNAME_ATTRIBUTE", ""), NameAttribute: Env(prefix+"NAME_ATTRIBUTE", ""),
		GroupsAttribute: Env(prefix+"GROUPS_ATTRIBUTE", "groups"), Groups: EnvList(prefix + "GROUPS"), AutoCreate: EnvBool(prefix+"AUTO_CREATE", false), AutoLink: EnvBool(prefix+"AUTO_LINK", false)}
	if p.MetadataURL+p.EntityID+p.SSOURL+p.Certificate == "" {
		return nil
	}
	return p
}

func loadFeatures() Features {
	f := Features{
		OTPKeyBase:     Env("GITNESS_OTP_KEY_BASE", ""),
		OIDCAutoCreate: EnvBool("GITNESS_OIDC_AUTO_CREATE", false),
		SAML:           loadSAML(),
		AITokenTTL:     time.Duration(max(EnvInt("GITNESS_AI_TOKEN_TTL_MINUTES", 120), 1)) * time.Minute,
		AICodeTokenTTL: time.Duration(max(EnvInt("GITNESS_AI_CODE_TOKEN_TTL_MINUTES", 48*60), 1)) * time.Minute,
		AIAllowPrivate: EnvBool("GITNESS_AI_ALLOW_PRIVATE_NETWORK", true),
		S3AllowPrivate: EnvBool("GITNESS_SCION_S3_ALLOW_PRIVATE_NETWORK", true),
		PagesURL:       strings.ToLower(strings.TrimRight(Env("GITNESS_PAGES_URL", ""), "/")),
		PagesInPath:    EnvBool("GITNESS_PAGES_NAMESPACE_IN_PATH", false),
		PackageSize:    int64(max(EnvInt("GITNESS_PACKAGE_MAX_MB", 5120), 1)) << 20,
		ScionCache:     Env("GITNESS_SCION_CACHE_PATH", filepath.Join(os.TempDir(), "gitness-scion-cache")),
		ScionCacheSize: int64(EnvInt("GITNESS_SCION_CACHE_MB", 2048)) << 20,
		ScionFrames:    int64(EnvInt("GITNESS_SCION_ZSTD_CACHE_MB", 1024)) << 20,
		Audit:          EnvBool("GITNESS_AUDIT_ENABLED", true),
		AuditDays:      EnvInt("GITNESS_AUDIT_RETENTION_DAYS", 365),
		IPGuard:        EnvBool("GITNESS_IP_GUARD_ENABLED", true),
		Geo:            EnvBool("GITNESS_GEO_ENRICH_ENABLED", true),
		IPInfoToken:    Env("GITNESS_IPINFO_TOKEN", ""),
		DiscordToken:   Env("DISCORD_TOKEN", ""),
		NoIndex:        EnvBool("GITNESS_NOINDEX", true),
	}
	if Env("GITNESS_SIGNUP_ENABLED", "") != "" {
		open := EnvBool("GITNESS_SIGNUP_ENABLED", false)
		f.Signup = &open
	}
	add := func(p OIDCProvider, prefix string) {
		p.ClientID, p.ClientSecret = Env(prefix+"CLIENT_ID", ""), Env(prefix+"CLIENT_SECRET", "")
		p.Name, p.Identity = Env(prefix+"NAME", p.Name), Env(prefix+"IDENTITY", p.Identity)
		p.Issuer, p.APIURL = strings.TrimRight(p.Issuer, "/"), strings.TrimRight(p.APIURL, "/")
		p.UIDField = Env(prefix+"UID_FIELD", "sub")
		p.Groups = EnvList(prefix + "GROUPS")
		if p.ClientID != "" && p.Issuer != "" {
			f.OIDC = append(f.OIDC, p)
		}
	}
	add(OIDCProvider{ID: "google", Name: "Google", Identity: "google_oauth2", Issuer: Env("GITNESS_OIDC_GOOGLE_ISSUER", "https://accounts.google.com")}, "GITNESS_OIDC_GOOGLE_")
	add(OIDCProvider{ID: "github", Name: "GitHub", Identity: "github", Issuer: Env("GITNESS_OIDC_GITHUB_URL", "https://github.com"),
		APIURL: Env("GITNESS_OIDC_GITHUB_API_URL", "https://api.github.com")}, "GITNESS_OIDC_GITHUB_")
	add(OIDCProvider{ID: "keycloak", Name: "Keycloak", Identity: "openid_connect", Issuer: Env("GITNESS_OIDC_KEYCLOAK_ISSUER", "")}, "GITNESS_OIDC_KEYCLOAK_")
	return f
}

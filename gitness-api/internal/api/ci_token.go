package api

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"gitness-api/internal/ci"
	"gitness-api/internal/core"
)

// The id_tokens of the jobs: signed with GitLab's own key, so that the clouds which trust
// this server still do after the migration.

func parseKey(text string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, errors.New("the signing key of the jobs isn't a PEM")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("the signing key of the jobs isn't an RSA key")
	}
	return key, nil
}

// signingKey reads the key, and makes one when there's none.
func (s *API) jobKey(ctx context.Context) (*rsa.PrivateKey, error) {
	type row struct {
		ID        int64
		Value, IV *string
	}
	read := func() (*row, error) {
		return core.Row[row](ctx, s.Pool, `SELECT id, encrypted_ci_jwt_signing_key AS value, encrypted_ci_jwt_signing_key_iv AS iv FROM application_settings ORDER BY id DESC LIMIT 1`)
	}
	r, err := read()
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errors.New("the application has no settings")
	}
	if r.Value == nil || *r.Value == "" {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, err
		}
		value, iv := s.Box.SealGCM(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})))
		if _, err := s.Pool.Exec(ctx, `UPDATE application_settings SET encrypted_ci_jwt_signing_key = $2, encrypted_ci_jwt_signing_key_iv = $3 WHERE id = $1 AND coalesce(encrypted_ci_jwt_signing_key, '') = ''`, r.ID, value, iv); err != nil {
			return nil, err
		}
		if r, err = read(); err != nil { // another instance may have been faster
			return nil, err
		}
	}
	text, err := s.Box.OpenGCM(*r.Value, core.Deref(r.IV))
	if err != nil {
		return nil, fmt.Errorf("signing key of the jobs: %w", err)
	}
	return parseKey(text)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func jwk(k *rsa.PublicKey) M {
	e, n := b64(big.NewInt(int64(k.E)).Bytes()), b64(k.N.Bytes())
	sum := sha256.Sum256([]byte(`{"e":"` + e + `","kty":"RSA","n":"` + n + `"}`))
	return M{"kty": "RSA", "kid": b64(sum[:]), "e": e, "n": n, "use": "sig", "alg": "RS256"}
}

func signJWT(k *rsa.PrivateKey, claims M) (string, error) {
	head, err := json.Marshal(M{"alg": "RS256", "typ": "JWT", "kid": jwk(&k.PublicKey)["kid"]})
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	text := b64(head) + "." + b64(body)
	sum := sha256.Sum256([]byte(text))
	sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
	return text + "." + b64(sig), err
}

// idTokens are the variables of id_tokens: in the configuration.
func (s *API) idTokens(ctx context.Context, run *ciRun, b *build, l varList) (varList, error) {
	want := b.conf().IDTokens
	if len(want) == 0 {
		return nil, nil
	}
	key, err := s.jobKey(ctx)
	if err != nil {
		return nil, err
	}
	p, pipe, u := run.project, run.pipe, run.user
	vars := l.expanded().hash()
	refType, refPath := "branch", run.refPath()
	if pipe.Tag {
		refType = "tag"
	}
	source := p
	if run.mr != nil && run.mr.SourceProjectID != nil {
		if x, err := s.ProjectByID(ctx, *run.mr.SourceProjectID); err != nil {
			return nil, err
		} else if x != nil {
			source = x
		}
	}
	of := func(prefix string, p *core.Project) M {
		return M{prefix + "project_id": fmt.Sprint(p.ID), prefix + "project_path": p.FullPath, prefix + "namespace_id": fmt.Sprint(p.NamespaceID), prefix + "namespace_path": p.NamespacePath}
	}
	now := time.Now()
	claims := merge(M{"iss": s.Cfg.ExternalURL, "iat": now.Unix(), "nbf": now.Add(-5 * time.Second).Unix(), "exp": now.Add(time.Duration(max(300, core.Deref(b.Timeout))) * time.Second).Unix(),
		"pipeline_id": fmt.Sprint(pipe.ID), "pipeline_source": pipe.source(), "job_id": fmt.Sprint(b.ID), "ref": run.sourceRef(), "ref_type": refType, "ref_path": refPath, "ref_protected": fmt.Sprint(b.Protected), "sha": pipe.SHA, "project_visibility": core.VisibilityName(p.VisibilityLevel),
		"runner_id": b.RunnerID, "runner_environment": "self-hosted", "ci_config_ref_uri": vars["CI_CONFIG_REF_URI"], "ci_config_sha": pipe.SHA}, of("", source))
	claims = merge(merge(claims, of("job_", p)), of("source_", source))
	if u != nil {
		level, err := s.ProjectAccess(ctx, u, source)
		if err != nil {
			return nil, err
		}
		claims["user_id"], claims["user_login"], claims["user_email"] = fmt.Sprint(u.ID), u.Username, u.Email
		if name := map[int]string{10: "guest", 15: "planner", 20: "reporter", 30: "developer", 40: "maintainer", 50: "owner"}[level]; name != "" {
			claims["user_access_level"] = name
		}
	}
	if b.Environment != nil {
		protected, err := core.One[bool](ctx, s.Pool, `SELECT EXISTS (SELECT 1 FROM protected_environments WHERE project_id = $1 AND name = $2)`, p.ID, *b.Environment)
		if err != nil {
			return nil, err
		}
		action := b.conf().Options.at("environment").str("action")
		if action == "" {
			action = "start"
		}
		claims["environment"], claims["environment_protected"], claims["deployment_tier"], claims["environment_action"] = *b.Environment, fmt.Sprint(protected), tierOf(b.conf().Options, *b.Environment), action
	}
	parts, err := core.Col[string](ctx, s.Pool, `SELECT unnest(id_token_sub_claim_components)::text FROM project_ci_cd_settings WHERE project_id = $1`, p.ID)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		parts = []string{"project_path", "ref_type", "ref"}
	}
	sub := []string{}
	for _, c := range parts {
		if v := jsonText(claims[c]); v != "" {
			sub = append(sub, c+":"+v)
		}
	}
	claims["sub"] = strings.Join(sub, ":")
	names := make([]string, 0, len(want))
	for n := range want {
		names = append(names, n)
	}
	slices.Sort(names)
	out := varList{}
	for _, n := range names {
		m, _ := want[n].(map[string]any)
		c := merge(claims, M{"jti": newUUID()})
		if list, ok := m["aud"].([]any); ok {
			aud := []string{}
			for _, a := range list {
				aud = append(aud, ci.Expand(jsonText(a), vars, false))
			}
			c["aud"] = aud
		} else {
			c["aud"] = ci.Expand(jsonText(m["aud"]), vars, false)
		}
		token, err := signJWT(key, c)
		if err != nil {
			return nil, err
		}
		out = append(out, ciVar{Key: n, Value: token, Masked: true, Raw: true})
	}
	return out, nil
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// idTokenRoutes adds what those who receive the id_tokens read to check them.
func (s *API) idTokenRoutes() {
	const tag = "Job tokens"
	s.Add("GET", "/.well-known/openid-configuration", tag, "Describe the issuer of the id_tokens", "", "", func(c *C) error {
		return c.OK(M{"issuer": s.Cfg.ExternalURL, "jwks_uri": s.Cfg.ExternalURL + "/oauth/discovery/keys", "response_types_supported": []string{"id_token"}, "subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{"RS256"}, "scopes_supported": []string{"openid"},
			"claims_supported": []string{"iss", "sub", "aud", "exp", "iat", "jti", "project_path", "ci_config_ref_uri", "ref_path", "sha", "environment"}})
	})
	keys := func(c *C) error {
		k, err := s.jobKey(c.R.Context())
		if err != nil {
			return err
		}
		return c.OK(M{"keys": []M{jwk(&k.PublicKey)}})
	}
	s.Add("GET", "/oauth/discovery/keys", tag, "List the public keys of the id_tokens", "", "", keys)
	s.Add("GET", "/-/jwks", tag, "List the public keys of the id_tokens", "", "", keys)
}

package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
	"gitness-api/internal/openapi"
	"gitness-api/internal/telemetry"
)

// SystemRoutes adds the probes, the metrics, the public configuration and the documentation.
func (s *API) SystemRoutes(metrics http.Handler, samples func() ([]telemetry.Sample, error)) {
	const tag = "System"
	text := func(c *C, status int, body string) error {
		c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
		c.W.WriteHeader(status)
		_, _ = io.WriteString(c.W, body)
		return nil
	}
	ready := func(c *C) error {
		ctx, cancel := context.WithTimeout(c.R.Context(), 3*time.Second)
		defer cancel()
		if err := s.Pool.Ping(ctx); err != nil {
			slog.Warn("not ready", "error", err)
			return c.JSON(503, M{"status": "failed", "database": "failed"})
		}
		return c.OK(M{"status": "ok", "database": "ok"})
	}
	s.Add("GET", "/v1/config", tag, "What the sign-in page needs to know", "", "Config", func(c *C) error {
		set, err := s.SignInSettings(c.R.Context())
		if err != nil {
			return err
		}
		providers := []M{}
		for _, p := range s.oidcProviders(set) {
			providers = append(providers, M{"id": p.ID, "name": p.Name})
		}
		mail, err := s.MailReady(c.R.Context())
		if err != nil {
			return err
		}
		l, err := s.look(c.R.Context())
		if err != nil {
			return err
		}
		return c.OK(M{"version": s.Cfg.Version, "appearance": l.public(), "noindex": s.noindex(l), "mail_enabled": mail, "password_reset": mail && set.PasswordAuthenticationEnabledForWeb, "signup_enabled": set.SignupOpen(mail), "password_enabled": set.PasswordAuthenticationEnabledForWeb, "oidc": providers, "saml": s.samlView(set)})
	})
	s.Add("GET", "/v1/health", tag, "Healthcheck", "", "Health", func(c *C) error { return c.OK(M{"status": "ok"}) })
	s.Add("GET", "/v1/manifest", tag, "Version of the deployed image", "", "Manifest", func(c *C) error {
		m := M{}
		if raw, err := os.ReadFile(s.Cfg.ManifestPath); err == nil {
			if err := json.Unmarshal(raw, &m); err != nil {
				return err
			}
		}
		if m["version"] == nil {
			m["version"] = s.Cfg.Version
		}
		return c.OK(m)
	})
	s.Add("GET", "/-/health", tag, "The process answers", "", "Text", func(c *C) error { return text(c, 200, "gitness OK") })
	s.Add("GET", "/-/liveness", tag, "The process answers", "", "Health", func(c *C) error { return c.OK(M{"status": "ok"}) })
	s.Add("GET", "/-/readiness", tag, "The database answers too, else 503", "", "Health", ready)
	s.Add("GET", "/metrics", tag, "Prometheus metrics", "", "Text", func(c *C) error {
		metrics.ServeHTTP(c.W, c.R)
		return nil
	})
	const filters = "search string A part of the name or of the description\nlabels string[] Only the series with these labels, written name=value. Several values of a label: any of them"
	s.Add("GET", "/v1/admin/metrics", tag, "The Prometheus metrics, series by series. Each instance has its own: these are those of the one which answers", filters, "Metric[]", s.admin(func(c *C, _ *core.User) error {
		list, err := samples()
		if err != nil {
			return err
		}
		return httpx.Slice(c, telemetry.Match(list, c.P.Str("search"), c.P.List("labels")))
	}))
	s.Add("GET", "/v1/admin/metrics/labels", tag, "The labels of the metrics, with their values", "search string A part of name=value", "MetricLabel[]", s.admin(func(c *C, _ *core.User) error {
		list, err := samples()
		if err != nil {
			return err
		}
		return httpx.Slice(c, telemetry.LabelValues(list, c.P.Str("search")))
	}))
	s.Add("GET", "/openapi.json", tag, "This documentation, in OpenAPI 3", "", "object", func(c *C) error {
		if c.W.Header().Get("Access-Control-Allow-Origin") == "" {
			c.W.Header().Set("Access-Control-Allow-Origin", "*") // it's public: a site of documentation shows it
		}
		routes := make([]openapi.Route, 0, len(s.docs))
		for _, d := range s.docs {
			path := d.Path
			if !rooted(path) {
				path = "/api/v4" + path
			}
			routes = append(routes, openapi.Route{Method: d.Method, Path: path, Tag: d.Tag, Summary: d.Summary, Params: d.Params, Returns: d.Returns})
		}
		return c.OK(openapi.Build(routes, s.Cfg.Version))
	})
	s.Add("GET", "/", tag, "Swagger UI", "", "Text", func(c *C) error {
		c.W.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(c.W, openapi.Page)
		return nil
	})
}

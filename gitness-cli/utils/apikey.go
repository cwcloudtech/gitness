// Package utils is what the MCP server and the web agent share.
package utils

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
)

// APIKeyHeader carries the API key of the web agent and of the MCP server.
const APIKeyHeader = "X-Api-Key" // #nosec G101 -- the name of a header

// Serve listens on an address. A client can't keep a connection by sending its headers slowly.
func Serve(addr string, handler http.Handler) error {
	return (&http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}).ListenAndServe()
}

// APIKeyMiddleware requires apiKey in the X-Api-Key header, or as "Authorization: Bearer", on every path but
// openPaths. A blank apiKey means no authentication.
func APIKeyMiddleware(next http.Handler, apiKey string, openPaths ...string) http.Handler {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return next
	}
	want := sha256.Sum256([]byte(apiKey)) // hashed: constant length
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slices.Contains(openPaths, r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		key := strings.TrimSpace(r.Header.Get(APIKeyHeader))
		if scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " "); key == "" && ok && strings.EqualFold(scheme, "Bearer") {
			key = strings.TrimSpace(token)
		}
		got := sha256.Sum256([]byte(key))
		if subtle.ConstantTimeCompare(got[:], want[:]) == 1 {
			next.ServeHTTP(w, r)
			return
		}
		reason := "invalid"
		if key == "" {
			reason = "missing"
		}
		WriteJSON(w, http.StatusUnauthorized, map[string]any{"status": "error", "message": reason + " " + APIKeyHeader + " header", "usage": map[string]any{}})
	})
}

// CorsMiddleware lets the pages of the allowed origins call the server.
func CorsMiddleware(next http.Handler, allowedOrigins []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			switch {
			case slices.Contains(allowedOrigins, "*"):
				w.Header().Set("Access-Control-Allow-Origin", "*")
			case slices.Contains(allowedOrigins, origin):
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Add("Vary", "Origin")
			}
		}
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Api-Key")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// WriteJSON answers with a JSON body.
func WriteJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

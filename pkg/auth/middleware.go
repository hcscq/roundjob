package auth

import (
	"crypto/subtle"
	"net/http"
	"net/url"
	"strings"
)

// CORSConfig configures strict origin validation.
// When AllowedOrigins is empty, cross-origin requests receive no Access-Control-Allow-* headers.
type CORSConfig struct {
	AllowedOrigins   []string
	AllowCredentials bool
}

// CORSMiddleware enforces strict CORS allowlisting without reflecting arbitrary Origins.
func CORSMiddleware(cfg CORSConfig) func(http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(cfg.AllowedOrigins))
	for _, orig := range cfg.AllowedOrigins {
		if norm := normalizeOrigin(orig); norm != "" {
			allowed[norm] = struct{}{}
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := normalizeOrigin(r.Header.Get("Origin"))
			if origin != "" {
				w.Header().Add("Vary", "Origin")
				if _, ok := allowed[origin]; ok {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
					w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-CSRF-Token")
					if cfg.AllowCredentials {
						w.Header().Set("Access-Control-Allow-Credentials", "true")
					}
					if r.Method == http.MethodOptions {
						w.WriteHeader(http.StatusNoContent)
						return
					}
				} else if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CSRFConfig configures Origin/Referer + double-submit CSRF token protection for Cookie sessions.
type CSRFConfig struct {
	Enabled        bool
	PublicBaseURL  string
	AllowedOrigins []string
	Sessions       *SessionManager
}

// CSRFMiddleware enforces Origin/Referer and X-CSRF-Token checks whenever a request
// is authenticated via AuthModeCookie and performs a state-changing HTTP method.
// Bearer token requests bypass CSRF checks.
func CSRFMiddleware(cfg CSRFConfig) func(http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(cfg.AllowedOrigins)+1)
	if base := normalizeOrigin(cfg.PublicBaseURL); base != "" {
		allowed[base] = struct{}{}
	}
	for _, orig := range cfg.AllowedOrigins {
		if norm := normalizeOrigin(orig); norm != "" {
			allowed[norm] = struct{}{}
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !cfg.Enabled || isSafeMethod(r.Method) {
				next.ServeHTTP(w, r)
				return
			}
			p, ok := PrincipalFromContext(r.Context())
			if !ok || p.AuthMode != AuthModeCookie {
				next.ServeHTTP(w, r)
				return
			}

			if !isAllowedRequestOrigin(r, allowed) {
				writeJSONError(w, http.StatusForbidden, "csrf origin mismatch")
				return
			}
			if cfg.Sessions != nil {
				cookieTok, ok := cfg.Sessions.CSRFCookieValue(r)
				headerTok := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
				if !ok || headerTok == "" || subtle.ConstantTimeCompare([]byte(cookieTok), []byte(headerTok)) != 1 {
					writeJSONError(w, http.StatusForbidden, "invalid csrf token")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func isSafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	default:
		return false
	}
}

func isAllowedRequestOrigin(r *http.Request, allowed map[string]struct{}) bool {
	origin := normalizeOrigin(r.Header.Get("Origin"))
	if origin == "" {
		ref := strings.TrimSpace(r.Header.Get("Referer"))
		if ref != "" {
			origin = normalizeOrigin(ref)
		}
	}
	if origin == "" {
		return false
	}
	if _, ok := allowed[origin]; ok {
		return true
	}
	reqOrigin := requestSelfOrigin(r)
	return reqOrigin != "" && origin == reqOrigin
}

func requestSelfOrigin(r *http.Request) string {
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		return ""
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	return normalizeOrigin(scheme + "://" + host)
}

func normalizeOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":"` + strings.ReplaceAll(msg, `"`, `\"`) + `"}`))
}

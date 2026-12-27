package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// middleware wraps a handler with extra behavior. To add a feature that applies
// to every request, write one of these and add it to the chain in server.go.
type middleware func(http.Handler) http.Handler

// chain applies middleware so that the first one listed runs first.
func chain(h http.Handler, mws ...middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// logRequests logs every request. Health checks are logged at debug level.
// Query strings are left out because they often carry tokens.
func logRequests(logger *slog.Logger) middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rw := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			level := slog.LevelInfo
			if r.URL.Path == "/health" {
				level = slog.LevelDebug
			}
			// Deferred, because the proxy panics when a client disconnects early.
			defer func() {
				logger.Log(r.Context(), level, "Request completed",
					"method", r.Method,
					"path", r.URL.Path,
					"remote_addr", r.RemoteAddr,
					"user_agent", r.UserAgent(),
					"request_host", r.Host,
					"status_code", rw.statusCode,
					"duration_ms", time.Since(start).Milliseconds(),
				)
			}()
			next.ServeHTTP(rw, r)
		})
	}
}

// basicAuth requires a username and password for everything except /health.
// It does nothing when no user is configured.
func basicAuth(user, password string) middleware {
	return func(next http.Handler) http.Handler {
		if user == "" {
			return next
		}
		// Hashing gives equal lengths, so the comparison leaks nothing.
		wantUser, wantPassword := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(password))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/health" {
				next.ServeHTTP(w, r)
				return
			}
			u, p, _ := r.BasicAuth()
			gotUser, gotPassword := sha256.Sum256([]byte(u)), sha256.Sum256([]byte(p))
			if subtle.ConstantTimeCompare(gotUser[:], wantUser[:])&
				subtle.ConstantTimeCompare(gotPassword[:], wantPassword[:]) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="dyn-proxy-go", charset="UTF-8"`)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			r.Header.Del("Authorization") // Never show the proxy's password to backends
			next.ServeHTTP(w, r)
		})
	}
}

// securityHeaders protects the proxy's own pages. It is not applied to proxied
// responses, since backends set their own policies.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// responseWriter captures the status code for logging.
type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	if strings.HasPrefix(rw.Header().Get("Content-Type"), "text/event-stream") {
		// Event streams stay open on purpose; the server timeouts would cut them.
		rc := http.NewResponseController(rw.ResponseWriter)
		_ = rc.SetReadDeadline(time.Time{})
		_ = rc.SetWriteDeadline(time.Time{})
	}
	rw.ResponseWriter.WriteHeader(code)
}

// Unwrap gives http.ResponseController access to the original writer, which
// WebSocket upgrades and streaming need.
func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

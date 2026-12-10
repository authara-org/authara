package middleware

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/authara-org/authara/internal/http/kit/csrf"
	"github.com/authara-org/authara/internal/http/kit/httpctx"
	"github.com/authara-org/authara/internal/http/kit/requesterror"
	"github.com/authara-org/authara/internal/http/kit/response"
)

var (
	ErrCSRFCookieMissing = errors.New("csrf cookie token missing")
	ErrCSRFTokenMissing  = errors.New("csrf token missing in request")
	ErrCSRFTokenInvalid  = errors.New("csrf token invalid")
)

func validateCSRF(r *http.Request) error {
	c, err := r.Cookie(csrf.CookieName)
	if err != nil || c.Value == "" {
		return ErrCSRFCookieMissing
	}

	reqTok := r.Header.Get("X-CSRF-Token")
	if reqTok == "" {
		_ = r.ParseForm()
		reqTok = r.FormValue("csrf_token")
	}

	if reqTok == "" {
		return ErrCSRFTokenMissing
	}

	if subtle.ConstantTimeCompare([]byte(reqTok), []byte(c.Value)) != 1 {
		return ErrCSRFTokenInvalid
	}

	return nil
}

func RequireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := validateCSRF(r); err != nil {
			_ = requesterror.Render(nil, w, r, http.StatusForbidden, "Security check failed. Please refresh and try again.")
			return
		}

		next.ServeHTTP(w, r)
	})
}

func RequireAPICSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if transport, ok := httpctx.AuthenticationTransport(r.Context()); ok && transport == httpctx.AuthTransportBearer {
			next.ServeHTTP(w, r)
			return
		}
		if err := validateCSRF(r); err != nil {
			response.ErrorJSON(
				w,
				http.StatusForbidden,
				response.CodeForbidden,
				"CSRF validation failed",
			)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func RequirePublicAPICSRF(next http.Handler) http.Handler {
	requireCSRF := RequireAPICSRF(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("session_transport") == "token" {
			next.ServeHTTP(w, r)
			return
		}
		requireCSRF.ServeHTTP(w, r)
	})
}

// RequireSameOriginForm rejects browser requests from another origin before
// reading forms that contain installation or staff enrollment credentials.
func RequireSameOriginForm(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		site := r.Header.Get("Sec-Fetch-Site")
		if site == "cross-site" || site == "same-site" {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		// With Referrer-Policy: no-referrer, a same-origin browser form may
		// serialize Origin as null. Require the browser's same-origin
		// metadata in that case, and still run the CSRF middleware.
		if origin := r.Header.Get("Origin"); origin != "" && !(origin == "null" && site == "same-origin") {
			u, err := url.Parse(origin)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !strings.EqualFold(u.Host, r.Host) || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

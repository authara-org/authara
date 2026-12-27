package http

import (
	"context"
	"net/http"
	"strings"

	"github.com/authara-org/authara/internal/http/kit/redirect"
)

const installationSetupPath = "/auth/setup"

func installationSetupGate(state func(context.Context) (string, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path
			switch path {
			case installationSetupPath, "/auth/live", "/auth/health", "/auth/ready", "/auth/version", "/auth/.well-known/jwks.json":
				next.ServeHTTP(w, r)
				return
			}
			if (path != "/auth" && !strings.HasPrefix(path, "/auth/")) || strings.HasPrefix(path, "/auth/static/") {
				next.ServeHTTP(w, r)
				return
			}

			current, err := state(r.Context())
			switch {
			case err != nil:
				w.Header().Set("Cache-Control", "no-store")
				http.Error(w, "Installation status is temporarily unavailable.", http.StatusServiceUnavailable)
			case current == "fresh" || current == "claimable":
				w.Header().Set("Cache-Control", "no-store")
				redirect.Redirect(w, r, installationSetupPath, http.StatusSeeOther)
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
}

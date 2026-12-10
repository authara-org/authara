package middleware

import (
	"errors"
	"net/http"
	"time"

	"github.com/authara-org/authara/internal/config"
	"github.com/authara-org/authara/internal/http/kit/httpctx"
	"github.com/authara-org/authara/internal/http/kit/redirect"
	"github.com/authara-org/authara/internal/session"
	"github.com/authara-org/authara/internal/session/token"
)

// RequirePageAccessAuthWithRefresh protects Authara-rendered pages + HTMX actions.
// It validates the access token, and if it's missing/expired it will try to refresh
// using the refresh token cookie. If refresh fails, it redirects to login.
func RequireAccessAuthWithRefresh(
	sessionSvc *session.Service,
	audience token.Audience,
	accessTTL time.Duration,
	refreshTTL time.Duration,
	now func() time.Time,
) func(http.Handler) http.Handler {
	return RequireAccessAuthWithRefreshPolicy(sessionSvc, audience, config.SessionCookiePolicyReaderFunc(func() config.SessionCookiePolicy {
		return config.SessionCookiePolicy{AccessTokenTTL: accessTTL, RefreshTokenTTL: refreshTTL}
	}), now)
}

func RequireAccessAuthWithRefreshPolicy(
	sessionSvc *session.Service,
	audience token.Audience,
	policy config.SessionCookiePolicyReader,
	now func() time.Time,
) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()

			// Try access token first
			if accessToken, ok := session.ReadAccessToken(r); ok && accessToken != "" {
				identity, err := sessionSvc.ValidateAccessToken(ctx, accessToken, audience, now())
				if err == nil {
					ctx = httpctx.WithUserID(ctx, identity.UserID)
					ctx = httpctx.WithRoles(ctx, identity.Roles)
					ctx = httpctx.WithSessionID(ctx, identity.SessionID)
					if identity.HasOrganization() {
						ctx = httpctx.WithOrganizationID(ctx, identity.OrganizationID)
						ctx = httpctx.WithOrganizationRole(ctx, identity.OrganizationRole)
					}
					ctx = httpctx.WithEmailVerified(ctx, identity.EmailVerified)
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}
				if errors.Is(err, token.ErrRevocationStoreUnavailable) {
					http.Error(w, "Authentication service unavailable", http.StatusServiceUnavailable)
					return
				}
			}

			// Access missing/invalid -> try refresh token
			refreshToken, ok := session.ReadRefreshToken(r)
			if ok && refreshToken != "" {
				newAccess, newRefresh, err := sessionSvc.RefreshSession(
					ctx,
					refreshToken,
					audience,
					now(),
				)
				if err == nil {
					// set rotated cookies
					cookiePolicy := policy.CurrentSessionCookies()
					session.SetAccessToken(w, newAccess, int(cookiePolicy.AccessTokenTTL.Seconds()))
					session.SetRefreshToken(w, newRefresh, int(cookiePolicy.RefreshTokenTTL.Seconds()))

					// populate context from new access token
					identity, err := sessionSvc.ValidateAccessToken(ctx, newAccess, audience, now())
					if err == nil {
						ctx = httpctx.WithUserID(ctx, identity.UserID)
						ctx = httpctx.WithRoles(ctx, identity.Roles)
						ctx = httpctx.WithSessionID(ctx, identity.SessionID)
						if identity.HasOrganization() {
							ctx = httpctx.WithOrganizationID(ctx, identity.OrganizationID)
							ctx = httpctx.WithOrganizationRole(ctx, identity.OrganizationRole)
						}
						ctx = httpctx.WithEmailVerified(ctx, identity.EmailVerified)
						next.ServeHTTP(w, r.WithContext(ctx))
						return
					}
					if errors.Is(err, token.ErrRevocationStoreUnavailable) {
						http.Error(w, "Authentication service unavailable", http.StatusServiceUnavailable)
						return
					}

					// should not happen, but fail safe
					session.ClearSessionCookies(w)
				} else if err == session.ErrForbidden {
					// user does not have necessary roles
					redirect.Redirect(w, r, "/", http.StatusSeeOther)
					return
				} else {
					// refresh invalid/reused/expired/etc.
					session.ClearSessionCookies(w)
				}
			}

			// 3) Not authenticated -> redirect to login (HTMX-safe)
			returnTo := httpctx.ReturnToOrDefault(ctx)
			if audience != token.AudienceApp {
				if intended, ok := redirect.ManagementAudience(r.URL.RequestURI()); r.Method == http.MethodGet && ok && intended == audience {
					returnTo = r.URL.RequestURI()
				} else if intended, ok := redirect.ManagementAudience(returnTo); !ok || intended != audience {
					returnTo = "/auth/" + string(audience)
				}
			}

			loginURL := redirect.WithReturnTo("/auth/login", returnTo)
			redirect.Redirect(w, r, loginURL, http.StatusSeeOther)
		})
	}
}

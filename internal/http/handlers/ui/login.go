package ui

import (
	"net/http"
	"strings"
	"time"

	"github.com/authara-org/authara/internal/auth"
	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/http/handlers/ui/flow"
	"github.com/authara-org/authara/internal/http/kit/flash"
	"github.com/authara-org/authara/internal/http/kit/httpctx"
	"github.com/authara-org/authara/internal/http/kit/httputil"
	"github.com/authara-org/authara/internal/http/kit/redirect"
	"github.com/authara-org/authara/internal/http/kit/validation"
	authview "github.com/authara-org/authara/internal/http/templates/auth"
	"github.com/authara-org/authara/internal/identity"
	"github.com/authara-org/authara/internal/session"
)

func (h *UIHandler) LoginPage(w http.ResponseWriter, r *http.Request) {
	cookiePolicy := h.sessionCookiePolicy()
	if r.URL.Query().Get("switch_account") != "1" && flow.TryRedirectAuthenticated(w, r, h.Session, cookiePolicy.AccessTokenTTL, cookiePolicy.RefreshTokenTTL) {
		return
	}

	msg, _ := flash.Read(w, r)
	if msg != nil {
		r = r.WithContext(httpctx.WithFlash(r.Context(), msg))
	}

	if _, management := redirect.ManagementAudience(httpctx.ReturnToOrDefault(r.Context())); management {
		providers := h.OAuthProviders.Providers
		if h.UserUIEnabled != nil && !h.UserUIEnabled() {
			providers = nil
		}
		_ = h.Render(w, r, http.StatusOK, authview.ManagementLogin(providers, h.usernameLoginEnabled(), h.appName()))
		return
	}

	_ = h.Render(
		w,
		r,
		http.StatusOK,
		authview.Login(h.OAuthProviders.Providers, h.usernameLoginEnabled(), h.appName()),
	)
}

func (h *UIHandler) LoginPost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	usernameLoginEnabled := h.usernameLoginEnabled()

	if err := r.ParseForm(); err != nil {
		h.renderFormError(w, r, http.StatusBadRequest, "Bad Form", authview.LoginForm(usernameLoginEnabled))
		return
	}

	identifier := strings.TrimSpace(r.FormValue("email"))
	password := r.FormValue("password")

	if identifier == "" || password == "" {
		message := "Email and password required."
		if usernameLoginEnabled {
			message = "Email or username and password required."
		}
		h.renderFormError(w, r, http.StatusBadRequest, message, authview.LoginForm(usernameLoginEnabled))
		return
	}

	input := auth.LoginInput{
		Provider: domain.ProviderPassword,
		Email:    identity.CanonicalUsername(identifier),
		Password: password,
	}
	invalidCredentialsMessage := "Invalid email or password."
	if usernameLoginEnabled {
		input.Identifier = identifier
		input.Email = ""
		invalidCredentialsMessage = "Invalid email, username, or password."
	} else if !validation.IsValidEmail(input.Email) {
		h.renderFormError(w, r, http.StatusBadRequest, "Please provide a valid email address.", authview.LoginForm(false))
		return
	}

	ip := httputil.ClientIP(r)
	rateLimitIdentifier := identity.CanonicalUsername(identifier)
	allowed, err := h.Limiter.AllowLoginAttempt(ctx, ip, rateLimitIdentifier)
	if status, message, ok := h.rateLimitResult(allowed, err, "Too many attempts. Please try again later."); !ok {
		h.renderFormError(w, r, status, message, authview.LoginForm(usernameLoginEnabled))
		return
	}

	user, err := h.Auth.Login(ctx, input)
	if err != nil {
		h.renderFormError(w, r, http.StatusUnprocessableEntity, invalidCredentialsMessage, authview.LoginForm(usernameLoginEnabled))
		return
	}

	returnTo := httpctx.ReturnToOrDefault(r.Context())

	audience := redirect.AudienceForPath(returnTo)
	ua := r.UserAgent()
	now := time.Now()
	credentials, err := h.Session.CreateSessionWithOrganizationState(ctx, user.ID, audience, domain.AuthenticationMethodPassword, ua, now, httputil.ClientIPString(r))
	if err != nil {
		h.renderFormError(w, r, http.StatusUnprocessableEntity, invalidCredentialsMessage, authview.LoginForm(usernameLoginEnabled))
		return
	}

	cookiePolicy := h.sessionCookiePolicy()
	session.SetAccessToken(w, credentials.AccessToken, int(cookiePolicy.AccessTokenTTL.Seconds()))
	session.SetRefreshToken(w, credentials.RefreshToken, int(cookiePolicy.RefreshTokenTTL.Seconds()))
	returnTo = organizationSetupReturnTo(credentials, returnTo)

	redirect.Redirect(w, r, returnTo, http.StatusSeeOther)
}

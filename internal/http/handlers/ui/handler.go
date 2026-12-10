package ui

import (
	"context"
	"net/http"
	"time"

	"github.com/authara-org/authara/internal/admin"
	"github.com/authara-org/authara/internal/auth"
	"github.com/authara-org/authara/internal/challenge"
	"github.com/authara-org/authara/internal/config"
	"github.com/authara-org/authara/internal/email"
	"github.com/authara-org/authara/internal/features"
	"github.com/authara-org/authara/internal/http/kit/render"
	"github.com/authara-org/authara/internal/logging"
	"github.com/authara-org/authara/internal/oauth"
	"github.com/authara-org/authara/internal/oauth/apple"
	"github.com/authara-org/authara/internal/oauth/google"
	"github.com/authara-org/authara/internal/organization"
	"github.com/authara-org/authara/internal/passkey"
	"github.com/authara-org/authara/internal/ratelimiter"
	"github.com/authara-org/authara/internal/session"
)

type AppleClient interface {
	Exchange(context.Context, string, string) (apple.ExchangeResult, error)
	Revoke(context.Context, string) error
}

type AppleCredentialStore interface {
	QueueRevocation(context.Context, string) error
}

type UIHandler struct {
	Admin           *admin.Service
	Auth            *auth.Service
	Passkeys        *passkey.Service
	Session         *session.Service
	Organizations   *organization.Service
	Challenge       *challenge.Service
	Features        features.Features
	Verification    *challenge.VerificationCodeService
	EmailTemplates  *email.TemplateService
	Config          *config.Service
	UserUIEnabled   func() bool
	StaffSignInPath string

	Limiter          ratelimiter.AuthLimiter
	Logger           *logging.Logger
	Google           *google.Client
	Apple            AppleClient
	AppleCredentials AppleCredentialStore
	OAuthProviders   oauth.OAuthProviders

	AccessTTL  time.Duration
	RefreshTTL time.Duration

	Render render.Renderer
}

func (h *UIHandler) passwordPolicyError(err error) (int, string, bool) {
	message, ok := auth.PasswordPolicyMessage(err, h.Auth.PasswordMinimumLength())
	if !ok {
		return 0, "", false
	}
	return http.StatusUnprocessableEntity, message, true
}

func (h *UIHandler) usernameLoginEnabled() bool {
	if h.Config != nil {
		return h.Config.CurrentAuthentication().UsernameLoginEnabled
	}
	return h.Features.UsernameLoginEnabled
}

func (h *UIHandler) appName() string {
	if h.Config != nil {
		return h.Config.CurrentUI().AppName
	}
	return config.DefaultAppName
}

func (h *UIHandler) sessionCookiePolicy() config.SessionCookiePolicy {
	if h.Config != nil {
		return h.Config.CurrentSessionCookies()
	}
	return config.SessionCookiePolicy{AccessTokenTTL: h.AccessTTL, RefreshTokenTTL: h.RefreshTTL}
}

func New(
	admin *admin.Service,
	auth *auth.Service,
	passkeys *passkey.Service,
	session *session.Service,
	organizations *organization.Service,
	challenge *challenge.Service,
	features features.Features,
	verification *challenge.VerificationCodeService,
	emailTemplates *email.TemplateService,
	configuration *config.Service,
	limiter ratelimiter.AuthLimiter,
	logger *logging.Logger,
	google *google.Client,
	oauthProviders oauth.OAuthProviders,
	accessTTL time.Duration,
	refreshTTL time.Duration,
	renderer render.Renderer,
) *UIHandler {
	return &UIHandler{
		Admin:          admin,
		Auth:           auth,
		Passkeys:       passkeys,
		Session:        session,
		Organizations:  organizations,
		Challenge:      challenge,
		Features:       features,
		Verification:   verification,
		EmailTemplates: emailTemplates,
		Config:         configuration,
		Limiter:        limiter,
		Logger:         logger,
		Google:         google,
		OAuthProviders: oauthProviders,
		AccessTTL:      accessTTL,
		RefreshTTL:     refreshTTL,
		Render:         renderer,
	}
}

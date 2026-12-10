package bootstrap

import (
	"fmt"
	"net/netip"
	"strings"
	"time"

	cachepkg "github.com/authara-org/authara/internal/cache"
	"github.com/authara-org/authara/internal/features"
	httpserver "github.com/authara-org/authara/internal/http"
	"github.com/authara-org/authara/internal/http/handlers/api"
	"github.com/authara-org/authara/internal/http/handlers/internalapi"
	"github.com/authara-org/authara/internal/http/handlers/meta"
	"github.com/authara-org/authara/internal/http/handlers/ui"
	"github.com/authara-org/authara/internal/http/kit/render"
	httpmiddleware "github.com/authara-org/authara/internal/http/middleware"
	"github.com/authara-org/authara/internal/logging"
	"github.com/authara-org/authara/internal/oauth/google"
	"github.com/authara-org/authara/internal/ratelimiter"
	"github.com/authara-org/authara/internal/session/token"
)

const assetsManifestPath = "./internal/http/static/manifest.json"

func NewHTTPServer(app *App, version string) (*httpserver.Server, error) {
	readinessChecker, err := newReadinessChecker(app)
	if err != nil {
		return nil, fmt.Errorf("configure readiness: %w", err)
	}

	authenticationPolicy := app.Config.CurrentAuthentication()
	allowlistPolicy := app.Config.CurrentAllowlist()
	cookiePolicy := app.Config.CurrentSessionCookies()
	enabledFeatures := features.Features{
		ChallengeEnabled:     app.Config.Challenge.Enabled,
		AllowlistEnabled:     allowlistPolicy.AllowlistEnabled,
		UsernameLoginEnabled: authenticationPolicy.UsernameLoginEnabled,
	}

	mw := httpserver.Middlewares{
		RedirectIfAuthenticated: httpmiddleware.RedirectIfAuthenticated(app.Services.Session, time.Now),
		RequireAppAccessAuthAPI: httpmiddleware.RequireAPIAccessAuth(
			app.Services.Session,
			token.AudienceApp,
			time.Now,
		),
		RequireAppAccessAuthWithRefresh: httpmiddleware.RequireAccessAuthWithRefreshPolicy(
			app.Services.Session,
			token.AudienceApp,
			app.Config,
			time.Now,
		),
		RequireAdminAccessAuthAPI: httpmiddleware.RequireAPIAccessAuth(
			app.Services.Session,
			token.AudienceAdmin,
			time.Now,
		),
		RequireAdminAccessAuthWithRefresh: httpmiddleware.RequireAccessAuthWithRefreshPolicy(
			app.Services.Session,
			token.AudienceAdmin,
			app.Config,
			time.Now,
		),
		RequireOperatorAccessAuthAPI: httpmiddleware.RequireAPIAccessAuth(
			app.Services.Session,
			token.AudienceOperator,
			time.Now,
		),
		RequireOperatorAccessAuthWithRefresh: httpmiddleware.RequireAccessAuthWithRefreshPolicy(
			app.Services.Session,
			token.AudienceOperator,
			app.Config,
			time.Now,
		),
		RequireAppVerifiedEmailUI:           httpmiddleware.RequireVerifiedEmailUI(app.Services.Challenge, app.Config, token.AudienceApp, time.Now),
		RequireAppVerifiedEmailAPI:          httpmiddleware.RequireVerifiedEmailAPI(app.Services.Challenge, app.Config, token.AudienceApp, time.Now),
		RequireAdminVerifiedEmailUI:         httpmiddleware.RequireVerifiedEmailUI(app.Services.Challenge, app.Config, token.AudienceAdmin, time.Now),
		RequireOperatorVerifiedEmailUI:      httpmiddleware.RequireVerifiedEmailUI(app.Services.Challenge, app.Config, token.AudienceOperator, time.Now),
		RequireAdminVerifiedEmailAPI:        httpmiddleware.RequireVerifiedEmailAPI(app.Services.Challenge, app.Config, token.AudienceAdmin, time.Now),
		RequireOperatorVerifiedEmailAPI:     httpmiddleware.RequireVerifiedEmailAPI(app.Services.Challenge, app.Config, token.AudienceOperator, time.Now),
		RequireRecentAuthenticationUI:       httpmiddleware.RequireRecentAuthenticationUI(app.Services.Session, time.Now),
		RequireRecentAuthenticationAPI:      httpmiddleware.RequireRecentAuthenticationAPI(app.Services.Session, time.Now),
		RequireInternalAPIAuth:              httpmiddleware.RequireInternalAPIAuth(app.Config.InternalAPI.Token),
		RequirePublicOrganizationManagement: httpmiddleware.RequirePublicOrganizationManagementWithPolicy(app.Config),
		RequireAdminRole:                    httpmiddleware.RequireAdmin,
		RequireOperatorRole:                 httpmiddleware.RequireOperator,
		RequireCSRF:                         httpmiddleware.RequireCSRF,
		RequireAPICSRF:                      httpmiddleware.RequireAPICSRF,
		RequirePublicAPICSRF:                httpmiddleware.RequirePublicAPICSRF,
		ReturnTo:                            httpmiddleware.ReturnToWithPolicy(app.Config),
		HTMX:                                httpmiddleware.HTMXMiddleware,
		RequireChallengeEnabled:             httpmiddleware.RequireChallengeEnabled(enabledFeatures.ChallengeEnabled),
		RequireAllowlistEnabled:             httpmiddleware.RequireAllowlistEnabledWithPolicy(app.Config),
		OptionalAppAccessIdentity:           httpmiddleware.OptionalAccessIdentity(app.Services.Session, token.AudienceApp, time.Now),
	}

	assets, err := render.LoadAssetsManifest(assetsManifestPath)
	if err != nil {
		return nil, fmt.Errorf("load assets manifest: %w", err)
	}
	renderer := render.New(assets, enabledFeatures.ChallengeEnabled)
	authLimiter := newAuthLimiter(app)
	googleClient := google.New(app.Config.OAuth.GoogleClientID, app.Config.OAuth.GoogleClientSecret)
	apiHandler := api.New(
		app.Services.Auth,
		app.Services.Passkeys,
		app.Services.Session,
		app.Services.Organizations,
		app.Services.Challenge,
		app.Services.Verification,
		authLimiter,
		app.Logger,
		googleClient,
		app.Services.OAuthProviders,
		app.Config,
		enabledFeatures.ChallengeEnabled,
		enabledFeatures.UsernameLoginEnabled,
		cookiePolicy.AccessTokenTTL,
		cookiePolicy.RefreshTokenTTL,
	)
	apiHandler.Apple = app.Services.Apple
	apiHandler.AppleNative = app.Services.AppleNative
	apiHandler.AppleNativeClientID = app.Config.OAuth.AppleNativeClientID
	apiHandler.AppleCredentials = app.Services.AppleCredentials
	apiHandler.Microsoft = app.Services.Microsoft
	apiHandler.OAuthChallenges = app.Services.OAuthChallenges
	uiHandler := ui.New(
		app.Services.Admin,
		app.Services.Auth,
		app.Services.Passkeys,
		app.Services.Session,
		app.Services.Organizations,
		app.Services.Challenge,
		enabledFeatures,
		app.Services.Verification,
		app.Services.EmailTemplates,
		app.Config,
		authLimiter,
		app.Logger,
		googleClient,
		app.Services.OAuthProviders,
		cookiePolicy.AccessTokenTTL,
		cookiePolicy.RefreshTokenTTL,
		renderer,
	)
	uiHandler.Apple = app.Services.Apple
	uiHandler.AppleCredentials = app.Services.AppleCredentials
	uiHandler.StaffSignInPath = app.Config.Startup().UI.StaffSignInPath
	uiHandler.UserUIEnabled = func() bool { return app.Config.CurrentUI().UserEnabled }
	handlers := httpserver.Handlers{
		UI:  uiHandler,
		API: apiHandler,
		InternalAPI: internalapi.NewWithPolicy(
			app.Services.Auth,
			app.Services.Organizations,
			app.Config,
		),
	}

	server := httpserver.NewServer(httpserver.ServerConfig{
		Version:           version,
		Addr:              app.Config.Values.HttpAddr,
		Dev:               app.Config.Values.AppEnv == "dev",
		TrustProxyHeaders: app.Config.Values.TrustProxyHeaders,
		TrustedProxyCIDRs: trustedProxyCIDRs(app),
		Logger:            app.Logger,
		Observability:     app.Observability,
		OAuthProviders:    app.Services.OAuthProviders,
		Handlers:          handlers,
		Readiness:         meta.NewReadinessWithObserver(false, readinessChecker, app.Observability),
		JWKS:              meta.JWKS(app.Config.Token.KeySet),
		UserUIEnabled:     func() bool { return app.Config.CurrentUI().UserEnabled },
		ErrorPageURL:      func(status int) string { return app.Config.CurrentUI().ErrorPages.URL(status) },
	}, mw)

	return server, nil
}

func trustedProxyCIDRs(app *App) []netip.Prefix {
	raw := strings.TrimSpace(app.Config.Values.TrustedProxyCIDRsRaw)
	if !app.Config.Values.TrustProxyHeaders {
		if raw != "" {
			app.Logger.Warn(logging.EventConfigurationStatus,
				logging.ComponentField(logging.ComponentHTTP),
				logging.OperationField(logging.OperationConfiguration),
				logging.OutcomeField(logging.OutcomeSkipped),
				logging.ErrorCodeField(logging.ErrorConfigurationInvalid),
			)
		}
		return nil
	}

	var prefixes []netip.Prefix
	for _, value := range strings.Split(raw, ",") {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			app.Logger.Warn(logging.EventConfigurationStatus,
				logging.ComponentField(logging.ComponentHTTP),
				logging.OperationField(logging.OperationConfiguration),
				logging.OutcomeField(logging.OutcomeSkipped),
				logging.ErrorCodeField(logging.ErrorConfigurationInvalid),
			)
			continue
		}
		prefix = prefix.Masked()
		prefixes = append(prefixes, prefix)
		if prefix.Bits() == 0 {
			app.Logger.Warn(logging.EventConfigurationStatus,
				logging.ComponentField(logging.ComponentHTTP),
				logging.OperationField(logging.OperationConfiguration),
				logging.OutcomeField(logging.OutcomeDegraded),
				logging.ErrorCodeField(logging.ErrorConfigurationInvalid),
			)
		}
	}

	if len(prefixes) == 0 {
		app.Logger.Warn(logging.EventConfigurationStatus,
			logging.ComponentField(logging.ComponentHTTP),
			logging.OperationField(logging.OperationConfiguration),
			logging.OutcomeField(logging.OutcomeDegraded),
			logging.ErrorCodeField(logging.ErrorConfigurationInvalid),
		)
	}
	return prefixes
}

func newAuthLimiter(app *App) ratelimiter.AuthLimiter {
	provider := func() ratelimiter.LimiterConfig { return newLimiterConfig(app) }

	if app.Config.Cache.Provider == "redis" {
		if counter, ok := app.Cache.(cachepkg.Counter); ok {
			return ratelimiter.NewCacheLimiterWithConfig(counter, provider)
		}

		app.Logger.Warn(logging.EventConfigurationStatus,
			logging.ComponentField(logging.ComponentCache),
			logging.OperationField(logging.OperationRateLimit),
			logging.OutcomeField(logging.OutcomeDegraded),
			logging.ErrorCodeField(logging.ErrorConfigurationInvalid),
		)
	}

	return ratelimiter.NewInMemoryLimiterWithConfig(provider)
}

func newLimiterConfig(app *App) ratelimiter.LimiterConfig {
	if app.Config != nil {
		policy := app.Config.CurrentRateLimits()
		return ratelimiter.LimiterConfig{
			LoginIPLimit: policy.LoginIPLimit, LoginIPWindow: policy.LoginIPWindow,
			LoginEmailLimit: policy.LoginEmailLimit, LoginEmailWindow: policy.LoginEmailWindow,
			SignupIPLimit: policy.SignupIPLimit, SignupIPWindow: policy.SignupIPWindow,
			SignupEmailLimit: policy.SignupEmailLimit, SignupEmailWindow: policy.SignupEmailWindow,
			PasswordResetIPLimit: policy.PasswordResetIPLimit, PasswordResetIPWindow: policy.PasswordResetIPWindow,
			PasswordResetEmailLimit: policy.PasswordResetEmailLimit, PasswordResetEmailWindow: policy.PasswordResetEmailWindow,
			PasskeyLoginIPLimit: policy.PasskeyLoginIPLimit, PasskeyLoginIPWindow: policy.PasskeyLoginIPWindow,
			ChallengeVerifyIPLimit: policy.ChallengeVerifyIPLimit, ChallengeVerifyIPWindow: policy.ChallengeVerifyIPWindow,
			ChallengeResendIPLimit: policy.ChallengeResendIPLimit, ChallengeResendIPWindow: policy.ChallengeResendIPWindow,
			CleanupEvery: policy.CleanupEvery, MaxEntries: policy.MaxEntries,
		}
	}
	return ratelimiter.LimiterConfig{
		LoginIPLimit:     app.Config.RateLimit.LoginIPLimit,
		LoginIPWindow:    app.Config.RateLimit.LoginIPWindow,
		LoginEmailLimit:  app.Config.RateLimit.LoginEmailLimit,
		LoginEmailWindow: app.Config.RateLimit.LoginEmailWindow,

		SignupIPLimit:     app.Config.RateLimit.SignupIPLimit,
		SignupIPWindow:    app.Config.RateLimit.SignupIPWindow,
		SignupEmailLimit:  app.Config.RateLimit.SignupEmailLimit,
		SignupEmailWindow: app.Config.RateLimit.SignupEmailWindow,

		PasswordResetIPLimit:     app.Config.RateLimit.PasswordResetIPLimit,
		PasswordResetIPWindow:    app.Config.RateLimit.PasswordResetIPWindow,
		PasswordResetEmailLimit:  app.Config.RateLimit.PasswordResetEmailLimit,
		PasswordResetEmailWindow: app.Config.RateLimit.PasswordResetEmailWindow,

		PasskeyLoginIPLimit:  app.Config.RateLimit.PasskeyLoginIPLimit,
		PasskeyLoginIPWindow: app.Config.RateLimit.PasskeyLoginIPWindow,

		ChallengeVerifyIPLimit:  app.Config.RateLimit.ChallengeVerifyIPLimit,
		ChallengeVerifyIPWindow: app.Config.RateLimit.ChallengeVerifyIPWindow,

		ChallengeResendIPLimit:  app.Config.RateLimit.ChallengeResendIPLimit,
		ChallengeResendIPWindow: app.Config.RateLimit.ChallengeResendIPWindow,

		CleanupEvery: app.Config.RateLimit.CleanupEvery,
		MaxEntries:   app.Config.RateLimit.MaxEntries,
	}
}

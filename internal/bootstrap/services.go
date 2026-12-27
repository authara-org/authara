package bootstrap

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/authara-org/authara/internal/admin"
	"github.com/authara-org/authara/internal/auth"
	"github.com/authara-org/authara/internal/challenge"
	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/email"
	"github.com/authara-org/authara/internal/logging"
	"github.com/authara-org/authara/internal/oauth"
	"github.com/authara-org/authara/internal/oauth/apple"
	"github.com/authara-org/authara/internal/oauth/microsoft"
	"github.com/authara-org/authara/internal/organization"
	"github.com/authara-org/authara/internal/passkey"
	"github.com/authara-org/authara/internal/securityevent"
	"github.com/authara-org/authara/internal/session"
	"github.com/authara-org/authara/internal/session/token"
	"github.com/authara-org/authara/internal/store/tx"
	"github.com/authara-org/authara/internal/webhook"
)

type Services struct {
	Admin            *admin.Service
	Auth             *auth.Service
	Passkeys         *passkey.Service
	Session          *session.Service
	Organizations    *organization.Service
	Challenge        *challenge.Service
	Verification     *challenge.VerificationCodeService
	EmailTemplates   *email.TemplateService
	EmailWorker      *challenge.Worker
	WebhookWorker    *webhook.Worker
	OAuthProviders   oauth.OAuthProviders
	OAuthChallenges  *oauth.ChallengeService
	SecurityEvents   *securityevent.Service
	Apple            *apple.Client
	AppleNative      *apple.Client
	AppleCredentials *apple.Credentials
	Microsoft        *microsoft.Client
}

func NewServices(app *App) (Services, error) {
	if app == nil {
		return Services{}, fmt.Errorf("app is required")
	}
	if app.Config == nil {
		return Services{}, fmt.Errorf("config service is required")
	}
	txManager := tx.New(app.Store)
	accessPolicy := newAccessPolicy(app)
	oauthProviders := newOAuthProviders(app.Config.Startup())
	var appleClient *apple.Client
	var appleNativeClient *apple.Client
	var appleCredentials *apple.Credentials
	var microsoftClient *microsoft.Client
	for _, provider := range oauthProviders.Providers {
		switch provider.Name {
		case domain.ProviderApple:
			var err error
			appleClient, err = apple.New(apple.Config{
				ClientID: app.Config.OAuth.AppleClientID, TeamID: app.Config.OAuth.AppleTeamID,
				KeyID: app.Config.OAuth.AppleKeyID, PrivateKey: app.Config.OAuth.ApplePrivateKey,
				RedirectURI: provider.RedirectURI,
			})
			if err != nil {
				return Services{}, fmt.Errorf("create Apple OAuth client: %w", err)
			}
			if nativeClientID := strings.TrimSpace(app.Config.OAuth.AppleNativeClientID); nativeClientID != "" {
				appleNativeClient, err = apple.New(apple.Config{
					ClientID: nativeClientID, TeamID: app.Config.OAuth.AppleTeamID,
					KeyID: app.Config.OAuth.AppleKeyID, PrivateKey: app.Config.OAuth.ApplePrivateKey,
					Native: true,
				})
				if err != nil {
					return Services{}, fmt.Errorf("create native Apple OAuth client: %w", err)
				}
			}
			revoker := apple.NewFallbackRevoker(appleClient, appleNativeClient)
			appleCredentials, err = apple.NewCredentials(
				app.Store,
				app.Config.OAuth.AppleTokenActiveKeyID,
				app.Config.OAuth.AppleDecodedTokenKeys,
				revoker,
			)
			if err != nil {
				return Services{}, fmt.Errorf("create Apple credential store: %w", err)
			}
		case domain.ProviderMicrosoft:
			var err error
			microsoftClient, err = microsoft.New(microsoft.Config{
				ClientID: app.Config.OAuth.MicrosoftClientID,
				TenantID: app.Config.OAuth.MicrosoftTenantID,
			})
			if err != nil {
				return Services{}, fmt.Errorf("create Microsoft OAuth client: %w", err)
			}
		}
	}
	webhookPublisher := newWebhookPublisher(app.Config, app.Store)
	webhookWorker := newWebhookWorker(app.Config, app.Store, app.Logger, app.Observability)
	securityEventService := securityevent.New(securityevent.Config{
		Store:         app.Store,
		EnabledEvents: app.Config.Startup().SecurityEvents.EnabledEventSet,
		Retention:     time.Duration(app.Config.Startup().SecurityEvents.RetentionDays) * 24 * time.Hour,
	})

	accessTokenService := token.NewAccessTokenServiceWithTTL(
		app.Config.Token.KeySet,
		app.Config.Token.Issuer,
		func() time.Duration { return app.Config.CurrentToken().AccessTokenTTL },
	)
	accessTokenRevocations := NewAccessTokenRevocations(
		app.Config.Startup(),
		app.Cache,
		func() time.Duration {
			// Operator-managed access-token lifetimes are capped at 24 hours.
			// Keep scope revocations for at least that long so lowering the
			// policy cannot let an older, longer-lived token outlast its marker.
			return AccessTokenRevocationMarkerTTL(app.Config.CurrentToken().AccessTokenTTL)
		},
	)

	organizationService := organization.New(organization.Config{
		Store:                            app.Store,
		Tx:                               txManager,
		WebhookPublisher:                 webhookPublisher,
		Logger:                           app.Logger,
		Policy:                           app.Config,
		UI:                               app.Config,
		PublicURL:                        app.Config.Values.PublicURL,
		Mode:                             organization.OrgMode(app.Config.Organization.Mode),
		InvitationDeliveryProfiles:       app.Config.Organization.InvitationDeliveryProfiles,
		DefaultInvitationDeliveryProfile: app.Config.Organization.DefaultInvitationDeliveryProfile,
		AccessTokenRevocations:           accessTokenRevocations,
	})
	app.Logger.Warn(logging.EventConfigurationStatus,
		logging.ComponentField(logging.ComponentConfiguration),
		logging.OperationField(logging.OperationConfiguration),
		logging.OutcomeField(logging.OutcomeSucceeded),
		logging.ModeField(logging.ModeEnabled),
	)

	setupKey := app.Config.Startup().Authentication.SetupKey
	if setupKey != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := txManager.WithTransaction(ctx, app.Store.EnableInstallationClaim)
		cancel()
		if err != nil {
			return Services{}, fmt.Errorf("enable installation setup: %w", err)
		}
	}
	authService := auth.New(auth.Config{
		StaffInvitationOrigin:       app.Config.Values.PublicURL,
		StaffInvitationEmailEnabled: app.Config.Startup().Email.IsDeliverable(),
		SetupKey:                    setupKey,
		Store:                       app.Store,
		Tx:                          txManager,
		OAuthProviders:              oauthProviders,
		WebhookPublisher:            webhookPublisher,
		Logger:                      app.Logger,
		AccessPolicy:                accessPolicy,
		Organizations:               organizationService,
		AccessTokenRevocations:      accessTokenRevocations,
		PasswordMinimumLength:       app.Config.Authentication.PasswordMinimumLength,
		SecurityEvents:              securityEventService,
		AppleCredentials:            appleCredentials,
	})

	sessionService := session.New(session.SessionConfig{
		Store:                  app.Store,
		Tx:                     txManager,
		AccessTokens:           accessTokenService,
		AccessTokenRevocations: accessTokenRevocations,
		Policy:                 app.Config,
		AccessPolicy:           accessPolicy,
		Organizations:          organizationService,
		SecurityEvents:         securityEventService,
	})

	adminService := admin.New(admin.Config{
		Store:                  app.Store,
		Tx:                     txManager,
		Policy:                 app.Config,
		AllowlistPolicy:        app.Config,
		WebhookPublisher:       webhookPublisher,
		AccessTokenRevocations: accessTokenRevocations,
		SecurityEvents:         securityEventService,
	})

	passkeyService, err := newPasskeyService(app, txManager, sessionService, securityEventService)
	if err != nil {
		return Services{}, fmt.Errorf("create passkey service: %w", err)
	}

	verificationCodeService := newVerificationCodeService(app)
	oauthChallengeService := oauth.NewChallengeService(app.Store, txManager)
	emailTemplateService := email.NewTemplateService(app.Store)
	challengeService := challenge.New(challenge.Config{
		Store:                  app.Store,
		Tx:                     txManager,
		Policy:                 app.Config,
		AuthenticationPolicy:   app.Config,
		AllowlistPolicy:        app.Config,
		WebhookPublisher:       webhookPublisher,
		AccessTokenRevocations: accessTokenRevocations,
		SecurityEvents:         securityEventService,
	})

	emailWorker := challenge.NewWorker(
		app.Store,
		verificationCodeService,
		emailTemplateService,
		newEmailSender(app.Config.Startup(), app.Logger),
		app.Logger,
		challenge.WorkerConfig{
			WorkerCount:          app.Config.Email.WorkerCount,
			PollInterval:         app.Config.Email.WorkerPollInterval,
			ProcessingStaleAfter: app.Config.Email.ProcessingStaleAfter,
			StaleReaperInterval:  app.Config.Email.StaleReaperInterval,
			MaintenanceBatchSize: app.Config.Email.MaintenanceBatchSize,
			SendTimeout:          app.Config.Email.SMTPTimeout,
			Policy:               app.Config,
			Metrics:              app.Observability,
		},
	)

	return Services{
		Admin:            adminService,
		Auth:             authService,
		Passkeys:         passkeyService,
		Session:          sessionService,
		Organizations:    organizationService,
		Challenge:        challengeService,
		Verification:     verificationCodeService,
		EmailTemplates:   emailTemplateService,
		EmailWorker:      emailWorker,
		WebhookWorker:    webhookWorker,
		OAuthProviders:   oauthProviders,
		OAuthChallenges:  oauthChallengeService,
		SecurityEvents:   securityEventService,
		Apple:            appleClient,
		AppleNative:      appleNativeClient,
		AppleCredentials: appleCredentials,
		Microsoft:        microsoftClient,
	}, nil
}

func newPasskeyService(app *App, txManager *tx.Manager, sessionRevoker passkey.SessionRevoker, securityEvents securityevent.Recorder) (*passkey.Service, error) {
	publicURL, err := url.Parse(app.Config.Values.PublicURL)
	if err != nil {
		return nil, err
	}

	return passkey.New(passkey.Config{
		RPDisplayName:  "Authara",
		RPID:           publicURL.Hostname(),
		RPOrigins:      []string{app.Config.Values.PublicURL},
		Store:          app.Store,
		Tx:             txManager,
		Policy:         app.Config,
		SessionRevoker: sessionRevoker,
		Logger:         app.Logger,
		SecurityEvents: securityEvents,
	})
}

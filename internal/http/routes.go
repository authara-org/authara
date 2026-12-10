package http

import (
	"net/http"
	"time"

	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/http/handlers/meta"
	"github.com/authara-org/authara/internal/http/kit/httpctx"
	"github.com/authara-org/authara/internal/http/kit/redirect"
	"github.com/authara-org/authara/internal/http/kit/requesterror"
	httpmiddleware "github.com/authara-org/authara/internal/http/middleware"
	openapicontract "github.com/authara-org/authara/internal/http/openapi"
	"github.com/authara-org/authara/internal/http/showcase"
	"github.com/authara-org/authara/internal/http/viewmodel"
	"github.com/authara-org/authara/internal/session"
	"github.com/authara-org/authara/internal/session/token"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

func NewRouter(cfg ServerConfig, mw Middlewares) http.Handler {
	r := chi.NewRouter()

	r.Use(httpmiddleware.RequestID)
	if cfg.ErrorPageURL != nil {
		r.Use(requesterror.CustomPages(cfg.ErrorPageURL))
	}
	if cfg.TrustProxyHeaders && len(cfg.TrustedProxyCIDRs) > 0 {
		r.Use(httpmiddleware.TrustedRealIP(cfg.TrustedProxyCIDRs))
	}
	if cfg.Observability != nil {
		r.Use(cfg.Observability.Middleware)
	}
	r.Use(httpmiddleware.SecurityHeaders(httpmiddleware.SecurityHeadersConfig{
		AllowGoogleOAuth:    hasOAuthProvider(cfg, domain.ProviderGoogle),
		AllowAppleOAuth:     hasOAuthProvider(cfg, domain.ProviderApple),
		AllowMicrosoftOAuth: hasOAuthProvider(cfg, domain.ProviderMicrosoft),
		AllowShowcase:       cfg.Dev,
	}))
	r.Use(httpmiddleware.Recoverer(cfg.Logger))
	r.Use(middleware.Timeout(30 * time.Second))
	r.Use(httpmiddleware.RequestLogger(cfg.Logger))
	if !cfg.disableOpenAPIValidation {
		r.Use(openapicontract.ValidationMiddleware(cfg.Logger, cfg.Dev || cfg.strictOpenAPIResponseValidation))
	}

	registerRoutes(r, cfg, mw)

	return r
}

func hasOAuthProvider(cfg ServerConfig, name domain.Provider) bool {
	for _, provider := range cfg.OAuthProviders.Providers {
		if provider.Name == name {
			return true
		}
	}

	return false
}

func requireUserUI(enabled func() bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if enabled != nil && !enabled() {
				http.NotFound(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func allowUserUIOr(enabled func() bool, exception func(*http.Request) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if enabled != nil && !enabled() && !exception(r) {
				http.NotFound(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func managementReturn(r *http.Request) bool {
	target, _ := httpctx.ReturnTo(r.Context())
	_, ok := redirect.ManagementAudience(target)
	return ok
}

func managementRecovery(r *http.Request) bool {
	target, _ := httpctx.ReturnTo(r.Context())
	_, management := redirect.ManagementRecoveryAudience(target)
	return management || redirect.StaffRecovery(target)
}

func verifiedEmailHandoff(r *http.Request) bool {
	_, ok := session.ReadEmailVerificationTransaction(r)
	return ok
}

func pageReauthentication(mw Middlewares) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		app := mw.RequireAppAccessAuthWithRefresh(mw.RequireAppVerifiedEmailUI(next))
		admin := mw.RequireAdminAccessAuthWithRefresh(mw.RequireAdminVerifiedEmailUI(mw.RequireAdminRole(next)))
		operator := mw.RequireOperatorAccessAuthWithRefresh(mw.RequireOperatorVerifiedEmailUI(mw.RequireOperatorRole(next)))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			target, _ := httpctx.ReturnTo(r.Context())
			audience, _ := redirect.ManagementAudience(target)
			switch audience {
			case token.AudienceAdmin:
				admin.ServeHTTP(w, r)
			case token.AudienceOperator:
				operator.ServeHTTP(w, r)
			default:
				app.ServeHTTP(w, r)
			}
		})
	}
}

func apiReauthentication(mw Middlewares) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		app := mw.RequireAppAccessAuthAPI(mw.RequireAppVerifiedEmailAPI(next))
		admin := mw.RequireAdminAccessAuthAPI(mw.RequireAdminVerifiedEmailAPI(next))
		operator := mw.RequireOperatorAccessAuthAPI(mw.RequireOperatorVerifiedEmailAPI(next))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			audience, _ := redirect.AudienceFromRequest(r)
			switch audience {
			case token.AudienceAdmin:
				admin.ServeHTTP(w, r)
			case token.AudienceOperator:
				operator.ServeHTTP(w, r)
			default:
				app.ServeHTTP(w, r)
			}
		})
	}
}

func registerRoutes(r chi.Router, cfg ServerConfig, mw Middlewares) {
	pass := func(next http.Handler) http.Handler { return next }
	if mw.RequirePublicAPICSRF == nil {
		mw.RequirePublicAPICSRF = mw.RequireAPICSRF
	}
	if mw.RequireAppVerifiedEmailUI == nil {
		mw.RequireAppVerifiedEmailUI = pass
	}
	if mw.RequireAppVerifiedEmailAPI == nil {
		mw.RequireAppVerifiedEmailAPI = pass
	}
	if mw.RequireAdminVerifiedEmailUI == nil {
		mw.RequireAdminVerifiedEmailUI = pass
	}
	if mw.RequireOperatorVerifiedEmailUI == nil {
		mw.RequireOperatorVerifiedEmailUI = pass
	}
	if mw.RequireAdminVerifiedEmailAPI == nil {
		mw.RequireAdminVerifiedEmailAPI = pass
	}
	if mw.RequireOperatorVerifiedEmailAPI == nil {
		mw.RequireOperatorVerifiedEmailAPI = pass
	}
	if cfg.Observability != nil {
		r.Get("/metrics", cfg.Observability.Handler().ServeHTTP)
	}
	jwks := cfg.JWKS
	if jwks == nil {
		jwks = meta.JWKS(nil)
	}
	r.Get("/auth/.well-known/jwks.json", jwks.ServeHTTP)

	r.Group(func(r chi.Router) {
		r.Get("/auth/live", meta.Liveness)
		readiness := cfg.Readiness
		if readiness == nil {
			readiness = meta.NewReadiness(false)
		}
		r.Get("/auth/health", readiness.Handler)
		r.Get("/auth/ready", readiness.Handler)
		r.Get("/auth/version", meta.Version(cfg.Version))
	})

	uih := cfg.Handlers.UI
	contracth := newOpenAPIServer(cfg.Handlers)

	r.Route("/auth", func(r chi.Router) {
		r.Use(mw.ReturnTo)
		userUI := requireUserUI(cfg.UserUIEnabled)
		managementUI := allowUserUIOr(cfg.UserUIEnabled, managementReturn)
		recoveryUI := allowUserUIOr(cfg.UserUIEnabled, managementRecovery)
		emailVerificationUI := allowUserUIOr(cfg.UserUIEnabled, verifiedEmailHandoff)
		r.Get("/oauth/microsoft/redirect", uih.MicrosoftRedirectPage)
		if cfg.Dev {
			showcaseHandler := showcase.New(uih.Render)
			r.Get("/showcase", showcaseHandler.Gallery)
			r.Get("/showcase/pages/{slug}", showcaseHandler.Page)
		}

		// Auth
		r.Group(func(r chi.Router) {
			r.Use(mw.HTMX)
			userRoutes := r.With(userUI)
			r.Get("/setup", uih.SetupPage)
			r.With(httpmiddleware.LimitRequestBody(16<<10), httpmiddleware.RequireSameOriginForm, mw.RequireCSRF).Post("/setup", uih.SetupPost)
			r.Get("/staff/accept", uih.StaffAcceptancePage)
			r.Group(func(r chi.Router) {
				r.Use(httpmiddleware.LimitRequestBody(16 << 10))
				r.Use(httpmiddleware.RequireSameOriginForm)
				r.Use(mw.RequireCSRF)
				r.Post("/staff/accept/preview", uih.StaffAcceptancePreviewPost)
				r.Post("/staff/accept", uih.StaffAcceptancePost)
			})
			r.With(mw.OptionalAppAccessIdentity).Get("/invitations/accept", uih.InvitationAcceptPage)

			// authara internals
			userRoutes.Get("/successful-deletion", uih.SuccessfulDeletionPage)

			r.With(managementUI, func(next http.Handler) http.Handler {
				customer := mw.RedirectIfAuthenticated(next)
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if managementReturn(r) || r.URL.Query().Get("switch_account") == "1" {
						next.ServeHTTP(w, r)
						return
					}
					customer.ServeHTTP(w, r)
				})
			}).Get("/login", uih.LoginPage)
			r.With(managementUI, mw.RequireCSRF).Post("/login", uih.LoginPost)
			r.With(managementUI, mw.RequireCSRF).Post("/passkeys/authenticate/options", uih.PasskeyAuthenticateOptionsPost)
			r.With(managementUI, mw.RequireCSRF).Post("/passkeys/authenticate/finish", uih.PasskeyAuthenticateFinishPost)
			r.With(managementUI, mw.RequireCSRF).Post("/sessions/logout", uih.LogoutPost)
			r.With(managementUI, mw.RequireCSRF).Post("/sessions/refresh", uih.RefreshPost)

			userRoutes.Group(func(r chi.Router) {
				r.Use(mw.RedirectIfAuthenticated)

				r.Get("/signup", uih.SignupPage)
				r.Get("/provider-links/confirm", uih.ProviderLinkConfirmPage)
			})

			userRoutes.Group(func(r chi.Router) {
				r.Use(mw.RequireCSRF)

				r.Post("/signup", uih.SignupPost)
				r.Post("/invitations/signup", uih.InvitationSignupPost)
				r.Post("/invitations/login", uih.InvitationLoginPost)
				r.Post("/provider-links/confirm", uih.ProviderLinkConfirmPost)
				r.Post("/oauth/apple/proof", uih.AppleProviderProofPost)
			})

			userRoutes.Group(func(r chi.Router) {
				r.Use(mw.OptionalAppAccessIdentity)

				r.Get("/invitations/signup", uih.InvitationSignupPage)
				r.Get("/invitations/login", uih.InvitationLoginPage)
			})

			r.With(recoveryUI, mw.OptionalAppAccessIdentity).Group(func(r chi.Router) {
				r.Get("/password-reset", uih.PasswordResetPage)
				r.With(mw.RequireCSRF).Post("/password-reset", uih.PasswordResetRequestPost)
				r.With(mw.RequireCSRF).Post("/resend-challenge", uih.ResendChallengePost)
			})
			r.With(allowUserUIOr(cfg.UserUIEnabled, func(r *http.Request) bool {
				return chi.URLParam(r, "action") == "password-reset" && managementRecovery(r)
			}), mw.OptionalAppAccessIdentity).Group(func(r chi.Router) {
				r.Get("/verify-challenge/{action}", uih.VerifyChallengePage)
				r.With(mw.RequireCSRF).Post("/verify-challenge/{action}", uih.VerifyChallengePost)
			})
			r.With(emailVerificationUI).Group(func(r chi.Router) {
				r.Get("/verify-email", uih.EmailVerificationPage)
				r.With(mw.RequireCSRF).Post("/verify-email", uih.EmailVerificationStartPost)
				r.With(mw.RequireCSRF).Post("/verify-email/complete", uih.EmailVerificationCompletePost)
			})
			r.With(managementUI, pageReauthentication(mw)).Group(func(r chi.Router) {
				r.Get("/reauthenticate", uih.ReauthenticatePage)
				r.Get("/reauthenticate/complete", uih.ReauthenticationCompletePage)
				r.With(mw.RequireCSRF).Post("/reauthenticate/password", uih.ReauthenticatePasswordPost)
				r.With(mw.RequireCSRF).Post("/reauthenticate/passkeys/options", uih.ReauthenticatePasskeyOptionsPost)
				r.With(mw.RequireCSRF).Post("/reauthenticate/passkeys/finish", uih.ReauthenticatePasskeyFinishPost)
			})

			// Email-change completion must use the initiating authenticated session.
			userRoutes.Group(func(r chi.Router) {
				r.Use(mw.RequireAppAccessAuthWithRefresh)
				r.Use(mw.RequireAppVerifiedEmailUI)

				r.Get("/verify-challenge/email-change", uih.VerifyEmailChangeChallengePage)

				r.Group(func(r chi.Router) {
					r.Use(mw.RequireCSRF)
					r.Use(mw.RequireRecentAuthenticationUI)

					r.Post("/verify-challenge/email-change", uih.VerifyEmailChangeChallengePost)
				})
			})

			// Authenticated challenge-starting actions
			userRoutes.Group(func(r chi.Router) {
				r.Use(mw.RequireChallengeEnabled)
				r.Use(mw.RequireAppAccessAuthWithRefresh)
				r.Use(mw.RequireAppVerifiedEmailUI)
				r.Use(mw.RequireCSRF)
				r.Use(mw.RequireRecentAuthenticationUI)

				r.Post("/email-change", uih.EmailChangeRequestPost)
			})

			r.With(managementUI, httpmiddleware.LimitRequestBody(32<<10), mw.OptionalAppAccessIdentity, mw.RequireCSRF).
				Post("/oauth/google/callback", func(w http.ResponseWriter, r *http.Request) {
					if managementReturn(r) && r.PostFormValue("flow") == string(viewmodel.AuthProviderFlowReauthenticate) {
						pageReauthentication(mw)(http.HandlerFunc(uih.GoogleCallback)).ServeHTTP(w, r)
						return
					}
					uih.GoogleCallback(w, r)
				})

			// regular user
			userRoutes.Group(func(r chi.Router) {
				r.Use(mw.RequireAppAccessAuthWithRefresh)
				r.Use(mw.RequireAppVerifiedEmailUI)

				r.Get("/account", uih.AccountGet)
				r.Get("/organizations/setup", uih.OrganizationSetupPage)
				r.Get("/passkeys/setup", uih.PasskeySetupPage)

				// password pages
				r.Get("/providers/password/add", uih.AddPasswordPage)
				r.Get("/providers/password/change", uih.ChangePasswordPage)

				r.Group(func(r chi.Router) {
					r.Use(mw.RequireCSRF)

					r.Post("/user/username", uih.ChangeUsernamePost)
					r.Post("/organizations/setup", uih.OrganizationSetupPost)
					r.Post("/invitations/accept", uih.InvitationAcceptPost)

					r.Post("/sessions/{sessionID}/revoke", uih.RevokeSessionPost)
					r.Post("/sessions/revoke-other", uih.RevokeOtherSessionsPost)

					r.Post("/providers/password/change", uih.PasswordChangePost)

					r.Group(func(r chi.Router) {
						r.Use(mw.RequireRecentAuthenticationUI)
						r.Post("/user/delete", uih.DeleteUser)
						r.Post("/providers/{provider}/unlink", uih.UnlinkProviderPost)
						r.Post("/providers/password/link", uih.PasswordLinkPost)
						r.Post("/providers/{provider}/link/start", uih.ProviderLinkStartPost)
						r.Post("/passkeys/register/options", uih.PasskeyRegisterOptionsPost)
						r.Post("/passkeys/register/finish", uih.PasskeyRegisterFinishPost)
						r.Post("/passkeys/{id}/delete", uih.PasskeyDeletePost)
					})
				})
			})

			// admin
			r.Group(func(r chi.Router) {
				r.Use(mw.RequireAdminAccessAuthWithRefresh)
				r.Use(mw.RequireAdminVerifiedEmailUI)
				r.Use(mw.RequireAdminRole)

				r.Get("/admin", uih.AdminPage)

				// UI
				r.Route("/admin", func(r chi.Router) {
					r.Get("/", uih.AdminPage)
					r.Get("/users", uih.AdminUsersPage)
					r.Get("/staff", uih.AdminStaffPage)
					r.Get("/users/search", uih.AdminUserSearchGet)
					r.Get("/users/{userID}", uih.AdminUserDetailPage)
					r.Get("/failures", uih.AdminFailuresPage)
					r.Get("/security-events", uih.AdminSecurityEventsPage)
					r.Get("/audit", uih.AdminAuditPage)

					r.Group(func(r chi.Router) {
						r.Use(mw.RequireAllowlistEnabled)

						r.Get("/allowlist", uih.AdminAllowlistPage)
						r.Get("/allowlist/results", uih.AdminAllowlistResultsGet)

						r.Group(func(r chi.Router) {
							r.Use(mw.RequireCSRF)
							r.Use(mw.RequireRecentAuthenticationUI)

							r.Post("/allowlist", uih.AdminAllowlistCreatePost)
							r.Post("/allowlist/{emailID}/delete", uih.AdminAllowlistDeletePost)
						})
					})

					// API
					r.Group(func(r chi.Router) {
						r.Use(mw.RequireCSRF)
						r.Use(mw.RequireRecentAuthenticationUI)

						r.With(httpmiddleware.LimitRequestBody(8<<10)).Post("/staff", uih.AdminStaffInvitePost)
						r.With(httpmiddleware.LimitRequestBody(8<<10)).Post("/staff/{invitationID}/reissue", uih.AdminStaffReissuePost)
						r.Post("/staff/{invitationID}/revoke", uih.AdminStaffRevokePost)

						r.Post("/users/{userID}/disable", uih.DisableUserPost)
						r.Post("/users/{userID}/enable", uih.EnableUserPost)
						r.Post("/users/{userID}/roles/admin/grant", uih.GrantAdminPost)
						r.Post("/users/{userID}/roles/admin/revoke", uih.RevokeAdminPost)
						r.Post("/users/{userID}/sessions/{sessionID}/revoke", uih.RevokeAdminUserSessionPost)
						r.Post("/users/{userID}/sessions/revoke-all", uih.RevokeAllAdminUserSessionsPost)
					})
				})
			})

			// operator
			r.Group(func(r chi.Router) {
				r.Use(mw.RequireOperatorAccessAuthWithRefresh)
				r.Use(mw.RequireOperatorVerifiedEmailUI)
				r.Use(mw.RequireOperatorRole)

				r.Get("/operator", uih.OperatorPage)
				r.Route("/operator", func(r chi.Router) {
					r.Get("/", uih.OperatorPage)
					r.Get("/audit", uih.OperatorAuditPage)
					r.Get("/settings", uih.OperatorSettingsPage)
					r.Get("/emails", uih.OperatorEmailTemplatesPage)
					r.Get("/emails/{templateKey}", uih.OperatorEmailTemplatePage)
					r.Get("/emails/{templateKey}/versions/{version}", uih.OperatorEmailTemplateVersionPage)

					r.Group(func(r chi.Router) {
						r.Use(httpmiddleware.LimitRequestBody(2 << 20))
						r.Use(mw.RequireCSRF)
						r.Post("/emails/{templateKey}/preview", uih.OperatorEmailTemplatePreviewPost)
					})

					r.Group(func(r chi.Router) {
						r.Use(httpmiddleware.LimitRequestBody(2 << 20))
						r.Use(mw.RequireCSRF)
						r.Use(mw.RequireRecentAuthenticationUI)
						r.Post("/emails/{templateKey}", uih.OperatorEmailTemplateSavePost)
						r.Post("/emails/{templateKey}/reset", uih.OperatorEmailTemplateResetPost)
						r.Post("/emails/{templateKey}/delivery", uih.OperatorEmailTemplateDeliveryPost)
					})

					r.Group(func(r chi.Router) {
						r.Use(httpmiddleware.LimitRequestBody(16 << 10))
						r.Use(mw.RequireCSRF)
						r.Use(mw.RequireRecentAuthenticationUI)
						r.Post("/settings/{settingKey}", uih.OperatorSettingSetPost)
						r.Post("/settings/{settingKey}/clear", uih.OperatorSettingClearPost)
					})
				})
			})
		})

		// API
		r.Route("/api/v1", func(r chi.Router) {
			r.Get("/csrf", contracth.GetCsrfToken)
			r.Get("/oauth/google/options", contracth.GetGoogleLoginOptions)
			r.Get("/oauth/apple/options", contracth.GetAppleLoginOptions)
			r.Get("/oauth/microsoft/options", contracth.GetMicrosoftLoginOptions)
			r.Get("/invitations/preview", contracth.PreviewInvitation)

			r.Group(func(r chi.Router) {
				r.Use(mw.RequirePublicAPICSRF)

				r.Post("/oauth/google", contracth.LoginWithGoogle)
				r.Post("/oauth/apple", contracth.LoginWithApple)
				r.Post("/oauth/microsoft", contracth.LoginWithMicrosoft)
				r.Post("/invitations/login", contracth.LoginAndAcceptInvitation)
				r.Post("/invitations/google", contracth.AuthenticateAndAcceptInvitationWithGoogle)
				r.Post("/provider-links/recovery/google", contracth.StartGoogleAccountRecoveryLink)
				r.Post("/provider-links/recovery/{linkID}/password", contracth.CompleteAccountRecoveryLinkWithPassword)
				r.Post("/provider-links/recovery/{linkID}/google", contracth.CompleteAccountRecoveryLinkWithGoogle)
				r.Post("/provider-links/recovery/{linkID}/apple", contracth.CompleteAccountRecoveryLinkWithApple)
				r.Post("/provider-links/recovery/{linkID}/microsoft", contracth.CompleteAccountRecoveryLinkWithMicrosoft)
				r.Post("/login", contracth.LoginWithPassword)
				r.Post("/signup/direct", contracth.SignupDirect)
				r.Post("/signup/challenges", contracth.StartSignupChallenge)
				r.Post("/signup/challenges/verify", contracth.VerifySignupChallenge)
				r.Post("/password-reset/challenges", contracth.StartPasswordResetChallenge)
				r.Post("/password-reset/challenges/verify", contracth.VerifyPasswordResetChallenge)
				r.Post("/challenges/resend", contracth.ResendChallenge)
				r.Post("/passkeys/authenticate/options", contracth.BeginPasskeyAuthentication)
				r.Post("/passkeys/authenticate/finish", contracth.FinishPasskeyAuthentication)
			})
			r.Group(func(r chi.Router) {
				r.Use(mw.RequireAPICSRF)
				r.Post("/sessions/logout", contracth.Logout)
				r.Post("/sessions/refresh", contracth.RefreshSession)
			})
			r.Post("/tokens/refresh", contracth.RefreshTokens)
			r.Post("/tokens/revoke", contracth.RevokeTokens)

			r.With(apiReauthentication(mw), mw.RequireAPICSRF).Post("/reauthenticate/apple", contracth.ReauthenticateWithApple)
			r.With(apiReauthentication(mw), mw.RequireAPICSRF).Post("/reauthenticate/microsoft", contracth.ReauthenticateWithMicrosoft)

			r.Group(func(r chi.Router) {
				r.Use(mw.RequireAppAccessAuthAPI)
				r.Use(mw.RequireAppVerifiedEmailAPI)

				r.Get("/account", contracth.GetCurrentAccount)
				r.Get("/user", contracth.GetCurrentUser)
				r.Get("/capabilities", contracth.GetPublicCapabilities)
				r.Get("/organizations", contracth.ListCurrentUserOrganizations)
				r.Get("/organizations/current", contracth.GetCurrentOrganization)
				r.Get("/organizations/current/members", contracth.ListCurrentOrganizationMembers)
				r.Group(func(r chi.Router) {
					r.Use(mw.RequireAPICSRF)
					r.Post("/organizations", contracth.CreateOrganizationForCurrentUser)
					r.With(mw.RequireRecentAuthenticationAPI).Post("/reauthenticate/check", contracth.CheckRecentAuthentication)
					r.Post("/reauthenticate/password", contracth.ReauthenticateWithPassword)
					r.Post("/reauthenticate/google", contracth.ReauthenticateWithGoogle)
					r.Post("/reauthenticate/passkeys/options", contracth.BeginPasskeyReauthentication)
					r.Post("/reauthenticate/passkeys/finish", contracth.FinishPasskeyReauthentication)
					r.Post("/invitations/accept", contracth.AcceptInvitation)
					r.Patch("/account/username", contracth.ChangeCurrentUsername)
					r.Put("/account/password", contracth.ChangeCurrentUserPassword)
					r.Delete("/account/sessions/others", contracth.RevokeCurrentUserOtherSessions)
					r.Delete("/account/sessions/{sessionID}", contracth.RevokeCurrentUserSession)
					r.Post("/organizations/{organizationID}/switch", contracth.SwitchOrganization)

					r.Group(func(r chi.Router) {
						r.Use(mw.RequireRecentAuthenticationAPI)
						r.Post("/account/email-change/challenges", contracth.StartCurrentUserEmailChange)
						r.Post("/account/email-change/challenges/verify", contracth.VerifyCurrentUserEmailChange)
						r.Post("/account/password", contracth.AddCurrentUserPassword)
						r.Post("/account/auth-methods/google", contracth.LinkCurrentUserGoogle)
						r.Post("/account/auth-methods/apple", contracth.LinkCurrentUserApple)
						r.Post("/account/auth-methods/microsoft", contracth.LinkCurrentUserMicrosoft)
						r.Delete("/account/auth-methods/{provider}", contracth.UnlinkCurrentUserAuthMethod)
						r.Delete("/account/passkeys/{passkeyID}", contracth.DeleteCurrentUserPasskey)
						r.Put("/users/password", contracth.SetCurrentUserPassword)
						r.Post("/passkeys/register/options", contracth.BeginPasskeyRegistration)
						r.Post("/passkeys/register/finish", contracth.FinishPasskeyRegistration)
					})
				})

				// Optional direct organization management for authenticated apps.
				r.Group(func(r chi.Router) {
					r.Use(mw.RequirePublicOrganizationManagement)

					r.Get("/organizations/{organizationID}", contracth.GetPublicOrganization)
					r.Get("/organizations/{organizationID}/members", contracth.ListPublicOrganizationMembers)
					r.Get("/organizations/{organizationID}/members/{userID}", contracth.GetPublicOrganizationMember)
					r.Get("/organizations/{organizationID}/invitations", contracth.ListPublicOrganizationInvitations)
					r.Get("/organizations/{organizationID}/invitations/{invitationID}", contracth.GetPublicOrganizationInvitation)
					r.Get("/users/{userID}/memberships", contracth.ListPublicUserMemberships)

					r.Group(func(r chi.Router) {
						r.Use(mw.RequireAPICSRF)
						r.Use(mw.RequireRecentAuthenticationAPI)

						r.Patch("/organizations/{organizationID}", contracth.UpdatePublicOrganization)
						r.Patch("/organizations/{organizationID}/members/{userID}", contracth.UpdatePublicOrganizationMember)
						r.Post("/organizations/{organizationID}/invitations/{invitationID}/revoke", contracth.RevokePublicOrganizationInvitation)
					})
				})
			})

		})

		// Internal server-to-server organization management.
		r.Route("/internal/v1", func(r chi.Router) {
			r.Use(mw.RequireInternalAPIAuth)

			r.Post("/organizations", contracth.CreateInternalOrganization)
			r.Post("/organizations/{organizationID}/ownership-transfer", contracth.TransferInternalOrganizationOwnership)
			r.Get("/organizations/{organizationID}/invitations", contracth.ListInternalOrganizationInvitations)
			r.Post("/organizations/{organizationID}/invitations", contracth.CreateInternalOrganizationInvitation)
			r.Post("/organizations/{organizationID}/invitations/{invitationID}/revoke", contracth.RevokeInternalOrganizationInvitation)
			r.Post("/organizations/{organizationID}/invitations/{invitationID}/resend", contracth.ResendInternalOrganizationInvitation)

			r.Patch("/organizations/{organizationID}/members/{userID}", contracth.UpdateInternalOrganizationMember)

			r.Delete("/organizations/{organizationID}", contracth.DeleteInternalOrganization)
			r.Delete("/organizations/{organizationID}/members/{userID}", contracth.RemoveInternalOrganizationMember)

			r.Get("/users/{userID}", contracth.GetInternalUser)
			r.Delete("/users/{userID}", contracth.DeleteInternalUser)
		})
	})

	meta.RegisterStatic(r, meta.StaticConfig{Dev: cfg.Dev})
}

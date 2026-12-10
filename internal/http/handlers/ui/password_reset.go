package ui

import (
	"errors"
	"net/http"
	"time"

	"github.com/a-h/templ"
	"github.com/authara-org/authara/internal/challenge"
	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/http/kit/httpctx"
	"github.com/authara-org/authara/internal/http/kit/httputil"
	"github.com/authara-org/authara/internal/http/kit/redirect"
	"github.com/authara-org/authara/internal/http/kit/render"
	"github.com/authara-org/authara/internal/http/kit/validation"
	authview "github.com/authara-org/authara/internal/http/templates/auth"
	"github.com/authara-org/authara/internal/http/templates/components/toast"
	"github.com/authara-org/authara/internal/identity"
	"github.com/authara-org/authara/internal/session"
	"github.com/authara-org/authara/internal/store"
	"github.com/google/uuid"
)

type passwordResetFormInput struct {
	Email       string
	NewPassword string
}

func (h *UIHandler) PasswordResetPage(w http.ResponseWriter, r *http.Request) {
	_ = h.Render(w, r, http.StatusOK, authview.PasswordReset())
}

func (h *UIHandler) PasswordResetRequestPost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	form, err := h.parsePasswordResetForm(r)
	if err != nil {
		h.renderFormError(
			w,
			r,
			http.StatusUnprocessableEntity,
			"Please provide a valid email and password.",
			authview.PasswordResetForm(),
		)
		return
	}

	if !validation.IsValidEmail(form.Email) {
		h.renderFormError(
			w,
			r,
			http.StatusUnprocessableEntity,
			"Please provide a valid email address.",
			authview.PasswordResetForm(),
		)
		return
	}
	if err := h.Auth.ValidatePassword(ctx, form.NewPassword); err != nil {
		if status, message, ok := h.passwordPolicyError(err); ok {
			h.renderFormError(w, r, status, message, authview.PasswordResetForm())
			return
		}
		h.renderInternalError(w, r)
		return
	}

	allowed, err := h.Limiter.AllowPasswordResetAttempt(ctx, httputil.ClientIP(r), form.Email)
	if status, message, ok := h.rateLimitResult(allowed, err, "Too many reset attempts. Please try again later."); !ok {
		h.renderFormError(
			w,
			r,
			status,
			message,
			authview.PasswordResetForm(),
		)
		return
	}

	passwordHash, err := h.Auth.HashPassword(ctx, form.NewPassword)
	if err != nil {
		if status, message, ok := h.passwordPolicyError(err); ok {
			h.renderFormError(w, r, status, message, authview.PasswordResetForm())
			return
		}
		h.renderInternalError(w, r)
		return
	}

	var challengeID string

	user, err := h.Auth.GetUserByEmail(ctx, form.Email)
	switch {
	case err == nil:
		id, err := h.Challenge.CreatePasswordResetChallenge(
			ctx,
			challenge.CreatePasswordResetChallengeInput{
				Scope:        h.passwordResetScope(r),
				UserID:       user.ID,
				Email:        user.Email,
				PasswordHash: passwordHash,
			},
			time.Now().UTC(),
		)
		if err != nil {
			h.renderFormError(
				w,
				r,
				http.StatusUnprocessableEntity,
				"Could not start password reset. Please try again.",
				authview.PasswordResetForm(),
			)
			return
		}
		challengeID = id.String()

	case err == store.ErrUserNotFound:
		// Opaque challenge to avoid user enumeration.
		id, err := h.Challenge.CreateOpaqueChallenge(
			ctx,
			time.Now().UTC(),
			domain.ChallengePurposePasswordReset,
			form.Email,
		)
		if err != nil {
			h.renderFormError(
				w,
				r,
				http.StatusUnprocessableEntity,
				"Could not start password reset. Please try again.",
				authview.PasswordResetForm(),
			)
			return
		}
		challengeID = id.String()

	default:
		h.renderFormError(
			w,
			r,
			http.StatusUnprocessableEntity,
			"Could not start password reset. Please try again.",
			authview.PasswordResetForm(),
		)
		return
	}

	_ = h.renderVerifyChallengeRedirect(
		w,
		r,
		VerifyChallengeActionPasswordReset,
		challengeID,
		httpctx.ReturnToOrManualDefault(ctx, "/auth/login"),
	)
}

func (h *UIHandler) parsePasswordResetForm(r *http.Request) (*passwordResetFormInput, error) {
	if err := r.ParseForm(); err != nil {
		return nil, err
	}

	email := identity.CanonicalEmail(r.FormValue("email"))

	return &passwordResetFormInput{
		Email:       email,
		NewPassword: r.FormValue("new_password"),
	}, nil
}

func (h *UIHandler) verifyPasswordResetChallengePost(
	w http.ResponseWriter,
	r *http.Request,
	challengeIDStr string,
	challengeID uuid.UUID,
	code string,
) {
	ctx := r.Context()

	scope := h.passwordResetScope(r)
	err := h.Challenge.CompleteScopedPasswordReset(
		ctx,
		challengeID,
		code,
		h.Verification,
		time.Now().UTC(),
		scope,
	)
	if err != nil {
		message := h.verifyChallengeErrorMessage(err)
		if errors.Is(err, challenge.ErrPasswordResetUnavailable) {
			message = "Password reset is no longer available for this request. Start again or sign in with your configured provider or passkey."
		}
		h.renderVerifyChallengeError(
			w,
			r,
			VerifyChallengeActionPasswordReset,
			challengeIDStr,
			message,
		)
		return
	}

	session.ClearSessionCookies(w)
	if scope != "" {
		redirect.Redirect(w, r, httpctx.ReturnToOrManualDefault(ctx, "/auth/setup"), http.StatusSeeOther)
		return
	}

	c := templ.Join(
		authview.Login(h.OAuthProviders.Providers, h.usernameLoginEnabled(), h.appName()),
		toast.ToastMessage(toast.Success, "Your password has been reset. Please sign in again."),
	)

	_ = render.IntoBody(
		h.Render,
		w,
		r,
		http.StatusOK,
		httpctx.ReturnToOrManualDefault(ctx, "/auth/login"),
		c,
	)
}

func (h *UIHandler) passwordResetScope(r *http.Request) challenge.PasswordResetScope {
	target, _ := httpctx.ReturnTo(r.Context())
	if redirect.StaffRecovery(target) {
		return challenge.PasswordResetStaff
	}
	audience, _ := redirect.ManagementRecoveryAudience(target)
	return challenge.PasswordResetScope(audience)
}

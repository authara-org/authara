package ui

import (
	"errors"
	"net/http"

	"github.com/authara-org/authara/internal/auth"
	"github.com/authara-org/authara/internal/http/kit/httputil"
	"github.com/authara-org/authara/internal/http/kit/redirect"
	authview "github.com/authara-org/authara/internal/http/templates/auth"
)

func (h *UIHandler) SetupPage(w http.ResponseWriter, r *http.Request) {
	h.renderSetup(w, r, h.Auth.InstallationClaimStatus(r.Context()), auth.StaffPasswordInput{})
}

func (h *UIHandler) SetupPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.renderRequestError(w, r, http.StatusBadRequest, "Invalid setup form.")
		return
	}
	allowed, err := h.Limiter.AllowChallengeVerifyAttempt(r.Context(), httputil.ClientIP(r))
	if status, message, ok := h.rateLimitResult(allowed, err, "Too many setup attempts. Try again later."); !ok {
		h.renderRequestError(w, r, status, message)
		return
	}
	in := auth.StaffPasswordInput{
		Email: r.PostForm.Get("email"), Password: r.PostForm.Get("password"),
	}
	if h.usernameLoginEnabled() {
		in.Username = r.PostForm.Get("username")
	}
	err = h.Auth.ClaimInstallation(r.Context(), r.PostForm.Get("setup_key"), in)
	if err == nil || errors.Is(err, auth.ErrSetupSealed) {
		redirect.Redirect(w, r, "/auth/setup", http.StatusSeeOther)
		return
	}
	h.renderSetup(w, r, err, in)
}

func (h *UIHandler) renderSetup(w http.ResponseWriter, r *http.Request, err error, in auth.StaffPasswordInput) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	status := http.StatusOK
	page := authview.SetupState{AppName: h.appName(), UsernameEnabled: h.usernameLoginEnabled(), Email: in.Email, Username: in.Username}
	page.RequireVerification = h.Config != nil && h.Config.CurrentAuthentication().EmailVerificationRequired
	switch {
	case err == nil:
	case errors.Is(err, auth.ErrSetupSealed):
		page.Ready = true
	case errors.Is(err, auth.ErrSetupUnavailable):
		page.Unavailable = true
	case errors.Is(err, auth.ErrSetupKey):
		status, page.Message, page.Field = http.StatusUnprocessableEntity, "The setup key is invalid. Check the key configured for this installation.", "setup-key"
	case errors.Is(err, auth.ErrStaffEmail):
		status, page.Message, page.Field = http.StatusUnprocessableEntity, "Enter a valid email address.", "setup-email"
	case errors.Is(err, auth.ErrStaffRecipient):
		status, page.Message, page.Field = http.StatusUnprocessableEntity, "Use an address allowed by this installation.", "setup-email"
	default:
		if code, message, ok := h.passwordPolicyError(err); ok {
			status, page.Message, page.Field = code, message, "setup-password"
		} else if in.Username != "" && auth.ValidateUsername(in.Username) != nil {
			status, page.Message, page.Field = http.StatusUnprocessableEntity, "Enter a valid username.", "setup-username"
		} else {
			status, page.Message = http.StatusServiceUnavailable, "Setup could not complete. Try again or check the installation logs."
		}
	}
	_ = h.Render(w, r, status, authview.InstallationSetup(page))
}

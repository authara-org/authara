package ui

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/authara-org/authara/internal/auth"
	"github.com/authara-org/authara/internal/http/kit/httputil"
	"github.com/authara-org/authara/internal/http/kit/redirect"
	adminview "github.com/authara-org/authara/internal/http/templates/admin"
	authview "github.com/authara-org/authara/internal/http/templates/auth"
	"github.com/authara-org/authara/internal/store"
)

func (h *UIHandler) AdminStaffPage(w http.ResponseWriter, r *http.Request) {
	h.renderStaffAdmin(w, r, http.StatusOK, "", "")
}

func (h *UIHandler) renderStaffAdmin(w http.ResponseWriter, r *http.Request, status int, message, email string) {
	actor, ok := h.adminActorFromRequest(w, r)
	if !ok {
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 || page > 10000 {
		page = 1
	}
	const pageSize = 50
	invites, err := h.Auth.ListStaffInvitations(r.Context(), actor.UserID, (page-1)*pageSize)
	if errors.Is(err, auth.ErrStaffInviteForbidden) {
		h.renderUnauthorized(w, r)
		return
	}
	if err != nil {
		h.renderInternalError(w, r)
		return
	}
	hasNext := len(invites) > pageSize
	if hasNext {
		invites = invites[:pageSize]
	}
	w.Header().Set("Cache-Control", "no-store")
	_ = h.Render(w, r, status, adminview.Staff(invites, time.Now().UTC(), page, hasNext, message, email, h.adminFeatures()))
}

func (h *UIHandler) AdminStaffInvitePost(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminActorFromRequest(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		h.renderRequestError(w, r, http.StatusBadRequest, "Invalid form.")
		return
	}
	email := r.PostForm.Get("email")
	err := h.Auth.InviteStaff(r.Context(), actor.UserID, email, time.Now().UTC())
	h.finishStaffAdmin(w, r, err, email)
}

func (h *UIHandler) AdminStaffReissuePost(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminActorFromRequest(w, r)
	if !ok {
		return
	}
	id, ok := h.parseUUIDParam(w, r, "invitationID")
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		h.renderRequestError(w, r, http.StatusBadRequest, "Invalid form.")
		return
	}
	issued, err := time.Parse(time.RFC3339Nano, r.PostForm.Get("issued_at"))
	if err != nil {
		h.renderRequestError(w, r, http.StatusBadRequest, "Open the Staff page before reissuing this invitation.")
		return
	}
	err = h.Auth.ReissueStaffInvitation(r.Context(), actor.UserID, id, issued, time.Now().UTC())
	h.finishStaffAdmin(w, r, err, "")
}

func (h *UIHandler) AdminStaffRevokePost(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminActorFromRequest(w, r)
	if !ok {
		return
	}
	id, ok := h.parseUUIDParam(w, r, "invitationID")
	if !ok {
		return
	}
	err := h.Auth.RevokeStaffInvitation(r.Context(), actor.UserID, id, time.Now().UTC())
	h.finishStaffAdmin(w, r, err, "")
}

func (h *UIHandler) finishStaffAdmin(w http.ResponseWriter, r *http.Request, err error, email string) {
	status := http.StatusUnprocessableEntity
	var message string
	switch {
	case err == nil:
		redirect.Redirect(w, r, "/auth/admin/staff", http.StatusSeeOther)
		return
	case errors.Is(err, auth.ErrStaffEmail):
		message = "Enter a valid work email address."
	case errors.Is(err, auth.ErrStaffRecipient):
		message = "This installation does not allow delivery to that address."
	case errors.Is(err, auth.ErrUserAlreadyExists):
		status, message = http.StatusConflict, "That address already belongs to an Authara account. Invite a different work email."
	case errors.Is(err, auth.ErrStaffInvitePending):
		status, message = http.StatusConflict, "An open invitation already exists for that address. Use Reissue to send a new link."
	case errors.Is(err, auth.ErrStaffInviteUnavailable), errors.Is(err, store.ErrStaffInvitationNotFound):
		status, message = http.StatusConflict, "This invitation changed. Review the current status before trying again."
	case errors.Is(err, auth.ErrStaffInviteDelivery):
		message = "Staff invitation delivery is unavailable. Check SMTP and the Staff invitation template."
	case errors.Is(err, auth.ErrStaffInviteForbidden):
		h.renderUnauthorized(w, r)
		return
	default:
		h.renderInternalError(w, r)
		return
	}
	h.renderStaffAdmin(w, r, status, message, email)
}

func (h *UIHandler) StaffAcceptancePage(w http.ResponseWriter, r *http.Request) {
	h.renderStaffAcceptance(w, r, http.StatusOK, authview.StaffAcceptanceState{
		Ready: r.URL.Query().Get("ready") == "1",
	})
}

func (h *UIHandler) StaffAcceptancePreviewPost(w http.ResponseWriter, r *http.Request) {
	proof, ok := h.staffAcceptanceProof(w, r)
	if !ok {
		return
	}
	preview, err := h.Auth.PreviewStaffInvitation(r.Context(), proof, time.Now().UTC())
	if err != nil {
		h.staffAcceptanceError(w, r, proof, err)
		return
	}
	h.renderStaffAcceptance(w, r, http.StatusOK, authview.StaffAcceptanceState{Email: preview.Email, Proof: proof})
}

func (h *UIHandler) StaffAcceptancePost(w http.ResponseWriter, r *http.Request) {
	proof, ok := h.staffAcceptanceProof(w, r)
	if !ok {
		return
	}
	if err := h.Auth.AcceptStaffInvitation(r.Context(), proof, r.PostForm.Get("password"), time.Now().UTC()); err != nil {
		h.staffAcceptanceError(w, r, proof, err)
		return
	}
	redirect.Redirect(w, r, "/auth/staff/accept?ready=1", http.StatusSeeOther)
}

func (h *UIHandler) staffAcceptanceProof(w http.ResponseWriter, r *http.Request) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if err := r.ParseForm(); err != nil {
		h.renderRequestError(w, r, http.StatusBadRequest, "Invalid invitation form.")
		return "", false
	}
	allowed, err := h.Limiter.AllowChallengeVerifyAttempt(r.Context(), httputil.ClientIP(r))
	if status, message, ok := h.rateLimitResult(allowed, err, "Too many attempts. Try again later."); !ok {
		h.renderRequestError(w, r, status, message)
		return "", false
	}
	return r.PostForm.Get("proof"), true
}

func (h *UIHandler) staffAcceptanceError(w http.ResponseWriter, r *http.Request, proof string, err error) {
	if status, message, ok := h.passwordPolicyError(err); ok {
		preview, previewErr := h.Auth.PreviewStaffInvitation(r.Context(), proof, time.Now().UTC())
		if previewErr == nil {
			h.renderStaffAcceptance(w, r, status, authview.StaffAcceptanceState{Email: preview.Email, Proof: proof, Message: message})
			return
		}
		err = previewErr
	}
	switch {
	case errors.Is(err, auth.ErrUserAlreadyExists):
		h.renderStaffAcceptance(w, r, http.StatusConflict, authview.StaffAcceptanceState{Unavailable: true, Collision: true})
	case errors.Is(err, auth.ErrStaffInviteUnavailable), errors.Is(err, auth.ErrStaffRecipient):
		h.renderStaffAcceptance(w, r, http.StatusGone, authview.StaffAcceptanceState{Unavailable: true})
	default:
		h.renderRequestError(w, r, http.StatusServiceUnavailable, "Could not load your invitation. Try the original link again shortly.")
	}
}

func (h *UIHandler) renderStaffAcceptance(w http.ResponseWriter, r *http.Request, status int, page authview.StaffAcceptanceState) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	page.AppName = h.appName()
	page.SignInPath = h.StaffSignInPath
	if page.SignInPath == "" {
		page.SignInPath = "/"
		if h.UserUIEnabled == nil || h.UserUIEnabled() {
			page.SignInPath = redirect.WithReturnTo("/auth/login?switch_account=1", "/")
		}
	}
	_ = h.Render(w, r, status, authview.StaffAcceptance(page))
}

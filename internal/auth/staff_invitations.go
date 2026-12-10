package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/email"
	"github.com/authara-org/authara/internal/http/kit/validation"
	"github.com/authara-org/authara/internal/identity"
	"github.com/authara-org/authara/internal/session/roles"
	"github.com/authara-org/authara/internal/store"
	"github.com/google/uuid"
)

const StaffInvitationTTL = 72 * time.Hour

var (
	ErrStaffInviteUnavailable = errors.New("staff invitation unavailable")
	ErrStaffInvitePending     = errors.New("an open staff invitation already exists")
	ErrStaffInviteDelivery    = errors.New("staff invitation email delivery is unavailable")
	ErrStaffInviteForbidden   = errors.New("staff invitation operation is forbidden")
)

func (s *Service) ListStaffInvitations(ctx context.Context, actor uuid.UUID, offset int) ([]domain.StaffInvitation, error) {
	if err := s.requireStaffAdmin(ctx, actor); err != nil {
		return nil, err
	}
	return s.store.ListStaffInvitations(ctx, offset)
}

func (s *Service) InviteStaff(ctx context.Context, actor uuid.UUID, rawEmail string, now time.Time) error {
	recipient := identity.CanonicalEmail(rawEmail)
	if !validation.IsValidEmail(recipient) {
		return ErrStaffEmail
	}
	return s.tx.WithTransaction(ctx, func(ctx context.Context) error {
		if err := s.requireStaffAdmin(ctx, actor); err != nil {
			return err
		}
		if err := s.checkStaffInviteRecipient(ctx, recipient); err != nil {
			return err
		}
		proof, digest, err := generateStaffProof()
		if err != nil {
			return err
		}
		invite, err := s.store.CreateStaffInvitation(ctx, recipient, digest[:], actor, now, now.Add(StaffInvitationTTL))
		if store.IsUniqueViolation(err, "staff_invitations_open_email") {
			return ErrStaffInvitePending
		}
		if err != nil {
			return err
		}
		if err := s.queueStaffInvitation(ctx, invite, proof, digest, now); err != nil {
			return err
		}
		return s.auditStaffInvitation(ctx, &actor, "staff_invitation.issued", nil)
	})
}

func (s *Service) ReissueStaffInvitation(ctx context.Context, actor, id uuid.UUID, previousIssue, now time.Time) error {
	return s.tx.WithTransaction(ctx, func(ctx context.Context) error {
		if err := s.requireStaffAdmin(ctx, actor); err != nil {
			return err
		}
		invite, err := s.store.GetStaffInvitationForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if invite.AcceptedAt != nil || invite.RevokedAt != nil {
			return ErrStaffInviteUnavailable
		}
		if !invite.IssuedAt.Equal(previousIssue) {
			return nil
		}
		if err := s.checkStaffInviteRecipient(ctx, invite.Email); err != nil {
			return err
		}
		proof, digest, err := generateStaffProof()
		if err != nil {
			return err
		}
		if err := s.store.DiscardStaffInvitationMail(ctx, invite.EmailJobID); err != nil {
			return err
		}
		if err := s.queueStaffInvitation(ctx, invite, proof, digest, now); err != nil {
			return err
		}
		return s.auditStaffInvitation(ctx, &actor, "staff_invitation.reissued", nil)
	})
}

func (s *Service) RevokeStaffInvitation(ctx context.Context, actor, id uuid.UUID, now time.Time) error {
	return s.tx.WithTransaction(ctx, func(ctx context.Context) error {
		if err := s.requireStaffAdmin(ctx, actor); err != nil {
			return err
		}
		invite, err := s.store.GetStaffInvitationForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if invite.RevokedAt != nil {
			return nil
		}
		if invite.AcceptedAt != nil {
			return ErrStaffInviteUnavailable
		}
		if err := s.store.DiscardStaffInvitationMail(ctx, invite.EmailJobID); err != nil {
			return err
		}
		if err := s.store.RevokeStaffInvitation(ctx, id, now); err != nil {
			return err
		}
		return s.auditStaffInvitation(ctx, &actor, "staff_invitation.revoked", nil)
	})
}

func (s *Service) PreviewStaffInvitation(ctx context.Context, proof string, now time.Time) (domain.StaffInvitation, error) {
	return s.loadStaffProof(ctx, proof, now, false)
}

func (s *Service) AcceptStaffInvitation(ctx context.Context, proof, password string, now time.Time) error {
	preview, err := s.loadStaffProof(ctx, proof, now, false)
	if err != nil {
		return err
	}
	identity, hash, err := s.prepareStaffPassword(ctx, StaffPasswordInput{Email: preview.Email, Password: password})
	if err != nil {
		return err
	}
	return s.tx.WithTransaction(ctx, func(ctx context.Context) error {
		current, err := s.loadStaffProof(ctx, proof, now, true)
		if err != nil {
			return err
		}
		if current.ID != preview.ID || current.Email != preview.Email {
			return ErrStaffInviteUnavailable
		}
		if err := s.checkStaffInviteRecipient(ctx, current.Email); err != nil {
			return err
		}
		verifiedAt := time.Now().UTC()
		identity.EmailVerifiedAt = &verifiedAt
		user, err := s.createStaffPassword(ctx, identity, hash, verifiedAt)
		if err != nil {
			return err
		}
		if err := s.store.DiscardStaffInvitationMail(ctx, current.EmailJobID); err != nil {
			return err
		}
		if err := s.store.AcceptStaffInvitation(ctx, current.ID, user.ID, verifiedAt); err != nil {
			return err
		}
		return s.auditStaffInvitation(ctx, nil, "staff_invitation.accepted", &user.ID)
	})
}

func (s *Service) requireStaffAdmin(ctx context.Context, userID uuid.UUID) error {
	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return err
	}
	if user.DisabledAt != nil || !user.AccountKind.Valid() {
		return ErrStaffInviteForbidden
	}
	allowed, err := s.store.UserHasPlatformRole(ctx, userID, roles.DBAdminRoleName)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrStaffInviteForbidden
	}
	return nil
}

func (s *Service) checkStaffInviteRecipient(ctx context.Context, recipient string) error {
	if err := s.checkStaffRecipient(ctx, recipient); err != nil {
		return err
	}
	exists, err := s.store.UserExistsByEmail(ctx, recipient)
	if err != nil {
		return err
	}
	if exists {
		return ErrUserAlreadyExists
	}
	return nil
}

func generateStaffProof() (string, [sha256.Size]byte, error) {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", [sha256.Size]byte{}, err
	}
	return base64.RawURLEncoding.EncodeToString(token[:]), sha256.Sum256(token[:]), nil
}

func (s *Service) loadStaffProof(ctx context.Context, proof string, now time.Time, lock bool) (domain.StaffInvitation, error) {
	proof = strings.TrimSpace(proof)
	if len(proof) != base64.RawURLEncoding.EncodedLen(32) {
		return domain.StaffInvitation{}, ErrStaffInviteUnavailable
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(proof)
	if err != nil {
		return domain.StaffInvitation{}, ErrStaffInviteUnavailable
	}
	digest := sha256.Sum256(raw)
	invite, err := s.store.GetStaffInvitationByProof(ctx, digest[:], lock)
	if errors.Is(err, store.ErrStaffInvitationNotFound) {
		return domain.StaffInvitation{}, ErrStaffInviteUnavailable
	}
	if err != nil {
		return domain.StaffInvitation{}, err
	}
	if lock && time.Now().After(now) {
		now = time.Now().UTC()
	}
	if invite.Status(now) != domain.StaffInvitationPending {
		return domain.StaffInvitation{}, ErrStaffInviteUnavailable
	}
	return invite, nil
}

func (s *Service) queueStaffInvitation(ctx context.Context, invite domain.StaffInvitation, proof string, digest [sha256.Size]byte, now time.Time) error {
	origin, err := url.Parse(s.staffInvitationOrigin)
	if err != nil || origin.Host == "" || (origin.Scheme != "http" && origin.Scheme != "https") || !s.staffInvitationEmailEnabled {
		return ErrStaffInviteDelivery
	}
	link := url.URL{Scheme: origin.Scheme, Host: origin.Host, Path: "/auth/staff/accept", Fragment: proof}
	expiresAt := now.Add(StaffInvitationTTL)
	job, err := email.EnqueueJob(ctx, s.store, invite.Email, domain.EmailTemplateStaffInvitation, email.TemplateData{
		email.TemplateVariableInviteURL: link.String(),
		email.TemplateVariableExpiresAt: email.OccurredAt(expiresAt),
	}, now)
	if err != nil {
		return err
	}
	if job.ID == uuid.Nil {
		return ErrStaffInviteDelivery
	}
	return s.store.SetStaffInvitationDelivery(ctx, invite.ID, job.ID, digest[:], now, expiresAt)
}

func (s *Service) auditStaffInvitation(ctx context.Context, actor *uuid.UUID, action string, target *uuid.UUID) error {
	_, err := s.store.CreateAdminAuditEvent(ctx, domain.AdminAuditEvent{
		ActorUserID: actor, Action: action, TargetUserID: target,
	})
	return err
}

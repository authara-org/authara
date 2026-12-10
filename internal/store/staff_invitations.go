package store

import (
	"context"
	"errors"
	"time"

	"github.com/authara-org/authara/internal/domain"
	"github.com/google/uuid"
)

var ErrStaffInvitationNotFound = errors.New("staff invitation not found")

const staffInvitationColumns = `
	i.id, i.email, i.created_at, i.issued_at, i.expires_at, i.revoked_at, i.accepted_at,
	i.accepted_user_id, i.email_job_id`

func scanStaffInvitation(row rowScanner, invite *domain.StaffInvitation) error {
	return row.Scan(&invite.ID, &invite.Email, &invite.CreatedAt, &invite.IssuedAt,
		&invite.ExpiresAt, &invite.RevokedAt, &invite.AcceptedAt,
		&invite.AcceptedUserID, &invite.EmailJobID)
}

func (s *Store) CreateStaffInvitation(ctx context.Context, email string, digest []byte, inviter uuid.UUID, issuedAt, expiresAt time.Time) (domain.StaffInvitation, error) {
	var invite domain.StaffInvitation
	err := scanStaffInvitation(s.queryRow(ctx, `
		INSERT INTO staff_invitations AS i (email, token_digest, invited_by_user_id, issued_at, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING `+staffInvitationColumns, email, digest, inviter, issuedAt, expiresAt), &invite)
	return invite, err
}

func (s *Store) GetStaffInvitationForUpdate(ctx context.Context, id uuid.UUID) (domain.StaffInvitation, error) {
	var invite domain.StaffInvitation
	err := scanStaffInvitation(s.queryRow(ctx, `SELECT `+staffInvitationColumns+`
		FROM staff_invitations i WHERE i.id = $1 FOR UPDATE`, id), &invite)
	return invite, mapNoRows(err, ErrStaffInvitationNotFound)
}

func (s *Store) GetStaffInvitationByProof(ctx context.Context, digest []byte, lock bool) (domain.StaffInvitation, error) {
	query := `SELECT ` + staffInvitationColumns + ` FROM staff_invitations i WHERE i.token_digest = $1`
	if lock {
		query += " FOR UPDATE"
	}
	var invite domain.StaffInvitation
	err := scanStaffInvitation(s.queryRow(ctx, query, digest), &invite)
	return invite, mapNoRows(err, ErrStaffInvitationNotFound)
}

func (s *Store) ListStaffInvitations(ctx context.Context, offset int) ([]domain.StaffInvitation, error) {
	rows, err := s.queryRows(ctx, `
		SELECT `+staffInvitationColumns+`, COALESCE(j.status, '')
		FROM staff_invitations i LEFT JOIN email_jobs j ON j.id = i.email_job_id
		ORDER BY i.created_at DESC, i.id DESC LIMIT 51 OFFSET $1`, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var invites []domain.StaffInvitation
	for rows.Next() {
		var i domain.StaffInvitation
		if err := rows.Scan(&i.ID, &i.Email, &i.CreatedAt, &i.IssuedAt, &i.ExpiresAt,
			&i.RevokedAt, &i.AcceptedAt, &i.AcceptedUserID, &i.EmailJobID, &i.DeliveryStatus); err != nil {
			return nil, err
		}
		invites = append(invites, i)
	}
	return invites, rows.Err()
}

func (s *Store) SetStaffInvitationDelivery(ctx context.Context, id, jobID uuid.UUID, digest []byte, issuedAt, expiresAt time.Time) error {
	_, err := s.exec(ctx, `
		UPDATE staff_invitations SET token_digest = $2, issued_at = $3, expires_at = $4, email_job_id = $5
		WHERE id = $1`, id, digest, issuedAt, expiresAt, jobID)
	return err
}

func (s *Store) RevokeStaffInvitation(ctx context.Context, id uuid.UUID, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE staff_invitations SET revoked_at = $2 WHERE id = $1`, id, now)
	return err
}

func (s *Store) AcceptStaffInvitation(ctx context.Context, id, userID uuid.UUID, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE staff_invitations SET accepted_at = $2, accepted_user_id = $3 WHERE id = $1`, id, now, userID)
	return err
}

func (s *Store) DiscardStaffInvitationMail(ctx context.Context, jobID *uuid.UUID) error {
	if jobID == nil {
		return nil
	}
	_, err := s.exec(ctx, `DELETE FROM email_jobs WHERE id = $1 AND template = $2 AND status IN ('pending', 'processing')`,
		*jobID, domain.EmailTemplateStaffInvitation)
	return err
}

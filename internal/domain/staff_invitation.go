package domain

import (
	"time"

	"github.com/google/uuid"
)

type StaffInvitationStatus string

const (
	StaffInvitationPending  StaffInvitationStatus = "Pending"
	StaffInvitationExpired  StaffInvitationStatus = "Expired"
	StaffInvitationRevoked  StaffInvitationStatus = "Revoked"
	StaffInvitationAccepted StaffInvitationStatus = "Accepted"
)

type StaffInvitation struct {
	ID             uuid.UUID
	Email          string
	CreatedAt      time.Time
	IssuedAt       time.Time
	ExpiresAt      time.Time
	RevokedAt      *time.Time
	AcceptedAt     *time.Time
	AcceptedUserID *uuid.UUID
	EmailJobID     *uuid.UUID
	DeliveryStatus EmailJobStatus
}

func (i StaffInvitation) Status(now time.Time) StaffInvitationStatus {
	switch {
	case i.AcceptedAt != nil:
		return StaffInvitationAccepted
	case i.RevokedAt != nil:
		return StaffInvitationRevoked
	case !i.ExpiresAt.After(now):
		return StaffInvitationExpired
	default:
		return StaffInvitationPending
	}
}

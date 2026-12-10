package domain

import (
	"time"

	"github.com/google/uuid"
)

type AccountKind string

const (
	AccountKindStandard AccountKind = "standard"
	AccountKindStaff    AccountKind = "staff"
)

func (k AccountKind) Valid() bool {
	return k == AccountKindStandard || k == AccountKindStaff
}

type User struct {
	AccountKind AccountKind
	ID          uuid.UUID
	CreatedAt   time.Time
	UpdatedAt   time.Time

	DisabledAt *time.Time

	Email           string
	EmailVerifiedAt *time.Time
	Username        string
}

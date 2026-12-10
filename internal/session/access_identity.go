package session

import (
	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/session/roles"
	"github.com/google/uuid"
)

type AccessIdentity struct {
	UserID           uuid.UUID
	SessionID        uuid.UUID
	OrganizationID   uuid.UUID
	OrganizationRole domain.OrganizationRole
	Roles            roles.Roles
	EmailVerified    bool
	AccountKind      domain.AccountKind
}

func (i AccessIdentity) HasOrganization() bool {
	return i.OrganizationID != uuid.Nil
}

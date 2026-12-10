package ui

import (
	"testing"

	"github.com/authara-org/authara/internal/domain"

	"github.com/authara-org/authara/internal/session"
	"github.com/google/uuid"
)

func TestOrganizationSetupReturnTo(t *testing.T) {
	if got := organizationSetupReturnTo(session.Credentials{}, "/app"); got != "/auth/organizations/setup?return_to=%2Fapp" {
		t.Fatalf("orgless return path = %q", got)
	}
	if got := organizationSetupReturnTo(session.Credentials{}, "/auth/invitations/accept?token=abc"); got != "/auth/invitations/accept?token=abc" {
		t.Fatalf("invitation return path = %q", got)
	}
	if got := organizationSetupReturnTo(session.Credentials{ActiveOrganizationID: uuid.New()}, "/app"); got != "/app" {
		t.Fatalf("organization-backed return path = %q", got)
	}
}

func TestOrganizationSetupRoutingPreservesNativeManagementReturn(t *testing.T) {
	standard := session.Credentials{AccountKind: domain.AccountKindStandard}
	for _, target := range []string{"/auth/admin/staff", "/auth/operator/settings?tab=mail"} {
		if got := organizationSetupReturnTo(standard, target); got != target {
			t.Fatalf("management return = %q, want %q", got, target)
		}
	}
	const app = "/application"
	if got := organizationSetupReturnTo(standard, app); got == app {
		t.Fatal("standard app session skipped organization setup")
	}
	staff := session.Credentials{AccountKind: domain.AccountKindStaff}
	if got := organizationSetupReturnTo(staff, app); got != app {
		t.Fatalf("staff app return = %q, want %q", got, app)
	}
}

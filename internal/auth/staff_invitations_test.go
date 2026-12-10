package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/email"
	"github.com/authara-org/authara/internal/session/roles"
	"github.com/authara-org/authara/internal/testutil"
)

func TestStaffInviteReissueAndExplicitVerifiedAcceptance(t *testing.T) {
	tdb := testutil.OpenTestDB(t)
	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		admin, err := tdb.Store.CreateUser(ctx, domain.User{Email: "staff-admin@example.test", Username: "staff-invite-admin"})
		if err != nil {
			t.Fatal(err)
		}
		svc := New(Config{Store: tdb.Store, Tx: tdb.Tx, StaffInvitationOrigin: "https://auth.example.test", StaffInvitationEmailEnabled: true})
		now := time.Now().UTC().Truncate(time.Microsecond)
		const recipient = "new-staff@example.test"
		if err := svc.InviteStaff(ctx, admin.ID, recipient, now); !errors.Is(err, ErrStaffInviteForbidden) {
			t.Fatalf("ordinary account invited staff: %v", err)
		}
		if err := tdb.Store.AddUserPlatformRoleByName(ctx, admin.ID, roles.DBAdminRoleName); err != nil {
			t.Fatal(err)
		}
		if err := svc.InviteStaff(ctx, admin.ID, " New-Staff@example.test ", now); err != nil {
			t.Fatal(err)
		}
		proof := func() (domain.StaffInvitation, string) {
			t.Helper()
			invites, err := svc.ListStaffInvitations(ctx, admin.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, invite := range invites {
				if invite.Email != recipient {
					continue
				}
				if invite.EmailJobID == nil {
					t.Fatal("invitation has no delivery job")
				}
				job, err := tdb.Store.GetEmailJobByID(ctx, *invite.EmailJobID)
				if err != nil || job.ToEmail != recipient {
					t.Fatalf("incorrect invitation delivery: %v", err)
				}
				var fields email.TemplateData
				if err := json.Unmarshal(job.TemplateData, &fields); err != nil {
					t.Fatal(err)
				}
				link, err := url.Parse(fields[email.TemplateVariableInviteURL])
				if err != nil || link.Host != "auth.example.test" || link.RawQuery != "" || link.Fragment == "" {
					t.Fatal("proof is missing or exposed outside the canonical URL fragment")
				}
				return invite, link.Fragment
			}
			t.Fatal("missing invitation")
			return domain.StaffInvitation{}, ""
		}

		invite, first := proof()
		if _, err := svc.PreviewStaffInvitation(ctx, first, now); err != nil {
			t.Fatal(err)
		}
		if exists, err := tdb.Store.UserExistsByEmail(ctx, recipient); err != nil || exists {
			t.Fatalf("preview created an identity: %v", err)
		}
		if err := svc.ReissueStaffInvitation(ctx, admin.ID, invite.ID, invite.IssuedAt, now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		_, second := proof()
		if second == first {
			t.Fatal("reissue did not rotate proof")
		}
		if err := svc.ReissueStaffInvitation(ctx, admin.ID, invite.ID, invite.IssuedAt, now.Add(2*time.Second)); err != nil {
			t.Fatal(err)
		}
		_, duplicate := proof()
		if duplicate != second {
			t.Fatal("duplicate reissue rotated proof again")
		}
		if _, err := svc.PreviewStaffInvitation(ctx, first, now); !errors.Is(err, ErrStaffInviteUnavailable) {
			t.Fatalf("old proof remained valid: %v", err)
		}
		if err := svc.AcceptStaffInvitation(ctx, second, "test-password", now); err != nil {
			t.Fatal(err)
		}
		user, err := tdb.Store.GetUserByEmail(ctx, recipient)
		if err != nil || user.AccountKind != domain.AccountKindStaff || user.EmailVerifiedAt == nil || !strings.EqualFold(user.Email, recipient) {
			t.Fatalf("incorrect staff account or verification: %v", err)
		}
		if err := svc.AcceptStaffInvitation(ctx, second, "test-password", now); !errors.Is(err, ErrStaffInviteUnavailable) {
			t.Fatalf("replayed invitation: %v", err)
		}
		if roles, err := tdb.Store.GetUserPlatformRoleNames(ctx, user.ID); err != nil || len(roles) != 0 {
			t.Fatalf("staff invitation assigned platform roles: %v, %v", roles, err)
		}
	})
}

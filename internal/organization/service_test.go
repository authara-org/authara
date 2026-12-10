package organization

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/authara-org/authara/internal/config"
	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/email"
	"github.com/authara-org/authara/internal/store"
	"github.com/authara-org/authara/internal/testutil"
	"github.com/authara-org/authara/internal/webhook"
	"github.com/google/uuid"
)

type recordingPublisher struct {
	events []webhook.Envelope
}

func (p *recordingPublisher) Publish(ctx context.Context, evt webhook.Envelope) error {
	p.events = append(p.events, evt)
	return nil
}

func TestInvitationTokenHashing(t *testing.T) {
	raw, hash, err := generateInvitationToken()
	if err != nil {
		t.Fatalf("generateInvitationToken failed: %v", err)
	}
	if raw == "" {
		t.Fatal("expected raw token")
	}
	if hash == raw {
		t.Fatal("expected stored hash to differ from raw token")
	}

	got, err := hashInvitationToken(raw)
	if err != nil {
		t.Fatalf("hashInvitationToken failed: %v", err)
	}
	if got != hash {
		t.Fatalf("expected deterministic hash %q, got %q", hash, got)
	}
}

func TestNormalizeInvitationEmail(t *testing.T) {
	got, err := normalizeInvitationEmail(" Teammate@Example.COM ")
	if err != nil {
		t.Fatalf("normalizeInvitationEmail failed: %v", err)
	}
	if got != "teammate@example.com" {
		t.Fatalf("expected normalized email, got %q", got)
	}

	if _, err := normalizeInvitationEmail("not-an-email"); err == nil {
		t.Fatal("expected invalid email to fail")
	}
}

func TestNormalizeInvitationRoleAndMetadata(t *testing.T) {
	role, err := normalizeInvitationRole("")
	if err != nil || role != domain.OrganizationRoleMember {
		t.Fatalf("expected default member role, got %q, %v", role, err)
	}
	role, err = normalizeInvitationRole(domain.OrganizationRoleAdmin)
	if err != nil || role != domain.OrganizationRoleAdmin {
		t.Fatalf("expected admin role, got %q, %v", role, err)
	}
	if _, err := normalizeInvitationRole(domain.OrganizationRoleOwner); !errors.Is(err, ErrInvalidOrganizationRole) {
		t.Fatalf("expected owner invitation role to fail, got %v", err)
	}

	metadata, err := normalizeInvitationMetadata(map[string]any{"product_role": "manager"})
	if err != nil || string(metadata) != `{"product_role":"manager"}` {
		t.Fatalf("unexpected metadata normalization: %s, %v", metadata, err)
	}
	if _, err := normalizeInvitationMetadata(map[string]any{"too_large": string(make([]byte, maxInvitationMetadataBytes))}); !errors.Is(err, ErrInvalidOrganizationInvitationMetadata) {
		t.Fatalf("expected oversized metadata to fail, got %v", err)
	}
}

func TestInviteURLBuildsTokenURL(t *testing.T) {
	svc := New(Config{PublicURL: "https://auth.example.com"})
	profile := config.InvitationDeliveryProfile{
		Target: config.InvitationTargetHosted, EmailAction: config.InvitationEmailLinkAndCode, TokenTransport: config.InvitationTokenQuery,
	}
	got, err := svc.inviteURL(profile, "raw-token")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://auth.example.com/auth/invitations/accept?token=raw-token"
	if got != want {
		t.Fatalf("expected invite URL %q, got %q", want, got)
	}
}

func TestInviteURLBuildsExternalQueryAndFragmentLinks(t *testing.T) {
	svc := New(Config{})
	queryURL, err := svc.inviteURL(config.InvitationDeliveryProfile{
		Target:         config.InvitationTargetExternal,
		URL:            "https://app.example.com/invitations/accept?source=email",
		TokenTransport: config.InvitationTokenQuery,
	}, "raw token")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://app.example.com/invitations/accept?invitation_code=raw+token&source=email"; queryURL != want {
		t.Fatalf("query URL = %q, want %q", queryURL, want)
	}

	fragmentURL, err := svc.inviteURL(config.InvitationDeliveryProfile{
		Target:         config.InvitationTargetExternal,
		URL:            "https://links.example.com/invitations/accept",
		TokenTransport: config.InvitationTokenFragment,
	}, "raw token")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://links.example.com/invitations/accept#invitation_code=raw+token"; fragmentURL != want {
		t.Fatalf("fragment URL = %q, want %q", fragmentURL, want)
	}
}

func TestCreateInvitationRejectsUnknownDeliveryProfile(t *testing.T) {
	svc := New(Config{Mode: OrgModeMulti})
	_, err := svc.CreateInvitation(context.Background(), CreateInvitationInput{
		OrganizationID: uuid.New(), ActorUserID: uuid.New(), Email: "invitee@example.com", DeliveryProfile: "missing",
	})
	if !errors.Is(err, ErrInvalidInvitationDeliveryProfile) {
		t.Fatalf("CreateInvitation error = %v, want ErrInvalidInvitationDeliveryProfile", err)
	}
}

func TestInvitationDeliveryProfileUsesConfiguredDefault(t *testing.T) {
	svc := New(Config{
		DefaultInvitationDeliveryProfile: "mobile",
		InvitationDeliveryProfiles: map[string]config.InvitationDeliveryProfile{
			"mobile": {
				Target: config.InvitationTargetExternal, URL: "https://links.example.com/invitations/accept",
				EmailAction: config.InvitationEmailLinkAndCode, TokenTransport: config.InvitationTokenQuery,
			},
		},
	})
	key, profile, err := svc.invitationDeliveryProfile("")
	if err != nil || key != "mobile" || profile.URL != "https://links.example.com/invitations/accept" {
		t.Fatalf("key = %q, profile = %+v, err = %v", key, profile, err)
	}
}

func TestInvitationDeliveryProfileRejectsHostedWhenUserUIIsDisabled(t *testing.T) {
	svc := New(Config{
		UI: config.UIPolicyReaderFunc(func() config.UIPolicy { return config.UIPolicy{UserEnabled: false} }),
	})
	if _, _, err := svc.invitationDeliveryProfile(config.DefaultInvitationDeliveryProfile); !errors.Is(err, ErrInvalidInvitationDeliveryProfile) {
		t.Fatalf("invitationDeliveryProfile error = %v, want ErrInvalidInvitationDeliveryProfile", err)
	}
}

func TestHostedInvitationFallbackURLUsesExternalDefault(t *testing.T) {
	svc := New(Config{
		DefaultInvitationDeliveryProfile: "mobile",
		InvitationDeliveryProfiles: map[string]config.InvitationDeliveryProfile{
			"mobile": {
				Target: config.InvitationTargetExternal, URL: "https://links.example.com/invitations/accept?source=email",
				EmailAction: config.InvitationEmailLinkAndCode, TokenTransport: config.InvitationTokenQuery,
			},
		},
	})
	got, err := svc.HostedInvitationFallbackURL("raw-token")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://links.example.com/invitations/accept?invitation_code=raw-token&source=email"; got != want {
		t.Fatalf("fallback URL = %q, want %q", got, want)
	}
}

func TestOrganizationLifecycleWebhooks(t *testing.T) {
	tdb := testutil.OpenTestDB(t)

	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		pub := &recordingPublisher{}
		user, err := tdb.Store.CreateUser(ctx, domain.User{Email: "org-webhook@example.com", Username: "org-webhook"})
		if err != nil {
			t.Fatalf("CreateUser failed: %v", err)
		}

		svc := New(Config{
			Store:            tdb.Store,
			Tx:               tdb.Tx,
			Mode:             OrgModeMulti,
			WebhookPublisher: pub,
		})

		org, ownerMembership, err := svc.CreateOrganization(ctx, CreateOrganizationInput{
			Name:            "Webhook Org",
			CreatedByUserID: user.ID,
		})
		if err != nil {
			t.Fatalf("CreateOrganization failed: %v", err)
		}
		if _, err := svc.UpdateOrganization(ctx, org.ID, "Webhook Org Updated"); err != nil {
			t.Fatalf("UpdateOrganization failed: %v", err)
		}
		member, err := tdb.Store.CreateUser(ctx, domain.User{Email: "org-webhook-member@example.com", Username: "org-webhook-member"})
		if err != nil {
			t.Fatalf("CreateUser member failed: %v", err)
		}
		if _, err := tdb.Store.CreateOrganizationMembership(ctx, domain.OrganizationMembership{
			OrganizationID: org.ID,
			UserID:         member.ID,
			Role:           domain.OrganizationRoleMember,
		}); err != nil {
			t.Fatalf("CreateOrganizationMembership member failed: %v", err)
		}
		roleUpdate := UpdateOrganizationMemberInput{
			OrganizationID: org.ID,
			UserID:         member.ID,
			ActorUserID:    ownerMembership.UserID,
			Role:           domain.OrganizationRoleAdmin,
		}
		if _, err := svc.UpdateOrganizationMember(ctx, roleUpdate); err != nil {
			t.Fatalf("UpdateOrganizationMember failed: %v", err)
		}
		eventCount := len(pub.events)
		if _, err := svc.UpdateOrganizationMember(ctx, roleUpdate); err != nil {
			t.Fatalf("no-op UpdateOrganizationMember failed: %v", err)
		}
		if len(pub.events) != eventCount {
			t.Fatal("no-op role update published a webhook")
		}
		if err := svc.DeleteOrganizationMember(ctx, org.ID, member.ID); err != nil {
			t.Fatalf("DeleteOrganizationMember failed: %v", err)
		}

		for _, eventType := range []webhook.EventType{
			webhook.EventOrganizationCreated,
			webhook.EventOrganizationMembershipCreated,
			webhook.EventOrganizationUpdated,
			webhook.EventOrganizationMembershipUpdated,
			webhook.EventOrganizationMembershipDeleted,
		} {
			mustFindWebhookEvent(t, pub.events, eventType)
		}
		created := mustFindWebhookEvent(t, pub.events, webhook.EventOrganizationMembershipCreated)
		data, ok := created.Data.(webhook.OrganizationMembershipCreatedData)
		if !ok || !data.IsInitialMembership || data.InvitationID != nil || string(data.Metadata) != "{}" {
			t.Fatalf("unexpected initial membership webhook data: %#v", created.Data)
		}
		if got := testutil.CountEmailJobs(t, ctx, member.Email, domain.EmailTemplateOrganizationRoleChanged); got != 1 {
			t.Fatalf("organization-role-changed email jobs = %d, want 1", got)
		}
		roleData := testutil.LatestEmailTemplateData(t, ctx, member.Email, domain.EmailTemplateOrganizationRoleChanged)
		if roleData[email.TemplateVariablePreviousRole] != string(domain.OrganizationRoleMember) ||
			roleData[email.TemplateVariableRole] != string(domain.OrganizationRoleAdmin) {
			t.Fatalf("unexpected role-change template data: %#v", roleData)
		}
		if got := testutil.CountEmailJobs(t, ctx, member.Email, domain.EmailTemplateOrganizationMembershipRemoved); got != 1 {
			t.Fatalf("organization-membership-removed email jobs = %d, want 1", got)
		}
	})
}

func TestCreateOrganizationForOrglessUserInSingleMode(t *testing.T) {
	tdb := testutil.OpenTestDB(t)

	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		user, err := tdb.Store.CreateUser(ctx, domain.User{Email: "orgless-owner@example.com", Username: "orgless-owner"})
		if err != nil {
			t.Fatal(err)
		}
		svc := New(Config{Store: tdb.Store, Tx: tdb.Tx, Mode: OrgModeSingle})
		org, membership, err := svc.CreateOrganizationForOrglessUser(ctx, CreateOrganizationInput{
			Name:            "New Workspace",
			CreatedByUserID: user.ID,
		})
		if err != nil {
			t.Fatalf("CreateOrganizationForOrglessUser failed: %v", err)
		}
		if org.Kind != domain.OrganizationKindTeam || membership.OrganizationID != org.ID || membership.UserID != user.ID || membership.Role != domain.OrganizationRoleOwner {
			t.Fatalf("unexpected organization or membership: org=%+v membership=%+v", org, membership)
		}
		if _, _, err := svc.CreateOrganizationForOrglessUser(ctx, CreateOrganizationInput{
			Name:            "Second Workspace",
			CreatedByUserID: user.ID,
		}); !errors.Is(err, ErrOrganizationSingleMembershipConflict) {
			t.Fatalf("second organization error = %v, want ErrOrganizationSingleMembershipConflict", err)
		}
	})
}

func TestUpdateOrganizationMemberAuthorization(t *testing.T) {
	tdb := testutil.OpenTestDB(t)
	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		owner, err := tdb.Store.CreateUser(ctx, domain.User{Email: "role-owner@example.com", Username: "role-owner"})
		if err != nil {
			t.Fatal(err)
		}
		org, _, err := tdb.Store.EnsureOrganizationForUser(ctx, owner.ID, "Role Org", domain.OrganizationKindTeam)
		if err != nil {
			t.Fatal(err)
		}
		createMember := func(email string, role domain.OrganizationRole) domain.User {
			t.Helper()
			user, err := tdb.Store.CreateUser(ctx, domain.User{Email: email, Username: email})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tdb.Store.CreateOrganizationMembership(ctx, domain.OrganizationMembership{OrganizationID: org.ID, UserID: user.ID, Role: role}); err != nil {
				t.Fatal(err)
			}
			return user
		}
		admin := createMember("role-admin@example.com", domain.OrganizationRoleAdmin)
		member := createMember("role-member@example.com", domain.OrganizationRoleMember)
		secondMember := createMember("role-member-2@example.com", domain.OrganizationRoleMember)
		outsider, err := tdb.Store.CreateUser(ctx, domain.User{Email: "role-outsider@example.com", Username: "role-outsider"})
		if err != nil {
			t.Fatal(err)
		}

		svc := New(Config{Store: tdb.Store, Tx: tdb.Tx, Mode: OrgModeMulti})
		for _, tc := range []struct {
			name   string
			input  UpdateOrganizationMemberInput
			wanted error
		}{
			{"member cannot manage", UpdateOrganizationMemberInput{org.ID, secondMember.ID, member.ID, domain.OrganizationRoleAdmin}, ErrOrganizationActorNotAllowed},
			{"outsider cannot manage", UpdateOrganizationMemberInput{org.ID, member.ID, outsider.ID, domain.OrganizationRoleAdmin}, ErrOrganizationActorNotMember},
			{"admin cannot change owner", UpdateOrganizationMemberInput{org.ID, owner.ID, admin.ID, domain.OrganizationRoleAdmin}, ErrOrganizationActorNotAllowed},
			{"sole owner cannot demote", UpdateOrganizationMemberInput{org.ID, owner.ID, owner.ID, domain.OrganizationRoleAdmin}, ErrLastOrganizationOwner},
			{"owner role is reserved", UpdateOrganizationMemberInput{org.ID, member.ID, owner.ID, domain.OrganizationRoleOwner}, ErrInvalidOrganizationRole},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := svc.UpdateOrganizationMember(ctx, tc.input); !errors.Is(err, tc.wanted) {
					t.Fatalf("got %v, want %v", err, tc.wanted)
				}
			})
		}

		if _, err := svc.UpdateOrganizationMember(ctx, UpdateOrganizationMemberInput{org.ID, member.ID, owner.ID, domain.OrganizationRoleAdmin}); err != nil {
			t.Fatalf("owner update failed: %v", err)
		}
		if _, err := svc.UpdateOrganizationMember(ctx, UpdateOrganizationMemberInput{org.ID, secondMember.ID, admin.ID, domain.OrganizationRoleAdmin}); err != nil {
			t.Fatalf("admin update failed: %v", err)
		}
	})
}

func TestOrganizationHasOneOwner(t *testing.T) {
	tdb := testutil.OpenTestDB(t)
	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		owner, err := tdb.Store.CreateUser(ctx, domain.User{Email: "single-owner@example.com", Username: "single-owner"})
		if err != nil {
			t.Fatal(err)
		}
		org, _, err := tdb.Store.EnsureOrganizationForUser(ctx, owner.ID, "Single Owner", domain.OrganizationKindTeam)
		if err != nil {
			t.Fatal(err)
		}
		other, err := tdb.Store.CreateUser(ctx, domain.User{Email: "second-owner@example.com", Username: "second-owner"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tdb.Store.CreateOrganizationMembership(ctx, domain.OrganizationMembership{OrganizationID: org.ID, UserID: other.ID, Role: domain.OrganizationRoleOwner}); err == nil {
			t.Fatal("expected second owner to violate the database constraint")
		}
	})
}

func TestPersonalModeRejectsInvitations(t *testing.T) {
	svc := New(Config{Mode: OrgModePersonal})
	ctx := context.Background()

	if _, err := svc.CreateInvitation(ctx, CreateInvitationInput{
		Email: "invitee@example.com",
	}); !errors.Is(err, ErrOrganizationInviteForbidden) {
		t.Fatalf("expected ErrOrganizationInviteForbidden from CreateInvitation, got %v", err)
	}

	if _, err := svc.InvitationByToken(ctx, "token"); !errors.Is(err, ErrOrganizationInviteForbidden) {
		t.Fatalf("expected ErrOrganizationInviteForbidden from InvitationByToken, got %v", err)
	}

	if _, err := svc.AcceptInvitation(ctx, AcceptInvitationInput{
		RawToken: "token",
	}); !errors.Is(err, ErrOrganizationInviteForbidden) {
		t.Fatalf("expected ErrOrganizationInviteForbidden from AcceptInvitation, got %v", err)
	}
}

func TestResendInvitationRevokesOldAndCreatesFreshInvite(t *testing.T) {
	tdb := testutil.OpenTestDB(t)

	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		owner, err := tdb.Store.CreateUser(ctx, domain.User{Email: "resend-owner@example.com", Username: "resend-owner"})
		if err != nil {
			t.Fatalf("CreateUser owner failed: %v", err)
		}
		org, _, err := tdb.Store.EnsureOrganizationForUser(ctx, owner.ID, owner.Username, domain.OrganizationKindTeam)
		if err != nil {
			t.Fatalf("EnsureOrganizationForUser owner failed: %v", err)
		}

		svc := New(Config{
			Store: tdb.Store, Tx: tdb.Tx, Mode: OrgModeMulti,
			InvitationTTL: time.Hour, PublicURL: "https://auth.example.com",
			InvitationDeliveryProfiles: map[string]config.InvitationDeliveryProfile{
				"custom-web": {Target: config.InvitationTargetExternal, URL: "https://app.example.com/invitations/accept", EmailAction: config.InvitationEmailLinkOnly, TokenTransport: config.InvitationTokenQuery},
			},
		})
		now := time.Now().UTC()
		first, err := svc.CreateInvitation(ctx, CreateInvitationInput{
			OrganizationID:  org.ID,
			ActorUserID:     owner.ID,
			Email:           "resend-invitee@example.com",
			Role:            domain.OrganizationRoleAdmin,
			DeliveryProfile: "custom-web",
			Metadata:        map[string]any{"product_role": "manager"},
			Now:             now,
		})
		if err != nil {
			t.Fatalf("CreateInvitation failed: %v", err)
		}

		resent, err := svc.ResendInvitation(ctx, ResendInvitationInput{
			OrganizationID: org.ID,
			InvitationID:   first.Invitation.ID,
			Now:            now.Add(time.Minute),
		})
		if err != nil {
			t.Fatalf("ResendInvitation failed: %v", err)
		}
		if resent.Invitation.ID == first.Invitation.ID {
			t.Fatal("expected resend to create a new invitation")
		}
		if resent.RawToken == "" || resent.RawToken == first.RawToken {
			t.Fatalf("expected fresh token, got %q", resent.RawToken)
		}
		if resent.InviteURL == "" {
			t.Fatal("expected fresh invite URL")
		}
		if !strings.HasPrefix(resent.InviteURL, "https://app.example.com/invitations/accept?invitation_code=") {
			t.Fatalf("unexpected custom invite URL %q", resent.InviteURL)
		}

		old, err := tdb.Store.GetOrganizationInvitationByID(ctx, first.Invitation.ID)
		if err != nil {
			t.Fatalf("GetOrganizationInvitationByID old failed: %v", err)
		}
		if old.Status(now.Add(time.Minute)) != domain.OrganizationInvitationStatusRevoked {
			t.Fatalf("expected old invitation revoked, got %+v", old)
		}
		if old.RevokedByUserID == nil || *old.RevokedByUserID != owner.ID {
			t.Fatalf("expected old invitation revoked by owner, got %+v", old.RevokedByUserID)
		}

		preview, err := svc.InvitationByToken(ctx, resent.RawToken)
		if err != nil {
			t.Fatalf("InvitationByToken resent failed: %v", err)
		}
		if preview.Invitation.ID != resent.Invitation.ID ||
			preview.Invitation.Email != first.Invitation.Email ||
			preview.Invitation.Role != first.Invitation.Role ||
			preview.Invitation.DeliveryProfile != "custom-web" ||
			preview.Invitation.Status(now.Add(time.Minute)) != domain.OrganizationInvitationStatusPending {
			t.Fatalf("unexpected resent invitation: %+v", preview.Invitation)
		}
		assertInvitationMetadataRole(t, preview.Invitation.Metadata, "manager")
		if got := testutil.CountEmailJobs(t, ctx, preview.Invitation.Email, domain.EmailTemplateOrganizationInviteLinkOnly); got != 2 {
			t.Fatalf("link-only invitation email jobs = %d, want 2", got)
		}
	})
}

func TestCreateInvitationEmailAlwaysContainsCode(t *testing.T) {
	tdb := testutil.OpenTestDB(t)

	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		owner, err := tdb.Store.CreateUser(ctx, domain.User{
			Email:    "invite-code-owner@example.com",
			Username: "invite-code-owner",
		})
		if err != nil {
			t.Fatalf("CreateUser owner failed: %v", err)
		}
		org, _, err := tdb.Store.EnsureOrganizationForUser(ctx, owner.ID, owner.Username, domain.OrganizationKindTeam)
		if err != nil {
			t.Fatalf("EnsureOrganizationForUser owner failed: %v", err)
		}

		svc := New(Config{
			Store:         tdb.Store,
			Tx:            tdb.Tx,
			Mode:          OrgModeMulti,
			InvitationTTL: time.Hour,
			PublicURL:     "https://auth.example.com",
		})
		inviteeEmail := "invite-code@example.com"
		invite, err := svc.CreateInvitation(ctx, CreateInvitationInput{
			OrganizationID: org.ID,
			ActorUserID:    owner.ID,
			Email:          inviteeEmail,
			Now:            time.Now().UTC(),
		})
		if err != nil {
			t.Fatalf("CreateInvitation failed: %v", err)
		}

		var data map[string]string
		if err := json.Unmarshal(loadInvitationEmailTemplateData(t, ctx, inviteeEmail), &data); err != nil {
			t.Fatalf("unmarshal template data: %v", err)
		}
		gotCode, hasCode := data["invitation_code"]
		if !hasCode {
			t.Fatalf("expected invitation_code in template data, got %+v", data)
		}
		if gotCode != invite.RawToken {
			t.Fatalf("expected invitation code %q, got %q", invite.RawToken, gotCode)
		}
	})
}

func TestCreateInvitationUsesCodeOnlyDeliveryProfile(t *testing.T) {
	tdb := testutil.OpenTestDB(t)

	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		owner, err := tdb.Store.CreateUser(ctx, domain.User{
			Email:    "code-only-owner@example.com",
			Username: "code-only-owner",
		})
		if err != nil {
			t.Fatal(err)
		}
		org, _, err := tdb.Store.EnsureOrganizationForUser(ctx, owner.ID, owner.Username, domain.OrganizationKindTeam)
		if err != nil {
			t.Fatal(err)
		}

		svc := New(Config{
			Store: tdb.Store, Tx: tdb.Tx, Mode: OrgModeMulti, InvitationTTL: time.Hour,
			InvitationDeliveryProfiles: map[string]config.InvitationDeliveryProfile{
				"manual": {Target: config.InvitationTargetNone, EmailAction: config.InvitationEmailCodeOnly, TokenTransport: config.InvitationTokenQuery},
			},
		})
		invite, err := svc.CreateInvitation(ctx, CreateInvitationInput{
			OrganizationID:  org.ID,
			ActorUserID:     owner.ID,
			Email:           "code-only-invitee@example.com",
			DeliveryProfile: "manual",
		})
		if err != nil {
			t.Fatal(err)
		}
		if invite.InviteURL != "" {
			t.Fatalf("code-only invite URL = %q, want empty", invite.InviteURL)
		}
		if invite.Invitation.DeliveryProfile != "manual" {
			t.Fatalf("delivery profile = %q, want manual", invite.Invitation.DeliveryProfile)
		}
		if got := testutil.CountEmailJobs(t, ctx, invite.Invitation.Email, domain.EmailTemplateOrganizationInviteCodeOnly); got != 1 {
			t.Fatalf("code-only invitation email jobs = %d, want 1", got)
		}
	})
}

func TestAcceptInvitationSingleModeRejectsExistingOtherMembership(t *testing.T) {
	tdb := testutil.OpenTestDB(t)

	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		owner, err := tdb.Store.CreateUser(ctx, domain.User{Email: "single-owner@example.com", Username: "single-owner"})
		if err != nil {
			t.Fatalf("CreateUser owner failed: %v", err)
		}
		org, _, err := tdb.Store.EnsureDefaultOrganizationForUser(ctx, owner.ID, owner.Username)
		if err != nil {
			t.Fatalf("EnsureDefaultOrganizationForUser owner failed: %v", err)
		}

		invitee, err := tdb.Store.CreateUser(ctx, domain.User{Email: "single-invitee@example.com", Username: "single-invitee"})
		if err != nil {
			t.Fatalf("CreateUser invitee failed: %v", err)
		}
		if _, _, err := tdb.Store.EnsureDefaultOrganizationForUser(ctx, invitee.ID, invitee.Username); err != nil {
			t.Fatalf("EnsureDefaultOrganizationForUser invitee failed: %v", err)
		}

		svc := New(Config{Store: tdb.Store, Tx: tdb.Tx, Mode: OrgModeSingle, InvitationTTL: time.Hour})
		now := time.Now().UTC()
		invite, err := svc.CreateInvitation(ctx, CreateInvitationInput{
			OrganizationID: org.ID,
			ActorUserID:    owner.ID,
			Email:          invitee.Email,
			Now:            now,
		})
		if err != nil {
			t.Fatalf("CreateInvitation failed: %v", err)
		}

		_, err = svc.AcceptInvitation(ctx, AcceptInvitationInput{
			RawToken: invite.RawToken,
			UserID:   invitee.ID,
			Now:      now,
		})
		if !errors.Is(err, ErrOrganizationSingleMembershipConflict) {
			t.Fatalf("expected ErrOrganizationSingleMembershipConflict, got %v", err)
		}
	})
}

func TestAcceptInvitationSingleModeSerializesMembershipCreation(t *testing.T) {
	tdb := testutil.OpenTestDB(t)
	ctx := context.Background()
	suffix := uuid.NewString()
	invitee, err := tdb.Store.CreateUser(ctx, domain.User{Email: "single-concurrent-" + suffix + "@example.com", Username: "single-concurrent-" + suffix})
	if err != nil {
		t.Fatal(err)
	}

	svc := New(Config{Store: tdb.Store, Tx: tdb.Tx, Mode: OrgModeSingle, InvitationTTL: time.Hour})
	owners := make([]domain.User, 0, 2)
	orgs := make([]domain.Organization, 0, 2)
	invites := make([]InvitationWithToken, 0, 2)
	for i := 0; i < 2; i++ {
		owner, err := tdb.Store.CreateUser(ctx, domain.User{
			Email:    "single-concurrent-owner-" + uuid.NewString() + "@example.com",
			Username: "single-concurrent-owner-" + uuid.NewString(),
		})
		if err != nil {
			t.Fatal(err)
		}
		org, _, err := tdb.Store.EnsureOrganizationForUser(ctx, owner.ID, "Concurrent", domain.OrganizationKindTeam)
		if err != nil {
			t.Fatal(err)
		}
		invite, err := svc.CreateInvitation(ctx, CreateInvitationInput{
			OrganizationID: org.ID,
			ActorUserID:    owner.ID,
			Email:          invitee.Email,
			Now:            time.Now().UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		owners = append(owners, owner)
		orgs = append(orgs, org)
		invites = append(invites, invite)
	}
	t.Cleanup(func() {
		for _, org := range orgs {
			_ = tdb.Store.DeleteOrganization(context.Background(), org.ID)
		}
		_ = tdb.Store.DeleteUser(context.Background(), invitee.ID)
		for _, owner := range owners {
			_ = tdb.Store.DeleteUser(context.Background(), owner.ID)
		}
	})

	lockCtx, cancel, err := tdb.Tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if _, err := tdb.Store.GetUserByIDForUpdate(lockCtx, invitee.ID); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 2)
	for _, invite := range invites {
		invite := invite
		go func() {
			_, err := svc.AcceptInvitation(ctx, AcceptInvitationInput{RawToken: invite.RawToken, UserID: invitee.ID, Now: time.Now().UTC()})
			done <- err
		}()
	}
	select {
	case err := <-done:
		t.Fatalf("invitation acceptance completed before user lock was released: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := tdb.Tx.Commit(lockCtx); err != nil {
		t.Fatal(err)
	}

	var succeeded, conflicted int
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, ErrOrganizationSingleMembershipConflict):
				conflicted++
			default:
				t.Fatalf("unexpected acceptance error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("invitation acceptance did not finish after user lock was released")
		}
	}
	if succeeded != 1 || conflicted != 1 {
		t.Fatalf("expected one success and one conflict, got success=%d conflict=%d", succeeded, conflicted)
	}
}

func TestAcceptInvitationMultiModeAllowsExistingOtherMembership(t *testing.T) {
	tdb := testutil.OpenTestDB(t)

	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		owner, err := tdb.Store.CreateUser(ctx, domain.User{Email: "multi-owner-accept@example.com", Username: "multi-owner-accept"})
		if err != nil {
			t.Fatalf("CreateUser owner failed: %v", err)
		}
		org, _, err := tdb.Store.EnsureOrganizationForUser(ctx, owner.ID, owner.Username, domain.OrganizationKindTeam)
		if err != nil {
			t.Fatalf("EnsureOrganizationForUser owner failed: %v", err)
		}

		invitee, err := tdb.Store.CreateUser(ctx, domain.User{Email: "multi-invitee-accept@example.com", Username: "multi-invitee-accept"})
		if err != nil {
			t.Fatalf("CreateUser invitee failed: %v", err)
		}
		if _, _, err := tdb.Store.EnsureDefaultOrganizationForUser(ctx, invitee.ID, invitee.Username); err != nil {
			t.Fatalf("EnsureDefaultOrganizationForUser invitee failed: %v", err)
		}

		pub := &recordingPublisher{}
		svc := New(Config{
			Store:            tdb.Store,
			Tx:               tdb.Tx,
			Mode:             OrgModeMulti,
			InvitationTTL:    time.Hour,
			WebhookPublisher: pub,
		})
		now := time.Now().UTC()
		invite, err := svc.CreateInvitation(ctx, CreateInvitationInput{
			OrganizationID: org.ID,
			ActorUserID:    owner.ID,
			Email:          invitee.Email,
			Role:           domain.OrganizationRoleAdmin,
			Metadata:       map[string]any{"product_role": "manager"},
			Now:            now,
		})
		if err != nil {
			t.Fatalf("CreateInvitation failed: %v", err)
		}

		result, err := svc.AcceptInvitation(ctx, AcceptInvitationInput{
			RawToken: invite.RawToken,
			UserID:   invitee.ID,
			Now:      now,
		})
		if err != nil {
			t.Fatalf("AcceptInvitation failed: %v", err)
		}
		if !result.InvitationAccepted || !result.MembershipCreated {
			t.Fatalf("expected invitation and membership creation, got %+v", result)
		}
		if result.Membership.Role != domain.OrganizationRoleAdmin {
			t.Fatalf("expected admin membership, got %q", result.Membership.Role)
		}
		if _, err := svc.CreateInvitation(ctx, CreateInvitationInput{
			OrganizationID: org.ID,
			ActorUserID:    invitee.ID,
			Email:          "next-manager@example.com",
			Role:           domain.OrganizationRoleAdmin,
			Now:            now,
		}); err != nil {
			t.Fatalf("expected invited admin to create another invitation: %v", err)
		}
		created := mustFindWebhookEvent(t, pub.events, webhook.EventOrganizationMembershipCreated)
		data, ok := created.Data.(webhook.OrganizationMembershipCreatedData)
		if !ok || data.IsInitialMembership || data.InvitationID == nil || *data.InvitationID != invite.Invitation.ID {
			t.Fatalf("unexpected invited membership webhook data: %#v", created.Data)
		}
		assertInvitationMetadataRole(t, data.Metadata, "manager")

		memberships, err := tdb.Store.ListOrganizationMembershipsByUserID(ctx, invitee.ID)
		if err != nil {
			t.Fatalf("ListOrganizationMembershipsByUserID failed: %v", err)
		}
		if len(memberships) != 2 {
			t.Fatalf("expected 2 memberships, got %d", len(memberships))
		}
		if got := testutil.CountEmailJobs(t, ctx, owner.Email, domain.EmailTemplateOrganizationInvitationAccepted); got != 1 {
			t.Fatalf("invitation-accepted email jobs = %d, want 1", got)
		}
		acceptedData := testutil.LatestEmailTemplateData(t, ctx, owner.Email, domain.EmailTemplateOrganizationInvitationAccepted)
		if acceptedData[email.TemplateVariableOrganizationName] != org.Name ||
			acceptedData[email.TemplateVariableMemberEmail] != invitee.Email ||
			acceptedData[email.TemplateVariableRole] != string(domain.OrganizationRoleAdmin) {
			t.Fatalf("unexpected invitation-accepted template data: %#v", acceptedData)
		}
	})
}

func TestRevokeInvitationQueuesInviteeNotification(t *testing.T) {
	tdb := testutil.OpenTestDB(t)

	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		owner, err := tdb.Store.CreateUser(ctx, domain.User{Email: "revoke-owner@example.com", Username: "revoke-owner"})
		if err != nil {
			t.Fatalf("CreateUser failed: %v", err)
		}
		org, _, err := tdb.Store.EnsureOrganizationForUser(ctx, owner.ID, "Revoke Org", domain.OrganizationKindTeam)
		if err != nil {
			t.Fatalf("EnsureOrganizationForUser failed: %v", err)
		}
		svc := New(Config{
			Store:         tdb.Store,
			Tx:            tdb.Tx,
			Mode:          OrgModeMulti,
			InvitationTTL: time.Hour,
		})
		now := time.Date(2026, 9, 9, 18, 30, 0, 0, time.UTC)
		invite, err := svc.CreateInvitation(ctx, CreateInvitationInput{
			OrganizationID: org.ID,
			ActorUserID:    owner.ID,
			Email:          "revoked-invitee@example.com",
			Now:            now,
		})
		if err != nil {
			t.Fatalf("CreateInvitation failed: %v", err)
		}
		if _, err := svc.RevokeInvitation(ctx, RevokeInvitationInput{
			OrganizationID:  org.ID,
			InvitationID:    invite.Invitation.ID,
			RevokedByUserID: &owner.ID,
			Now:             now,
		}); err != nil {
			t.Fatalf("RevokeInvitation failed: %v", err)
		}
		if got := testutil.CountEmailJobs(t, ctx, invite.Invitation.Email, domain.EmailTemplateOrganizationInvitationRevoked); got != 1 {
			t.Fatalf("invitation-revoked email jobs = %d, want 1", got)
		}
	})
}

func mustFindWebhookEvent(t *testing.T, events []webhook.Envelope, eventType webhook.EventType) webhook.Envelope {
	t.Helper()

	for _, evt := range events {
		if evt.Type == eventType {
			return evt
		}
	}
	t.Fatalf("expected event %q in %+v", eventType, events)
	return webhook.Envelope{}
}

func assertInvitationMetadataRole(t *testing.T, raw []byte, want string) {
	t.Helper()
	var metadata map[string]string
	if err := json.Unmarshal(raw, &metadata); err != nil {
		t.Fatalf("decode invitation metadata: %v", err)
	}
	if metadata["product_role"] != want {
		t.Fatalf("expected product_role %q, got %q", want, metadata["product_role"])
	}
}

func loadInvitationEmailTemplateData(t *testing.T, ctx context.Context, email string) []byte {
	t.Helper()

	db, ok := ctx.Value(store.DbKey).(*sql.Tx)
	if !ok {
		t.Fatal("expected transaction context")
	}

	var data []byte
	if err := db.QueryRowContext(ctx, `
		SELECT template_data
		FROM email_jobs
		WHERE to_email = $1 AND template = $2
		ORDER BY created_at DESC
		LIMIT 1
	`, email, string(domain.EmailTemplateOrganizationInvite)).Scan(&data); err != nil {
		t.Fatalf("load invitation email job: %v", err)
	}
	return data
}

func TestStaffAccountCannotAcquireCustomerMembership(t *testing.T) {
	tdb := testutil.OpenTestDB(t)
	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		staff, err := tdb.Store.CreateStaffUser(ctx, domain.User{Email: "staff-boundary@example.com", Username: "staff-boundary"})
		if err != nil {
			t.Fatal(err)
		}
		owner, err := tdb.Store.CreateUser(ctx, domain.User{Email: "staff-boundary-owner@example.com", Username: "staff-boundary-owner"})
		if err != nil {
			t.Fatal(err)
		}
		if staff.AccountKind != domain.AccountKindStaff || owner.AccountKind != domain.AccountKindStandard {
			t.Fatal("account creation did not preserve the server-selected kinds")
		}

		multi := New(Config{Store: tdb.Store, Tx: tdb.Tx, Mode: OrgModeMulti, PublicURL: "https://auth.example.com"})
		single := New(Config{Store: tdb.Store, Tx: tdb.Tx, Mode: OrgModeSingle})
		input := CreateOrganizationInput{Name: "Customer organization", CreatedByUserID: staff.ID}
		if _, _, err := multi.CreateOrganization(ctx, input); !errors.Is(err, ErrOrganizationOperationForbidden) {
			t.Fatalf("staff multi-mode organization creation: %v", err)
		}
		if _, _, err := single.CreateOrganizationForOrglessUser(ctx, input); !errors.Is(err, ErrOrganizationOperationForbidden) {
			t.Fatalf("staff single-mode organization creation: %v", err)
		}
		org, _, err := multi.CreateOrganization(ctx, CreateOrganizationInput{Name: "Customer organization", CreatedByUserID: owner.ID})
		if err != nil {
			t.Fatal(err)
		}
		invitation, err := multi.CreateInvitation(ctx, CreateInvitationInput{
			OrganizationID: org.ID, ActorUserID: owner.ID, Email: staff.Email,
			Role: domain.OrganizationRoleMember, Now: time.Now().UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, service := range []*Service{single, multi} {
			_, err := service.AcceptInvitationByID(ctx, AcceptInvitationByIDInput{UserID: staff.ID, InvitationID: invitation.Invitation.ID})
			if !errors.Is(err, ErrOrganizationInviteForbidden) {
				t.Fatalf("staff customer invitation acceptance: %v", err)
			}
		}
		if _, err := tdb.Store.CreateOrganizationMembership(ctx, domain.OrganizationMembership{
			OrganizationID: org.ID, UserID: staff.ID, Role: domain.OrganizationRoleMember,
		}); !errors.Is(err, store.ErrOrganizationMembershipNotFound) {
			t.Fatalf("staff direct membership creation: %v", err)
		}
		if roles, err := tdb.Store.GetUserPlatformRoleNames(ctx, staff.ID); err != nil || len(roles) != 0 {
			t.Fatalf("staff account received platform roles: %v, %v", roles, err)
		}
	})
}

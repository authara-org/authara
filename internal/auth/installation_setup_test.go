package auth

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/store"
	"github.com/authara-org/authara/internal/testutil"
)

func TestInstallationClaimCreatesOneUnverifiedOwner(t *testing.T) {
	tdb := testutil.OpenTestDB(t)
	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		setInstallationState(t, ctx, "fresh")
		if err := tdb.Store.EnableInstallationClaim(ctx); err != nil {
			t.Fatal(err)
		}

		const testKey = "test-key-not-a-deployment-secret"
		in := StaffPasswordInput{Email: "setup-owner@example.test", Password: "sample-password"}
		svc := New(Config{Store: tdb.Store, Tx: tdb.Tx, SetupKey: testKey})
		if err := svc.ClaimInstallation(ctx, "wrong", in); !errors.Is(err, ErrSetupKey) {
			t.Fatalf("wrong key: %v", err)
		}
		missingKey := New(Config{Store: tdb.Store, Tx: tdb.Tx})
		if err := missingKey.ClaimInstallation(ctx, testKey, in); !errors.Is(err, ErrSetupUnavailable) {
			t.Fatalf("unconfigured key: %v", err)
		}
		if err := svc.ClaimInstallation(ctx, testKey, in); err != nil {
			t.Fatal(err)
		}
		user, err := tdb.Store.GetUserByEmail(ctx, in.Email)
		if err != nil || user.AccountKind != domain.AccountKindStaff || user.EmailVerifiedAt != nil {
			t.Fatalf("unexpected owner kind or verification: %v", err)
		}
		roles, err := tdb.Store.GetUserPlatformRoleNames(ctx, user.ID)
		if err != nil || !slices.Equal(roles, []string{"admin", "operator"}) {
			t.Fatalf("owner roles = %v, %v", roles, err)
		}
		if err := svc.VerifyPassword(ctx, user.ID, in.Password); err != nil {
			t.Fatal(err)
		}
		in.Email = "second-owner@example.test"
		if err := svc.ClaimInstallation(ctx, testKey, in); !errors.Is(err, ErrSetupSealed) {
			t.Fatalf("setup replay: %v", err)
		}
	})
}

func TestRecoverEmptySealedInstallation(t *testing.T) {
	tdb := testutil.OpenTestDB(t)
	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		setInstallationState(t, ctx, "sealed")
		const key = "test-key-not-a-deployment-secret"
		in := StaffPasswordInput{Email: "recovery-owner@example.test", Password: "sample-password"}
		svc := New(Config{Store: tdb.Store, Tx: tdb.Tx, SetupKey: key})

		if err := svc.ClaimInstallation(ctx, key, in); !errors.Is(err, ErrSetupSealed) {
			t.Fatalf("adding a setup key reopened sealed setup: %v", err)
		}
		if enabled, err := tdb.Store.RecoverEmptyInstallation(ctx); err != nil || !enabled {
			t.Fatalf("arm empty-installation recovery: enabled=%t, err=%v", enabled, err)
		}
		if err := svc.ClaimInstallation(ctx, key, in); err != nil {
			t.Fatal(err)
		}
		if enabled, err := tdb.Store.RecoverEmptyInstallation(ctx); err != nil || enabled {
			t.Fatalf("reopened initialized installation: enabled=%t, err=%v", enabled, err)
		}
	})
}

func TestStartupEnablesEmptySealedSetupAndKeepsOwnerClaim(t *testing.T) {
	tdb := testutil.OpenTestDB(t)
	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		setInstallationState(t, ctx, "sealed")
		const key = "test-key-not-a-deployment-secret"
		in := StaffPasswordInput{Email: "startup-owner@example.test", Password: "sample-password"}
		svc := New(Config{Store: tdb.Store, Tx: tdb.Tx, SetupKey: key})
		existing, err := tdb.Store.CreateUser(ctx, domain.User{Email: "already-registered@example.test", Username: "alreadyregistered"})
		if err != nil {
			t.Fatal(err)
		}
		if err := tdb.Store.EnableInstallationClaim(ctx); err != nil {
			t.Fatal(err)
		}
		if err := svc.InstallationClaimStatus(ctx); !errors.Is(err, ErrSetupSealed) {
			t.Fatalf("startup reopened setup with a user present: %v", err)
		}
		setInstallationState(t, ctx, "claimable")
		if err := svc.ClaimInstallation(ctx, key, in); !errors.Is(err, ErrSetupSealed) {
			t.Fatalf("owner claim ignored an existing user: %v", err)
		}
		if err := tdb.Store.DeleteUser(ctx, existing.ID); err != nil {
			t.Fatal(err)
		}
		setInstallationState(t, ctx, "sealed")
		if err := tdb.Store.EnableInstallationClaim(ctx); err != nil {
			t.Fatal(err)
		}
		if err := svc.ClaimInstallation(ctx, key, in); err != nil {
			t.Fatalf("claim initially sealed database: %v", err)
		}
		user, err := tdb.Store.GetUserByEmail(ctx, in.Email)
		if err != nil {
			t.Fatal(err)
		}
		if err := tdb.Store.DeleteUser(ctx, user.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := tdb.Store.DeleteAdminAuditEventsBefore(ctx, time.Now().Add(time.Hour), 100); err != nil {
			t.Fatal(err)
		}
		if err := tdb.Store.EnableInstallationClaim(ctx); err != nil {
			t.Fatal(err)
		}
		if err := svc.InstallationClaimStatus(ctx); !errors.Is(err, ErrSetupSealed) {
			t.Fatalf("setup reopened after deleting the owner and pruning audit history: %v", err)
		}
	})
}

func setInstallationState(t *testing.T, ctx context.Context, state string) {
	t.Helper()
	transaction := ctx.Value(store.DbKey).(*sql.Tx)
	if _, err := transaction.ExecContext(ctx, `LOCK TABLE users, organizations, staff_invitations IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	if _, err := transaction.ExecContext(ctx, `
		UPDATE installation_setup
		SET state = $1, sealed_at = CASE WHEN $1 = 'sealed' THEN now() END
		WHERE singleton`, state); err != nil {
		t.Fatal(err)
	}
}

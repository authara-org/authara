package auth

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/store"
	"github.com/authara-org/authara/internal/testutil"
)

func TestInstallationClaimCreatesOneUnverifiedOwner(t *testing.T) {
	tdb := testutil.OpenTestDB(t)
	testutil.WithRollbackTx(t, tdb, func(ctx context.Context) {
		transaction := ctx.Value(store.DbKey).(*sql.Tx)
		_, err := transaction.ExecContext(ctx, `
			UPDATE installation_setup SET state = 'fresh', sealed_at = NULL WHERE singleton`)
		if err != nil {
			t.Fatal(err)
		}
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
		transaction := ctx.Value(store.DbKey).(*sql.Tx)
		_, err := transaction.ExecContext(ctx, `
			UPDATE installation_setup SET state = 'sealed', sealed_at = now() WHERE singleton`)
		if err != nil {
			t.Fatal(err)
		}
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

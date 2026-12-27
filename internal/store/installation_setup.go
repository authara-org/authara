package store

import (
	"context"
	"database/sql"
	"errors"
)

const emptyInstallation = `
	AND NOT EXISTS (SELECT FROM users)
	AND NOT EXISTS (SELECT FROM organizations)
	AND NOT EXISTS (SELECT FROM staff_invitations)
	AND NOT EXISTS (SELECT FROM admin_audit_events WHERE action = 'installation.claimed')`

func (s *Store) EnableInstallationClaim(ctx context.Context) error {
	if err := s.lockInstallationProvisioning(ctx); err != nil {
		return err
	}
	_, err := s.exec(ctx, `
		UPDATE installation_setup SET state = 'claimable', sealed_at = NULL
		WHERE singleton AND state IN ('fresh', 'sealed')`+emptyInstallation)
	return err
}

func (s *Store) InstallationSetupState(ctx context.Context) (string, error) {
	var state string
	err := s.queryRow(ctx, `SELECT state FROM installation_setup WHERE singleton`).Scan(&state)
	return state, err
}

// SealInstallationClaim rechecks eligibility in the transaction that creates the owner.
func (s *Store) SealInstallationClaim(ctx context.Context) (bool, error) {
	if err := s.lockInstallationProvisioning(ctx); err != nil {
		return false, err
	}
	return s.transitionInstallation(ctx, `
		UPDATE installation_setup SET state = 'sealed', sealed_at = now()
		WHERE singleton AND state = 'claimable'`+emptyInstallation+` RETURNING true`)
}

func (s *Store) RecoverEmptyInstallation(ctx context.Context) (bool, error) {
	if err := s.lockInstallationProvisioning(ctx); err != nil {
		return false, err
	}
	return s.transitionInstallation(ctx, `
		UPDATE installation_setup SET state = 'claimable', sealed_at = NULL
		WHERE singleton AND state = 'sealed'`+emptyInstallation+` RETURNING true`)
}

func (s *Store) lockInstallationProvisioning(ctx context.Context) error {
	if transaction, ok := ctx.Value(DbKey).(*sql.Tx); !ok || transaction == nil {
		return errors.New("installation setup requires a transaction")
	}
	// Use the same order as user creation, whose trigger can lock the setup row.
	_, err := s.exec(ctx, `LOCK TABLE users, organizations, staff_invitations IN SHARE ROW EXCLUSIVE MODE`)
	return err
}

func (s *Store) transitionInstallation(ctx context.Context, query string) (bool, error) {
	var changed bool
	err := s.queryRow(ctx, query).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return changed, err
}

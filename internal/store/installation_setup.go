package store

import (
	"context"
	"database/sql"
	"errors"
)

func (s *Store) EnableInstallationClaim(ctx context.Context) error {
	_, err := s.exec(ctx, `
		UPDATE installation_setup SET state = 'claimable' WHERE singleton AND state = 'fresh' AND NOT EXISTS (SELECT FROM users)`)
	return err
}

func (s *Store) InstallationSetupState(ctx context.Context) (string, error) {
	var state string
	err := s.queryRow(ctx, `SELECT state FROM installation_setup WHERE singleton`).Scan(&state)
	return state, err
}

// SealInstallationClaim acquires the singleton lock before creating the first
// user. This change and user provisioning belong to the same transaction.
func (s *Store) SealInstallationClaim(ctx context.Context) (bool, error) {
	var sealed bool
	err := s.queryRow(ctx, `
		UPDATE installation_setup SET state = 'sealed', sealed_at = now()
		WHERE singleton AND state = 'claimable' RETURNING true`).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return sealed, err
}

// RecoverEmptyInstallation locks account creation while arming an operator-requested claim.
func (s *Store) RecoverEmptyInstallation(ctx context.Context) (bool, error) {
	if _, ok := ctx.Value(DbKey).(*sql.Tx); !ok {
		return false, errors.New("installation recovery requires a transaction")
	}
	if _, err := s.exec(ctx, `
		LOCK TABLE users, organizations, staff_invitations IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return false, err
	}
	var enabled bool
	err := s.queryRow(ctx, `
		UPDATE installation_setup
		SET state = 'claimable', sealed_at = NULL
		WHERE singleton AND state = 'sealed'
		  AND NOT EXISTS (SELECT FROM users)
		  AND NOT EXISTS (SELECT FROM organizations)
		  AND NOT EXISTS (SELECT FROM staff_invitations)
		  AND NOT EXISTS (SELECT FROM admin_audit_events WHERE action = 'installation.claimed')
		RETURNING true`).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return enabled, err
}

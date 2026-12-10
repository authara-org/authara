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

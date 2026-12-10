package store

import (
	"context"
	"time"

	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/identity"
	"github.com/authara-org/authara/internal/store/model"
	"github.com/google/uuid"
)

func toDomainUser(m model.User) domain.User {
	return domain.User{
		ID:              m.ID,
		AccountKind:     domain.AccountKind(m.AccountKind),
		CreatedAt:       m.CreatedAt,
		UpdatedAt:       m.UpdatedAt,
		DisabledAt:      m.DisabledAt,
		Username:        m.Username,
		Email:           m.Email,
		EmailVerifiedAt: m.EmailVerifiedAt,
	}
}

func toModelUser(d domain.User) model.User {
	return model.User{
		Username:           d.Username,
		UsernameNormalized: identity.CanonicalUsername(d.Username),
		Email:              identity.CanonicalEmail(d.Email),
		EmailVerifiedAt:    d.EmailVerifiedAt,
		DisabledAt:         d.DisabledAt,
	}
}

const userColumns = `
	id,
	created_at,
	updated_at,
	disabled_at,
	username,
	username_normalized,
	email,
	email_verified_at,
	account_kind
`

func scanUser(row rowScanner, m *model.User) error {
	return row.Scan(
		&m.ID,
		&m.CreatedAt,
		&m.UpdatedAt,
		&m.DisabledAt,
		&m.Username,
		&m.UsernameNormalized,
		&m.Email,
		&m.EmailVerifiedAt,
		&m.AccountKind,
	)
}

// CreateUser is the standard account path used by customer onboarding.
func (s *Store) CreateUser(ctx context.Context, user domain.User) (domain.User, error) {
	return s.createUser(ctx, user, domain.AccountKindStandard)
}

// CreateStaffUser is reserved for installation setup and staff invitation redemption.
func (s *Store) CreateStaffUser(ctx context.Context, user domain.User) (domain.User, error) {
	return s.createUser(ctx, user, domain.AccountKindStaff)
}

func (s *Store) createUser(ctx context.Context, user domain.User, kind domain.AccountKind) (domain.User, error) {
	m := toModelUser(user)

	if err := scanUser(s.queryRow(ctx, `
		INSERT INTO users (username, username_normalized, email, email_verified_at, disabled_at, account_kind)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING `+userColumns,
		m.Username,
		m.UsernameNormalized,
		m.Email,
		m.EmailVerifiedAt,
		m.DisabledAt,
		kind,
	), &m); err != nil {
		return domain.User{}, err
	}

	return toDomainUser(m), nil
}

func (s *Store) GetUserByID(ctx context.Context, userID uuid.UUID) (domain.User, error) {
	var m model.User

	err := scanUser(s.queryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, userID), &m)
	if err != nil {
		return domain.User{}, mapNoRows(err, ErrUserNotFound)
	}

	return toDomainUser(m), nil
}

func (s *Store) GetUserByIDForUpdate(ctx context.Context, userID uuid.UUID) (domain.User, error) {
	var m model.User

	err := scanUser(s.queryRow(ctx, `
		SELECT `+userColumns+`
		FROM users
		WHERE id = $1
		FOR UPDATE
	`, userID), &m)
	if err != nil {
		return domain.User{}, mapNoRows(err, ErrUserNotFound)
	}

	return toDomainUser(m), nil
}

func (s *Store) LockUserForKeyShare(ctx context.Context, userID uuid.UUID) error {
	var lockedID uuid.UUID
	err := s.queryRow(ctx, `
		SELECT id
		FROM users
		WHERE id = $1
		FOR KEY SHARE
	`, userID).Scan(&lockedID)
	return mapNoRows(err, ErrUserNotFound)
}

func (s *Store) LockUserForUpdate(ctx context.Context, userID uuid.UUID) error {
	var lockedID uuid.UUID
	err := s.queryRow(ctx, `
		SELECT id
		FROM users
		WHERE id = $1
		FOR UPDATE
	`, userID).Scan(&lockedID)
	return mapNoRows(err, ErrUserNotFound)
}

func (s *Store) LockUserForAuthMethodMutation(ctx context.Context, userID uuid.UUID) error {
	return s.LockUserForUpdate(ctx, userID)
}

func (s *Store) GetUserByEmail(ctx context.Context, email string) (domain.User, error) {
	var m model.User

	email = identity.CanonicalEmail(email)

	err := scanUser(s.queryRow(ctx, `SELECT `+userColumns+` FROM users WHERE email = $1`, email), &m)
	if err != nil {
		return domain.User{}, mapNoRows(err, ErrUserNotFound)
	}

	return toDomainUser(m), nil
}

func (s *Store) GetUserByEmailOrUsername(ctx context.Context, query string) (domain.User, error) {
	var m model.User

	email := identity.CanonicalEmail(query)
	username := identity.CanonicalUsername(query)

	err := scanUser(s.queryRow(ctx, `
		SELECT `+userColumns+`
		FROM users
		WHERE email = $1 OR username_normalized = $2
	`, email, username), &m)
	if err != nil {
		return domain.User{}, mapNoRows(err, ErrUserNotFound)
	}

	return toDomainUser(m), nil
}

func (s *Store) UserExistsByEmail(ctx context.Context, email string) (bool, error) {
	var exists bool

	email = identity.CanonicalEmail(email)

	if err := s.queryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE email = $1)`, email).Scan(&exists); err != nil {
		return false, err
	}

	return exists, nil
}

func (s *Store) DisableUser(ctx context.Context, userID uuid.UUID, disabledAt time.Time) error {
	res, err := s.exec(ctx, `UPDATE users SET disabled_at = $1 WHERE id = $2`, disabledAt, userID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrUserNotFound
	}
	return nil
}

func (s *Store) EnableUser(ctx context.Context, userID uuid.UUID) error {
	res, err := s.exec(ctx, `UPDATE users SET disabled_at = NULL WHERE id = $1`, userID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrUserNotFound
	}
	return nil
}

func (s *Store) IsUserDisabled(ctx context.Context, userID uuid.UUID) (bool, error) {
	var exists bool

	err := s.queryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND disabled_at IS NOT NULL)`, userID).
		Scan(&exists)
	return exists, err
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var count int
	err := s.queryRow(ctx, `SELECT count(*) FROM users`).Scan(&count)
	return count, err
}

func (s *Store) CountUsersCreatedSince(ctx context.Context, since time.Time) (int, error) {
	var count int
	err := s.queryRow(ctx, `SELECT count(*) FROM users WHERE created_at >= $1`, since).Scan(&count)
	return count, err
}

func (s *Store) CountDisabledUsers(ctx context.Context) (int, error) {
	var count int
	err := s.queryRow(ctx, `SELECT count(*) FROM users WHERE disabled_at IS NOT NULL`).Scan(&count)
	return count, err
}

func (s *Store) CountUsersWithRole(ctx context.Context, roleName string) (int, error) {
	var count int
	err := s.queryRow(ctx, `
		SELECT count(*)
		FROM users u
		JOIN user_platform_roles upr ON upr.user_id = u.id
		JOIN platform_roles pr ON pr.id = upr.role_id
		WHERE pr.name = $1
	`, roleName).Scan(&count)
	return count, err
}

func (s *Store) CountActiveUsersWithRole(ctx context.Context, roleName string) (int, error) {
	var count int
	err := s.queryRow(ctx, `
		SELECT count(*)
		FROM users u
		JOIN user_platform_roles upr ON upr.user_id = u.id
		JOIN platform_roles pr ON pr.id = upr.role_id
		WHERE pr.name = $1 AND u.disabled_at IS NULL
	`, roleName).Scan(&count)
	return count, err
}

func (s *Store) UpdateUsername(ctx context.Context, userID uuid.UUID, username string) error {
	res, err := s.exec(ctx, `
		UPDATE users
		SET username = $1,
		    username_normalized = $2
		WHERE id = $3
	`, username, identity.CanonicalUsername(username), userID)
	if err != nil {
		return err
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrUserNotFound
	}

	return nil
}

func (s *Store) MarkUserEmailVerified(ctx context.Context, userID uuid.UUID, email string, verifiedAt time.Time) (bool, error) {
	res, err := s.exec(ctx, `
		UPDATE users
		SET email_verified_at = $1
		WHERE id = $2 AND email = $3
	`, verifiedAt, userID, identity.CanonicalEmail(email))
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

func (s *Store) DeleteUser(ctx context.Context, userID uuid.UUID) error {
	_, err := s.exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	return err
}

func (s *Store) DeleteUserEmailReferences(ctx context.Context, userID uuid.UUID, email string) error {
	email = identity.CanonicalEmail(email)
	if email == "" {
		return nil
	}

	statements := []struct {
		query string
		args  []any
	}{
		{`DELETE FROM staff_invitations WHERE email = $1 OR accepted_user_id = $2`, []any{email, userID}},
		{`DELETE FROM organization_invitations WHERE lower(email) = $1 OR accepted_by_user_id = $2`, []any{email, userID}},
		{`DELETE FROM email_jobs WHERE lower(to_email) = $1`, []any{email}},
		{`DELETE FROM pending_signup_actions WHERE lower(email) = $1`, []any{email}},
		{`DELETE FROM pending_email_changes WHERE user_id = $1 OR lower(old_email) = $2 OR lower(new_email) = $2`, []any{userID, email}},
		{`DELETE FROM pending_provider_links WHERE user_id = $1 OR lower(coalesce(provider_email, '')) = $2`, []any{userID, email}},
		{`DELETE FROM challenges WHERE lower(email) = $1`, []any{email}},
		{`UPDATE admin_audit_events SET target_email = NULL WHERE lower(target_email) = $1`, []any{email}},
	}
	for _, stmt := range statements {
		if _, err := s.exec(ctx, stmt.query, stmt.args...); err != nil {
			return err
		}
	}
	return nil
}

// requireStandardAccount checks the stored kind before creating membership.
func (s *Store) requireStandardAccount(ctx context.Context, userID uuid.UUID) error {
	var kind domain.AccountKind
	if err := s.queryRow(ctx, `SELECT account_kind FROM users WHERE id = $1`, userID).Scan(&kind); err != nil {
		return mapNoRows(err, ErrUserNotFound)
	}
	if kind != domain.AccountKindStandard {
		return ErrOrganizationMembershipNotFound
	}
	return nil
}

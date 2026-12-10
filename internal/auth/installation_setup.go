package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"strings"
	"time"

	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/http/kit/validation"
	"github.com/authara-org/authara/internal/identity"
	"github.com/authara-org/authara/internal/session/roles"
	"github.com/authara-org/authara/internal/store"
	"github.com/authara-org/authara/internal/webhook"
)

var (
	ErrSetupUnavailable = errors.New("installation setup is unavailable")
	ErrSetupSealed      = errors.New("installation setup is sealed")
	ErrSetupKey         = errors.New("invalid installation setup key")
	ErrStaffEmail       = errors.New("invalid staff email")
	ErrStaffRecipient   = errors.New("staff email is not allowed")
)

type StaffPasswordInput struct {
	Email    string
	Username string
	Password string
}

func (s *Service) InstallationClaimStatus(ctx context.Context) error {
	state, err := s.store.InstallationSetupState(ctx)
	if err != nil {
		return err
	}
	if state == "sealed" {
		return ErrSetupSealed
	}
	if !s.setupConfigured || state != "claimable" {
		return ErrSetupUnavailable
	}
	return nil
}

func (s *Service) ClaimInstallation(ctx context.Context, key string, in StaffPasswordInput) error {
	if err := s.InstallationClaimStatus(ctx); err != nil {
		return err
	}
	keyHash := sha256.Sum256([]byte(key))
	if subtle.ConstantTimeCompare(keyHash[:], s.setupKeyHash[:]) != 1 {
		return ErrSetupKey
	}

	identity, hash, err := s.prepareStaffPassword(ctx, in)
	if err != nil {
		return err
	}

	return s.tx.WithTransaction(ctx, func(ctx context.Context) error {
		sealed, err := s.store.SealInstallationClaim(ctx)
		if err != nil {
			return err
		}
		if !sealed {
			return ErrSetupSealed
		}
		if err := s.checkStaffRecipient(ctx, identity.Email); err != nil {
			return err
		}
		now := time.Now().UTC()
		user, err := s.createStaffPassword(ctx, identity, hash, now)
		if err != nil {
			return err
		}
		for _, role := range []string{roles.DBAdminRoleName, roles.DBOperatorRoleName} {
			if err := s.store.AddUserPlatformRoleByName(ctx, user.ID, role); err != nil {
				return err
			}
		}
		_, err = s.store.CreateAdminAuditEvent(ctx, domain.AdminAuditEvent{
			Action:       "installation.claimed",
			TargetUserID: &user.ID,
			Metadata:     []byte(`{"roles":["authara:admin","authara:operator"]}`),
		})
		return err
	})
}

func (s *Service) prepareStaffPassword(ctx context.Context, in StaffPasswordInput) (domain.User, string, error) {
	email := identity.CanonicalEmail(in.Email)
	if !validation.IsValidEmail(email) {
		return domain.User{}, "", ErrStaffEmail
	}
	username := strings.TrimSpace(in.Username)
	if username != "" {
		if err := ValidateUsername(username); err != nil {
			return domain.User{}, "", err
		}
	}
	username, err := EnsureUsername(username, email)
	if err != nil {
		return domain.User{}, "", err
	}
	hash, err := s.HashPassword(ctx, in.Password)
	return domain.User{Email: email, Username: username}, hash, err
}

func (s *Service) checkStaffRecipient(ctx context.Context, email string) error {
	allowed, err := s.accessPolicy.IsEmailAllowed(ctx, email)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrStaffRecipient
	}
	return nil
}

func (s *Service) createStaffPassword(ctx context.Context, candidate domain.User, passwordHash string, now time.Time) (domain.User, error) {
	user, err := s.store.CreateStaffUser(ctx, candidate)
	if err != nil {
		if store.IsUniqueViolation(err, store.ConstraintUserEmail) {
			return domain.User{}, ErrUserAlreadyExists
		}
		if store.IsUniqueViolation(err, store.ConstraintUserUsername) {
			return domain.User{}, ErrUsernameTaken
		}
		return domain.User{}, err
	}
	if _, err := s.store.CreateAuthProvider(ctx, domain.AuthProvider{
		UserID: user.ID, Provider: domain.ProviderPassword, PasswordHash: &passwordHash,
	}); err != nil {
		return domain.User{}, err
	}
	return user, s.publish(ctx, webhook.NewUserCreated(user.ID, now))
}

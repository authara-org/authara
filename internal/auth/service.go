package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"github.com/authara-org/authara/internal/accesspolicy"
	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/email"
	"github.com/authara-org/authara/internal/identity"
	"github.com/authara-org/authara/internal/logging"
	"github.com/authara-org/authara/internal/oauth"
	"github.com/authara-org/authara/internal/organization"
	"github.com/authara-org/authara/internal/securityevent"
	"github.com/authara-org/authara/internal/session/roles"
	"github.com/authara-org/authara/internal/session/token"
	"github.com/authara-org/authara/internal/store"
	"github.com/authara-org/authara/internal/store/tx"
	"github.com/authara-org/authara/internal/webhook"
	"github.com/google/uuid"
)

type Config struct {
	StaffInvitationOrigin       string
	StaffInvitationEmailEnabled bool
	SetupKey                    string
	Store                       *store.Store
	Tx                          *tx.Manager
	WebhookPublisher            webhook.Publisher
	Logger                      *logging.Logger
	AccessPolicy                accesspolicy.EmailAccessPolicy
	OAuthProviders              oauth.OAuthProviders
	Organizations               *organization.Service
	AccessTokenRevocations      *token.AccessTokenRevocations
	PasswordMinimumLength       int
	SecurityEvents              securityevent.Recorder
	AppleCredentials            AppleCredentialLifecycle
}

type AppleCredentialLifecycle interface {
	Save(context.Context, uuid.UUID, string) error
	PromoteProviderLink(context.Context, uuid.UUID, uuid.UUID) error
}

type Service struct {
	staffInvitationOrigin       string
	staffInvitationEmailEnabled bool
	setupConfigured             bool
	setupKeyHash                [sha256.Size]byte
	store                       *store.Store
	tx                          *tx.Manager
	webhookPublisher            webhook.Publisher
	logger                      *logging.Logger
	accessPolicy                accesspolicy.EmailAccessPolicy
	oauthProviders              oauth.OAuthProviders
	organizations               *organization.Service
	accessTokenRevocations      *token.AccessTokenRevocations
	passwordMinimumLength       int
	securityEvents              securityevent.Recorder
	appleCredentials            AppleCredentialLifecycle
}

type emailAllowPolicy interface {
	AllowEmail(ctx context.Context, email string) error
}

func New(cfg Config) *Service {
	pub := cfg.WebhookPublisher
	if pub == nil {
		pub = webhook.NoopPublisher{}
	}
	access := cfg.AccessPolicy
	if access == nil {
		access = accesspolicy.NoopEmailAccessPolicy{}
	}
	securityEvents := cfg.SecurityEvents
	if securityEvents == nil {
		securityEvents = securityevent.NoopRecorder{}
	}

	return &Service{
		staffInvitationOrigin:       cfg.StaffInvitationOrigin,
		staffInvitationEmailEnabled: cfg.StaffInvitationEmailEnabled,
		setupConfigured:             cfg.SetupKey != "",
		setupKeyHash:                sha256.Sum256([]byte(cfg.SetupKey)),
		store:                       cfg.Store,
		tx:                          cfg.Tx,
		webhookPublisher:            pub,
		logger:                      cfg.Logger,
		accessPolicy:                access,
		oauthProviders:              cfg.OAuthProviders,
		organizations:               cfg.Organizations,
		accessTokenRevocations:      cfg.AccessTokenRevocations,
		passwordMinimumLength:       cfg.PasswordMinimumLength,
		securityEvents:              securityEvents,
		appleCredentials:            cfg.AppleCredentials,
	}
}

func (s *Service) GetUser(ctx context.Context, userID uuid.UUID) (domain.User, error) {
	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return domain.User{}, err
	}
	return user, nil
}

func (s *Service) ListUserAuthProviders(ctx context.Context, userID uuid.UUID) ([]domain.AuthProvider, error) {
	providers, err := s.store.ListAuthProvidersByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}

	return providers, nil
}

func (s *Service) GetUserByEmail(ctx context.Context, email string) (domain.User, error) {
	return s.store.GetUserByEmail(ctx, email)
}

func (s *Service) GetPendingProviderLink(ctx context.Context, linkID uuid.UUID) (domain.PendingProviderLink, error) {
	link, err := s.store.GetPendingProviderLinkByID(ctx, linkID)
	if err != nil {
		if errors.Is(err, store.ErrorPendingProviderLinkNotFound) {
			return domain.PendingProviderLink{}, ErrPendingProviderLinkInvalid
		}
		return domain.PendingProviderLink{}, err
	}
	return link, nil
}

func (s *Service) UserExistsByEmail(ctx context.Context, email string) (bool, error) {
	_, err := s.store.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, store.ErrUserNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *Service) DeleteUser(ctx context.Context, userID uuid.UUID) error {
	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		if err := s.store.LockPlatformRoleByName(txCtx, roles.DBAdminRoleName); err != nil {
			return err
		}

		user, err := s.store.GetUserByIDForUpdate(txCtx, userID)
		if err != nil {
			return err
		}

		hasAdmin, err := s.store.UserHasPlatformRole(txCtx, userID, roles.DBAdminRoleName)
		if err != nil {
			return err
		}
		if hasAdmin && user.DisabledAt == nil {
			activeAdmins, err := s.store.CountActiveUsersWithRole(txCtx, roles.DBAdminRoleName)
			if err != nil {
				return err
			}
			if activeAdmins <= 1 {
				return ErrCannotDeleteLastAdmin
			}
		}
		now := time.Now()
		if err := s.accessTokenRevocations.RevokeUser(txCtx, userID, now); err != nil {
			return err
		}
		organizations := s.organizations
		if organizations == nil {
			organizations = organization.New(organization.Config{
				Store:                  s.store,
				Tx:                     s.tx,
				WebhookPublisher:       s.webhookPublisher,
				Logger:                 s.logger,
				AccessTokenRevocations: s.accessTokenRevocations,
			})
		}
		if err := organizations.PrepareUserDeletion(txCtx, userID); err != nil {
			return err
		}
		if err := s.store.CreateAppleTokenRevocationForUser(txCtx, uuid.New(), userID); err != nil && !errors.Is(err, store.ErrorAuthProviderNotFound) {
			return err
		}

		if err := s.store.DeleteUserEmailReferences(txCtx, userID, user.Email); err != nil {
			return err
		}
		if err := s.store.DeleteUser(txCtx, userID); err != nil {
			return err
		}
		return s.publish(txCtx, webhook.NewUserDeleted(userID, now))
	})
	if err != nil {
		return err
	}
	return nil
}

func (s *Service) Login(ctx context.Context, in LoginInput) (domain.User, error) {
	switch in.Provider {
	case domain.ProviderPassword:
		var user domain.User
		var loginErr error
		err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
			user, loginErr = s.loginWithPassword(txCtx, in)
			if !errors.Is(loginErr, ErrInvalidCredentials) && !errors.Is(loginErr, ErrEmailNotAllowed) {
				return loginErr
			}
			reason := domain.SecurityEventReasonInvalidCredentials
			if errors.Is(loginErr, ErrEmailNotAllowed) {
				reason = domain.SecurityEventReasonAccessPolicy
			}
			eventErr := s.securityEvents.AuthenticationLogin(txCtx, securityevent.Authentication{
				Outcome:              domain.SecurityEventOutcomeDenied,
				ReasonCode:           reason,
				ActorType:            domain.SecurityEventActorAnonymous,
				AuthenticationMethod: domain.AuthenticationMethodPassword,
			})
			return eventErr
		})
		if err != nil {
			s.logLoginOutcome(ctx, err)
			return domain.User{}, err
		}
		s.logLoginOutcome(ctx, loginErr)
		return user, loginErr

	case domain.ProviderGoogle, domain.ProviderApple, domain.ProviderMicrosoft:
		user, err := s.loginWithExternal(ctx, in, "")
		s.logLoginOutcome(ctx, err)
		return user, err

	default:
		s.logLoginOutcome(ctx, ErrUnsupportedProvider)
		return domain.User{}, ErrUnsupportedProvider
	}
}

// LoginWithApple commits the provider/account mutation and encrypted refresh
// token together. A caller can therefore safely queue the newly issued token
// for revocation whenever this method returns an error.
func (s *Service) LoginWithApple(ctx context.Context, in LoginInput, refreshToken string) (domain.User, error) {
	if in.Provider != domain.ProviderApple {
		return domain.User{}, ErrUnsupportedProvider
	}
	if s.appleCredentials == nil {
		return domain.User{}, errors.New("apple credential storage is unavailable")
	}
	user, err := s.loginWithExternal(ctx, in, refreshToken)
	s.logLoginOutcome(ctx, err)
	return user, err
}

func (s *Service) logLoginOutcome(ctx context.Context, err error) {
	if s.logger == nil {
		return
	}
	outcome := logging.OutcomeSucceeded
	level := logging.LevelInfo
	var errorCode logging.ErrorCode
	if err != nil {
		outcome = logging.OutcomeFailed
		level = logging.LevelError
		errorCode = logging.ErrorInternalFailure
		switch {
		case errors.Is(err, ErrInvalidCredentials):
			outcome = logging.OutcomeDenied
			level = logging.LevelWarn
			errorCode = logging.ErrorInvalidCredentials
		case errors.Is(err, ErrEmailNotAllowed), errors.Is(err, ErrProviderDisabled), errors.Is(err, ErrAccountExistsMustLink):
			outcome = logging.OutcomeDenied
			level = logging.LevelWarn
			errorCode = logging.ErrorAccessDenied
		case errors.Is(err, ErrUnsupportedProvider):
			outcome = logging.OutcomeDenied
			level = logging.LevelWarn
			errorCode = logging.ErrorInvalidRequest
		}
	}
	fields := []logging.Field{
		logging.OperationField(logging.OperationLogin),
		logging.OutcomeField(outcome),
	}
	if errorCode != "" {
		fields = append(fields, logging.ErrorCodeField(errorCode))
	}
	s.logger.Log(ctx, level, logging.EventAuthenticationOutcome, fields...)
}

func (s *Service) SaveAppleCredential(ctx context.Context, userID uuid.UUID, refreshToken string) error {
	if s.appleCredentials == nil || refreshToken == "" {
		return errors.New("apple credential storage is unavailable")
	}
	return s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		return s.appleCredentials.Save(txCtx, userID, refreshToken)
	})
}

func (s *Service) loginWithExternal(ctx context.Context, in LoginInput, appleRefreshToken string) (domain.User, error) {
	method := domain.AuthenticationMethodGoogle
	if in.Provider == domain.ProviderApple {
		method = domain.AuthenticationMethodApple
	} else if in.Provider == domain.ProviderMicrosoft {
		method = domain.AuthenticationMethodMicrosoft
	}
	if err := s.ensureEmailAllowed(ctx, in.Email, invitationSource{Token: strings.TrimSpace(in.InvitationToken)}); err != nil {
		if errors.Is(err, ErrEmailNotAllowed) {
			if eventErr := s.RecordLoginDenied(ctx, method, domain.SecurityEventReasonAccessPolicy); eventErr != nil {
				return domain.User{}, eventErr
			}
		}
		return domain.User{}, err
	}
	var user domain.User
	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		var err error
		user, err = s.loginWithExternalIdentity(txCtx, in)
		if err != nil {
			return err
		}
		if in.Provider == domain.ProviderApple {
			if appleRefreshToken == "" || s.appleCredentials == nil {
				return errors.New("apple credential storage is unavailable")
			}
			return s.appleCredentials.Save(txCtx, user.ID, appleRefreshToken)
		}
		return nil
	})
	if err != nil {
		reason := ""
		switch {
		case errors.Is(err, ErrAccountExistsMustLink):
			reason = domain.SecurityEventReasonAccountLinkRequired
		case errors.Is(err, ErrProviderDisabled):
			reason = domain.SecurityEventReasonProviderDisabled
		}
		if reason != "" {
			if eventErr := s.RecordLoginDenied(ctx, method, reason); eventErr != nil {
				return domain.User{}, eventErr
			}
		}
	}
	return user, err
}

// RecordLoginDenied records a credential assertion rejected before a user or
// session can safely be resolved. Callers must not attach submitted identity
// values to the event.
func (s *Service) RecordLoginDenied(ctx context.Context, method domain.AuthenticationMethod, reason string) error {
	return s.securityEvents.AuthenticationLogin(ctx, securityevent.Authentication{
		Outcome:              domain.SecurityEventOutcomeDenied,
		ReasonCode:           reason,
		ActorType:            domain.SecurityEventActorAnonymous,
		AuthenticationMethod: method,
	})
}

func (s *Service) Signup(ctx context.Context, in SignupInput) (domain.User, error) {
	in.InvitationToken = strings.TrimSpace(in.InvitationToken)

	uname, err := EnsureUsername(in.Username, in.Email)
	if err != nil {
		return domain.User{}, err
	}
	in.Username = uname

	if err := s.ensureEmailAllowed(ctx, in.Email, invitationSource{
		Token: in.InvitationToken,
		ID:    in.InvitationID,
	}); err != nil {
		return domain.User{}, err
	}

	switch in.Provider {
	case domain.ProviderPassword:
		var user domain.User
		err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
			var err error
			user, err = s.signupWithPassword(txCtx, in)
			if err != nil {
				return err
			}
			now := time.Now().UTC()
			if err := s.enqueueAccountCreated(txCtx, user, domain.ProviderPassword, now); err != nil {
				return err
			}
			return nil
		})
		return user, err

	default:
		return domain.User{}, ErrUnsupportedProvider
	}
}

func (s *Service) signupWithPassword(ctx context.Context, in SignupInput) (domain.User, error) {
	var user domain.User
	var initialOrg domain.Organization
	var initialMembership domain.OrganizationMembership
	initialOrgCreated := false

	plan, source, err := s.signupOrganizationPlan(in.InvitationToken, in.InvitationID)
	if err != nil {
		return domain.User{}, err
	}

	err = s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		user = domain.User{
			Email:           in.Email,
			EmailVerifiedAt: in.EmailVerifiedAt,
			Username:        in.Username,
		}

		created, err := s.store.CreateUser(txCtx, user)
		if err != nil {
			if store.IsUniqueViolation(err, store.ConstraintUserEmail) {
				return ErrUserAlreadyExists
			}
			if store.IsUniqueViolation(err, store.ConstraintUserUsername) {
				return ErrUsernameTaken
			}
			return err
		}
		user = created
		if plan.CreateInitialOrg {
			initialOrg, initialMembership, initialOrgCreated, err = s.organizations.EnsureInitialOrganization(txCtx, user, source)
			if err != nil {
				return err
			}
		}

		provider := domain.AuthProvider{
			UserID:         user.ID,
			Provider:       domain.ProviderPassword,
			PasswordHash:   &in.PasswordHash,
			ProviderUserID: nil,
		}

		_, err = s.store.CreateAuthProvider(txCtx, provider)
		if err != nil {
			return err
		}

		if plan.AcceptInvitation {
			if err := s.acceptSignupInvitation(txCtx, in.InvitationToken, in.InvitationID, user.ID); err != nil {
				return err
			}
		}

		return nil
	})

	if err != nil {
		return domain.User{}, err
	}

	if initialOrgCreated {
		now := time.Now().UTC()
		if err := s.publish(ctx, webhook.NewRegistrationCompleted(user, initialOrg, initialMembership, now)); err != nil {
			return domain.User{}, err
		}
	} else if err := s.publish(ctx, webhook.NewUserCreated(user.ID, time.Now().UTC())); err != nil {
		return domain.User{}, err
	}

	return user, nil
}

func (s *Service) signupOrganizationPlan(invitationToken string, invitationID uuid.UUID) (organization.SignupOrganizationPlan, organization.SignupSource, error) {
	source := signupSource(invitationToken, invitationID)
	plan, err := s.organizations.SignupOrganizationPlan(source)
	return plan, source, err
}

func signupSource(invitationToken string, invitationID uuid.UUID) organization.SignupSource {
	if strings.TrimSpace(invitationToken) != "" || invitationID != uuid.Nil {
		return organization.SignupSourceInvite
	}
	return organization.SignupSourceDirect
}

type invitationSource struct {
	Token string
	ID    uuid.UUID
}

func (s invitationSource) present() bool {
	return strings.TrimSpace(s.Token) != "" || s.ID != uuid.Nil
}

func (s *Service) ensureEmailAllowed(ctx context.Context, email string, source invitationSource) error {
	allowed, err := s.accessPolicy.IsEmailAllowed(ctx, email)
	if err != nil {
		return err
	}
	if allowed {
		return nil
	}
	if !source.present() {
		return ErrEmailNotAllowed
	}

	if err := s.requirePendingInvitationForEmail(ctx, email, source); err != nil {
		return err
	}

	allowPolicy, ok := s.accessPolicy.(emailAllowPolicy)
	if !ok {
		return ErrEmailNotAllowed
	}
	if err := allowPolicy.AllowEmail(ctx, email); err != nil {
		return err
	}

	allowed, err = s.accessPolicy.IsEmailAllowed(ctx, email)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrEmailNotAllowed
	}
	return nil
}

func (s *Service) requirePendingInvitationForEmail(ctx context.Context, email string, source invitationSource) error {
	if s.organizations == nil {
		return organization.ErrOrganizationInviteForbidden
	}

	var preview organization.InvitationPreview
	var err error
	if source.ID != uuid.Nil {
		preview, err = s.organizations.InvitationByID(ctx, source.ID)
	} else {
		preview, err = s.organizations.InvitationByToken(ctx, source.Token)
	}
	if err != nil {
		return err
	}

	if identity.CanonicalEmail(preview.Invitation.Email) != identity.CanonicalEmail(email) {
		return organization.ErrOrganizationInviteEmailMismatch
	}

	switch preview.Invitation.Status(time.Now().UTC()) {
	case domain.OrganizationInvitationStatusPending:
		return nil
	case domain.OrganizationInvitationStatusAccepted:
		return organization.ErrOrganizationInvitationAlreadyAccepted
	case domain.OrganizationInvitationStatusRevoked:
		return organization.ErrOrganizationInvitationRevoked
	case domain.OrganizationInvitationStatusExpired:
		return organization.ErrOrganizationInvitationExpired
	default:
		return organization.ErrOrganizationInviteForbidden
	}
}

func (s *Service) acceptSignupInvitation(ctx context.Context, invitationToken string, invitationID uuid.UUID, userID uuid.UUID) error {
	now := time.Now().UTC()
	if invitationID != uuid.Nil {
		_, err := s.organizations.AcceptInvitationByID(ctx, organization.AcceptInvitationByIDInput{
			InvitationID: invitationID,
			UserID:       userID,
			Now:          now,
		})
		return err
	}
	_, err := s.organizations.AcceptInvitation(ctx, organization.AcceptInvitationInput{
		RawToken: invitationToken,
		UserID:   userID,
		Now:      now,
	})
	return err
}

func (s *Service) loginWithPassword(ctx context.Context, in LoginInput) (domain.User, error) {
	identifier := strings.TrimSpace(in.Identifier)
	var user domain.User
	var err error
	if identifier != "" {
		user, err = s.store.GetUserByEmailOrUsername(ctx, identifier)
	} else {
		user, err = s.store.GetUserByEmail(ctx, in.Email)
	}
	passwordHash := dummyPasswordHash
	identityValid := false
	var accessErr error

	switch {
	case err == nil:
		// Admission can have an intentional side effect for invitation-based
		// login, so evaluate it before verification but delay its result until
		// after the password work.
		accessErr = s.ensureEmailAllowed(ctx, user.Email, invitationSource{Token: strings.TrimSpace(in.InvitationToken)})

		authProvider, providerErr := s.store.GetAuthProviderByMethodAndUserID(ctx, domain.ProviderPassword, user.ID)
		switch {
		case providerErr == nil && authProvider.PasswordHash != nil && *authProvider.PasswordHash != "":
			if _, _, _, decodeErr := decodeHash(*authProvider.PasswordHash); decodeErr == nil {
				passwordHash = *authProvider.PasswordHash
				identityValid = true
			} else if s.logger != nil {
				s.logger.Warn(logging.EventAuthenticationOutcome,
					logging.OperationField(logging.OperationLogin),
					logging.OutcomeField(logging.OutcomeFailed),
					logging.ErrorCodeField(logging.ErrorInternalFailure),
				)
			}
		case errors.Is(providerErr, store.ErrorAuthProviderNotFound):
			// Keep the dummy hash.
		case providerErr != nil:
			return domain.User{}, providerErr
		}

	case errors.Is(err, store.ErrUserNotFound):
		// Keep the dummy hash.

	default:
		return domain.User{}, err
	}

	verification, err := VerifyPasswordHash(in.Password, passwordHash)
	if err != nil {
		return domain.User{}, err
	}
	if !identityValid || !verification.Valid {
		return domain.User{}, ErrInvalidCredentials
	}
	if accessErr != nil {
		return domain.User{}, accessErr
	}
	if err := s.upgradePasswordHashIfNeeded(ctx, user.ID, in.Password, passwordHash, verification); err != nil {
		return domain.User{}, err
	}

	return user, nil
}

func (s *Service) loginWithExternalIdentity(ctx context.Context, in LoginInput) (domain.User, error) {
	if !s.IsProviderEnabled(in.Provider) {
		return domain.User{}, ErrProviderDisabled
	}

	var user domain.User
	createdUser := false
	var initialOrg domain.Organization
	var initialMembership domain.OrganizationMembership
	initialOrgCreated := false

	plan, source, err := s.signupOrganizationPlan(in.InvitationToken, uuid.Nil)
	if err != nil {
		return domain.User{}, err
	}

	uname, err := EnsureUsername(in.Username, in.Email)
	if err != nil {
		return domain.User{}, err
	}
	in.Username = uname

	err = s.tx.WithTransaction(ctx, func(txCtx context.Context) error {

		providerRecord, err := s.store.GetAuthProviderByProviderAndProviderUserID(txCtx, in.Provider, in.OAuthID)
		if err == nil {
			// provider exists => just log in
			user, err = s.store.GetUserByID(txCtx, providerRecord.UserID)
			if err == nil && in.ProviderEmailVerified && user.EmailVerifiedAt == nil && strings.EqualFold(user.Email, in.Email) {
				verifiedAt := time.Now().UTC()
				updated, updateErr := s.store.MarkUserEmailVerified(txCtx, user.ID, user.Email, verifiedAt)
				if updateErr != nil {
					return updateErr
				}
				if updated {
					user.EmailVerifiedAt = &verifiedAt
				}
			}
			return err
		}

		if err != store.ErrorAuthProviderNotFound {
			return err
		}

		// Management sign-in can only use a provider already linked to an account.
		if in.ExistingAccountOnly {
			return ErrInvalidCredentials
		}
		emailExists, err := s.store.UserExistsByEmail(txCtx, in.Email)
		if err != nil {
			return err
		}

		if emailExists {
			// provider does not exist but user account with that email does
			return ErrAccountExistsMustLink
		}

		// provider does not exist and user account with that email also does not exist
		// => create user with that provider

		domainUser := domain.User{
			Email:    in.Email,
			Username: in.Username,
		}
		if in.ProviderEmailVerified {
			verifiedAt := time.Now().UTC()
			domainUser.EmailVerifiedAt = &verifiedAt
		}
		user, err = s.store.CreateUser(txCtx, domainUser)
		if err != nil {
			if store.IsUniqueViolation(err, store.ConstraintUserEmail) {
				return ErrAccountExistsMustLink
			}
			if store.IsUniqueViolation(err, store.ConstraintUserUsername) {
				return ErrUsernameTaken
			}
			return err
		}
		createdUser = true
		if plan.CreateInitialOrg {
			initialOrg, initialMembership, initialOrgCreated, err = s.organizations.EnsureInitialOrganization(txCtx, user, source)
			if err != nil {
				return err
			}
		}

		domainProvider := domain.AuthProvider{
			UserID:         user.ID,
			Provider:       in.Provider,
			ProviderUserID: &in.OAuthID,
		}
		_, err = s.store.CreateAuthProvider(txCtx, domainProvider)
		if err != nil {
			return err
		}

		if plan.AcceptInvitation {
			if err := s.acceptSignupInvitation(txCtx, in.InvitationToken, uuid.Nil, user.ID); err != nil {
				return err
			}
		}
		if err := s.enqueueAccountCreated(txCtx, user, in.Provider, time.Now().UTC()); err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		return domain.User{}, err
	}

	if createdUser {
		now := time.Now().UTC()
		if initialOrgCreated {
			if err := s.publish(ctx, webhook.NewRegistrationCompleted(user, initialOrg, initialMembership, now)); err != nil {
				return domain.User{}, err
			}
		} else if err := s.publish(ctx, webhook.NewUserCreated(user.ID, now)); err != nil {
			return domain.User{}, err
		}
	}

	return user, nil
}

func (s *Service) StartProviderLink(
	ctx context.Context,
	userID uuid.UUID,
	sessionID uuid.UUID,
	provider domain.Provider,
	now time.Time,
) (uuid.UUID, error) {
	if !s.IsProviderEnabled(provider) {
		return uuid.Nil, ErrProviderDisabled
	}

	link, err := s.store.CreatePendingProviderLink(ctx, domain.PendingProviderLink{
		UserID:    userID,
		SessionID: &sessionID,
		Provider:  provider,
		Purpose:   domain.PendingProviderLinkPurposeAuthenticatedLink,
		ExpiresAt: now.Add(5 * time.Minute),
	})
	if err != nil {
		return uuid.Nil, err
	}

	return link.ID, nil
}

func (s *Service) StartAccountRecoveryProviderLink(
	ctx context.Context,
	in OAuthIdentityInput,
	now time.Time,
) (domain.PendingProviderLink, error) {
	if !s.IsProviderEnabled(in.Provider) {
		return domain.PendingProviderLink{}, ErrProviderDisabled
	}
	if in.ProviderUserID == "" || in.Email == "" {
		return domain.PendingProviderLink{}, ErrPendingProviderLinkInvalid
	}

	var link domain.PendingProviderLink
	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		if _, err := s.store.GetAuthProviderByProviderAndProviderUserID(txCtx, in.Provider, in.ProviderUserID); err == nil {
			return ErrAuthProviderAlreadyLinked
		} else if err != store.ErrorAuthProviderNotFound {
			return err
		}

		user, err := s.store.GetUserByEmail(txCtx, in.Email)
		if err != nil {
			return err
		}

		if user.AccountKind != domain.AccountKindStandard {
			return ErrPendingProviderLinkInvalid
		}

		providerUserID := in.ProviderUserID
		providerEmail := in.Email
		created, err := s.store.CreatePendingProviderLink(txCtx, domain.PendingProviderLink{
			UserID:                user.ID,
			Provider:              in.Provider,
			ProviderUserID:        &providerUserID,
			ProviderEmail:         &providerEmail,
			ProviderEmailVerified: in.ProviderEmailVerified,
			Purpose:               domain.PendingProviderLinkPurposeAccountRecovery,
			ExpiresAt:             now.Add(10 * time.Minute),
		})
		if err != nil {
			return err
		}
		link = created
		return nil
	})
	if err != nil {
		return domain.PendingProviderLink{}, err
	}

	return link, nil
}

func (s *Service) CompleteProviderLink(
	ctx context.Context,
	linkID uuid.UUID,
	userID uuid.UUID,
	sessionID uuid.UUID,
	provider domain.Provider,
	providerUserID string,
	providerEmail string,
	providerEmailVerified bool,
	now time.Time,
) error {
	return s.completeProviderLink(ctx, linkID, userID, sessionID, provider, providerUserID, providerEmail, providerEmailVerified, "", now)
}

func (s *Service) CompleteAppleProviderLink(
	ctx context.Context,
	linkID uuid.UUID,
	userID uuid.UUID,
	sessionID uuid.UUID,
	providerUserID string,
	providerEmail string,
	providerEmailVerified bool,
	refreshToken string,
	now time.Time,
) error {
	if s.appleCredentials == nil || refreshToken == "" {
		return errors.New("apple credential storage is unavailable")
	}
	return s.completeProviderLink(
		ctx, linkID, userID, sessionID, domain.ProviderApple, providerUserID,
		providerEmail, providerEmailVerified, refreshToken, now,
	)
}

func (s *Service) completeProviderLink(
	ctx context.Context,
	linkID uuid.UUID,
	userID uuid.UUID,
	sessionID uuid.UUID,
	provider domain.Provider,
	providerUserID string,
	providerEmail string,
	providerEmailVerified bool,
	appleRefreshToken string,
	now time.Time,
) error {
	if !s.IsProviderEnabled(provider) {
		return ErrProviderDisabled
	}

	return s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		link, err := s.store.GetPendingProviderLinkByID(txCtx, linkID)
		if err != nil {
			if errors.Is(err, store.ErrorPendingProviderLinkNotFound) {
				return ErrPendingProviderLinkInvalid
			}
			return err
		}

		if link.ConsumedAt != nil || !link.ExpiresAt.After(now) {
			return ErrPendingProviderLinkExpired
		}

		if link.SessionID == nil || *link.SessionID != sessionID {
			return ErrPendingProviderLinkInvalid
		}

		if link.UserID != userID || link.Provider != provider || link.Purpose != domain.PendingProviderLinkPurposeAuthenticatedLink {
			return ErrPendingProviderLinkInvalid
		}

		if providerUserID == "" || providerEmail == "" {
			return ErrPendingProviderLinkInvalid
		}

		if err := s.store.UpdatePendingProviderLinkOAuthIdentity(txCtx, linkID, providerUserID, providerEmail, providerEmailVerified); err != nil {
			if errors.Is(err, store.ErrorPendingProviderLinkNotFound) {
				return ErrPendingProviderLinkInvalid
			}
			return err
		}

		if err := s.store.ConsumePendingProviderLink(txCtx, linkID, now); err != nil {
			if errors.Is(err, store.ErrorPendingProviderLinkNotFound) {
				return ErrPendingProviderLinkInvalid
			}
			return err
		}

		if err := s.linkExternalIdentityToUser(txCtx, userID, provider, providerUserID); err != nil {
			return err
		}
		user, err := s.store.GetUserByID(txCtx, userID)
		if err != nil {
			return err
		}
		if providerEmailVerified {
			if err := s.markCurrentEmailVerified(txCtx, &user, providerEmail, now); err != nil {
				return err
			}
		}
		if provider == domain.ProviderApple {
			if appleRefreshToken == "" || s.appleCredentials == nil {
				return errors.New("apple credential storage is unavailable")
			}
			if err := s.appleCredentials.Save(txCtx, userID, appleRefreshToken); err != nil {
				return err
			}
		}
		return s.enqueueAuthMethodChanged(txCtx, user, provider, domain.EmailTemplateAuthMethodAdded, now)
	})
}

func (s *Service) CompleteAccountRecoveryProviderLinkWithPassword(
	ctx context.Context,
	linkID uuid.UUID,
	password string,
	now time.Time,
) (domain.User, error) {
	var user domain.User

	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		link, err := s.store.GetPendingProviderLinkByID(txCtx, linkID)
		if err != nil {
			if errors.Is(err, store.ErrorPendingProviderLinkNotFound) {
				return ErrPendingProviderLinkInvalid
			}
			return err
		}

		if link.ConsumedAt != nil || !link.ExpiresAt.After(now) {
			return ErrPendingProviderLinkExpired
		}
		if link.Purpose != domain.PendingProviderLinkPurposeAccountRecovery {
			return ErrPendingProviderLinkInvalid
		}
		if link.ProviderUserID == nil || *link.ProviderUserID == "" || link.ProviderEmail == nil || *link.ProviderEmail == "" {
			return ErrPendingProviderLinkInvalid
		}

		user, err = s.store.GetUserByID(txCtx, link.UserID)
		if err != nil {
			return err
		}
		if user.AccountKind != domain.AccountKindStandard || user.Email != *link.ProviderEmail {
			return ErrPendingProviderLinkInvalid
		}

		passwordProvider, err := s.store.GetAuthProviderByMethodAndUserID(txCtx, domain.ProviderPassword, user.ID)
		if err != nil {
			if errors.Is(err, store.ErrorAuthProviderNotFound) {
				return ErrPasswordProviderMissing
			}
			return err
		}
		if passwordProvider.PasswordHash == nil {
			return ErrPasswordProviderMissing
		}

		ok, err := Verify(password, *passwordProvider.PasswordHash)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInvalidCredentials
		}

		if _, err := s.store.GetAuthProviderByProviderAndProviderUserID(txCtx, link.Provider, *link.ProviderUserID); err == nil {
			return ErrAuthProviderAlreadyLinked
		} else if err != store.ErrorAuthProviderNotFound {
			return err
		}

		if err := s.store.ConsumePendingProviderLink(txCtx, linkID, now); err != nil {
			if errors.Is(err, store.ErrorPendingProviderLinkNotFound) {
				return ErrPendingProviderLinkInvalid
			}
			return err
		}

		if err := s.linkExternalIdentityToUser(txCtx, user.ID, link.Provider, *link.ProviderUserID); err != nil {
			return err
		}
		if link.Provider == domain.ProviderApple {
			if s.appleCredentials == nil {
				return errors.New("apple credential storage is unavailable")
			}
			if err := s.appleCredentials.PromoteProviderLink(txCtx, user.ID, link.ID); err != nil {
				return err
			}
		}
		if link.ProviderEmailVerified {
			if err := s.markCurrentEmailVerified(txCtx, &user, *link.ProviderEmail, now); err != nil {
				return err
			}
		}
		return s.enqueueAuthMethodChanged(txCtx, user, link.Provider, domain.EmailTemplateAuthMethodAdded, now)
	})
	if err != nil {
		return domain.User{}, err
	}

	return user, nil
}

func (s *Service) CompleteAccountRecoveryProviderLinkWithProviderProof(
	ctx context.Context,
	linkID uuid.UUID,
	proofProvider domain.Provider,
	proofProviderUserID string,
	now time.Time,
) (domain.User, error) {
	if !s.IsProviderEnabled(proofProvider) {
		return domain.User{}, ErrProviderDisabled
	}
	if proofProviderUserID == "" {
		return domain.User{}, ErrPendingProviderLinkInvalid
	}

	var user domain.User

	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		link, err := s.store.GetPendingProviderLinkByID(txCtx, linkID)
		if err != nil {
			if errors.Is(err, store.ErrorPendingProviderLinkNotFound) {
				return ErrPendingProviderLinkInvalid
			}
			return err
		}

		if link.ConsumedAt != nil || !link.ExpiresAt.After(now) {
			return ErrPendingProviderLinkExpired
		}
		if link.Purpose != domain.PendingProviderLinkPurposeAccountRecovery {
			return ErrPendingProviderLinkInvalid
		}
		if link.ProviderUserID == nil || *link.ProviderUserID == "" || link.ProviderEmail == nil || *link.ProviderEmail == "" {
			return ErrPendingProviderLinkInvalid
		}

		user, err = s.store.GetUserByID(txCtx, link.UserID)
		if err != nil {
			return err
		}
		if user.AccountKind != domain.AccountKindStandard || user.Email != *link.ProviderEmail {
			return ErrPendingProviderLinkInvalid
		}

		proof, err := s.store.GetAuthProviderByProviderAndProviderUserID(txCtx, proofProvider, proofProviderUserID)
		if err != nil {
			if errors.Is(err, store.ErrorAuthProviderNotFound) {
				return ErrInvalidCredentials
			}
			return err
		}
		if proof.UserID != user.ID {
			return ErrInvalidCredentials
		}

		if _, err := s.store.GetAuthProviderByProviderAndProviderUserID(txCtx, link.Provider, *link.ProviderUserID); err == nil {
			return ErrAuthProviderAlreadyLinked
		} else if err != store.ErrorAuthProviderNotFound {
			return err
		}

		if err := s.store.ConsumePendingProviderLink(txCtx, linkID, now); err != nil {
			if errors.Is(err, store.ErrorPendingProviderLinkNotFound) {
				return ErrPendingProviderLinkInvalid
			}
			return err
		}

		if proofProvider == link.Provider {
			if err := s.store.UpdateAuthProviderIdentity(txCtx, user.ID, link.Provider, *link.ProviderUserID); err != nil {
				return err
			}
			if err := s.securityEvents.CredentialProviderChanged(txCtx, securityevent.Credential{
				UserID: user.ID, Provider: link.Provider,
			}); err != nil {
				return err
			}
		} else if err := s.linkExternalIdentityToUser(txCtx, user.ID, link.Provider, *link.ProviderUserID); err != nil {
			return err
		}
		if link.Provider == domain.ProviderApple {
			if s.appleCredentials == nil {
				return errors.New("apple credential storage is unavailable")
			}
			if err := s.appleCredentials.PromoteProviderLink(txCtx, user.ID, link.ID); err != nil {
				return err
			}
		}
		if link.ProviderEmailVerified {
			if err := s.markCurrentEmailVerified(txCtx, &user, *link.ProviderEmail, now); err != nil {
				return err
			}
		}
		return s.enqueueAuthMethodChanged(txCtx, user, link.Provider, domain.EmailTemplateAuthMethodAdded, now)
	})
	if err != nil {
		return domain.User{}, err
	}

	return user, nil
}

func (s *Service) markCurrentEmailVerified(ctx context.Context, user *domain.User, providerEmail string, verifiedAt time.Time) error {
	if user.EmailVerifiedAt != nil || !strings.EqualFold(user.Email, providerEmail) {
		return nil
	}
	updated, err := s.store.MarkUserEmailVerified(ctx, user.ID, user.Email, verifiedAt)
	if err != nil {
		return err
	}
	if updated {
		user.EmailVerifiedAt = &verifiedAt
	}
	return nil
}

func (s *Service) linkExternalIdentityToUser(
	ctx context.Context,
	userID uuid.UUID,
	provider domain.Provider,
	providerUserID string,
) error {
	return s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		existing, err := s.store.GetAuthProviderByProviderAndProviderUserID(
			txCtx,
			provider,
			providerUserID,
		)
		if err == nil {
			if existing.UserID == userID {
				return nil
			}
			return ErrAuthProviderAlreadyLinked
		}
		if err != store.ErrorAuthProviderNotFound {
			return err
		}

		_, err = s.store.GetAuthProviderByMethodAndUserID(txCtx, provider, userID)
		if err == nil {
			return ErrAuthProviderAlreadyLinkedToUser
		}
		if err != store.ErrorAuthProviderNotFound {
			return err
		}

		_, err = s.store.CreateAuthProvider(txCtx, domain.AuthProvider{
			UserID:         userID,
			Provider:       provider,
			ProviderUserID: &providerUserID,
		})
		if err != nil {
			return err
		}
		return s.securityEvents.CredentialProviderLinked(txCtx, securityevent.Credential{UserID: userID, Provider: provider})
	})
}

func (s *Service) UnlinkAuthProvider(ctx context.Context, userID uuid.UUID, provider domain.Provider) error {
	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		if err := s.store.LockUserForAuthMethodMutation(txCtx, userID); err != nil {
			return err
		}

		count, err := s.store.CountAuthMethods(txCtx, userID)
		if err != nil {
			return err
		}

		if count <= 1 {
			return ErrCannotRemoveLastAuthMethod
		}
		user, err := s.store.GetUserByID(txCtx, userID)
		if err != nil {
			return err
		}
		if provider == domain.ProviderApple {
			if err := s.store.CreateAppleTokenRevocationForUser(txCtx, uuid.New(), userID); err != nil && !errors.Is(err, store.ErrorAuthProviderNotFound) {
				return err
			}
		}

		if err := s.store.DeleteAuthProviderByMethodAndUserID(txCtx, provider, userID); err != nil {
			return err
		}
		if provider == domain.ProviderPassword {
			if err := s.store.DeletePendingPasswordResetsByUserID(txCtx, userID); err != nil {
				return err
			}
		}

		if err := s.enqueueAuthMethodChanged(txCtx, user, provider, domain.EmailTemplateAuthMethodRemoved, time.Now().UTC()); err != nil {
			return err
		}
		return s.securityEvents.CredentialProviderRemoved(txCtx, securityevent.Credential{UserID: userID, Provider: provider})
	})
	if err != nil {
		return err
	}
	return nil
}

func (s *Service) AddPassword(ctx context.Context, userID uuid.UUID, passwordHash string) error {
	return s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		if err := s.store.LockUserForAuthMethodMutation(txCtx, userID); err != nil {
			return err
		}
		_, err := s.store.GetAuthProviderByMethodAndUserID(txCtx, domain.ProviderPassword, userID)
		if err == nil {
			return ErrPasswordAlreadyExists
		}
		if err != store.ErrorAuthProviderNotFound {
			return err
		}
		user, err := s.store.GetUserByID(txCtx, userID)
		if err != nil {
			return err
		}

		_, err = s.store.CreateAuthProvider(txCtx, domain.AuthProvider{
			UserID:       userID,
			Provider:     domain.ProviderPassword,
			PasswordHash: &passwordHash,
		})

		if err != nil {
			return err
		}
		if err := s.store.DeletePendingPasswordResetsByUserID(txCtx, userID); err != nil {
			return err
		}
		if err := s.enqueueAuthMethodChanged(txCtx, user, domain.ProviderPassword, domain.EmailTemplateAuthMethodAdded, time.Now().UTC()); err != nil {
			return err
		}
		return s.securityEvents.CredentialPasswordAdded(txCtx, securityevent.Credential{UserID: userID})
	})
}

func (s *Service) ChangePassword(ctx context.Context, userID uuid.UUID, sessionID uuid.UUID, currentPassword string, newPasswordHash string) error {
	return s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		if err := s.store.LockUserForAuthMethodMutation(txCtx, userID); err != nil {
			return err
		}
		provider, err := s.store.GetAuthProviderByMethodAndUserID(txCtx, domain.ProviderPassword, userID)
		if err != nil {
			return err
		}

		ok, err := Verify(currentPassword, *provider.PasswordHash)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInvalidCredentials
		}
		user, err := s.store.GetUserByID(txCtx, userID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		currentSession, err := s.store.GetActiveSessionByIDForUpdate(txCtx, sessionID, now)
		if err != nil {
			return err
		}
		if currentSession.UserID != userID {
			return store.ErrSessionNotFound
		}
		sessions, err := s.store.ListActiveSessionsByUserID(txCtx, userID, now)
		if err != nil {
			return err
		}
		// Write access-token cutoffs before mutating the database. If a later
		// cutoff or database operation fails, PostgreSQL rolls back while any
		// successful cutoff remains as a conservative, fail-closed revocation.
		for _, session := range sessions {
			if session.ID == sessionID {
				continue
			}
			if err := s.accessTokenRevocations.RevokeSession(txCtx, session.ID, now); err != nil {
				return err
			}
		}
		if err := s.store.UpdatePasswordHash(txCtx, userID, newPasswordHash); err != nil {
			return err
		}
		if err := s.store.RevokeOtherSessionsByUserID(txCtx, userID, sessionID, now); err != nil {
			return err
		}
		if err := s.store.DeleteRefreshTokensForOtherSessions(txCtx, userID, sessionID); err != nil {
			return err
		}
		if err := s.store.DeletePendingPasswordResetsByUserID(txCtx, userID); err != nil {
			return err
		}
		if err := s.store.UpdateSessionAuthentication(txCtx, userID, sessionID, domain.AuthenticationMethodPassword, now); err != nil {
			return err
		}
		if err := s.enqueuePasswordChanged(txCtx, user, now); err != nil {
			return err
		}
		return s.securityEvents.CredentialPasswordChanged(txCtx, securityevent.Credential{UserID: userID, SessionID: &sessionID})
	})
}

func (s *Service) VerifyPassword(ctx context.Context, userID uuid.UUID, password string) error {
	provider, err := s.store.GetAuthProviderByMethodAndUserID(ctx, domain.ProviderPassword, userID)
	if err != nil || provider.PasswordHash == nil {
		if errors.Is(err, store.ErrorAuthProviderNotFound) || provider.PasswordHash == nil {
			return ErrInvalidCredentials
		}
		return err
	}
	ok, err := Verify(password, *provider.PasswordHash)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidCredentials
	}
	return nil
}

func (s *Service) upgradePasswordHashIfNeeded(
	ctx context.Context,
	userID uuid.UUID,
	password string,
	storedHash string,
	verification PasswordHashVerification,
) error {
	for attempt := 0; attempt < 2; attempt++ {
		if !verification.Valid {
			return ErrInvalidCredentials
		}
		if !verification.NeedsRehash {
			return nil
		}

		upgradedHash, err := hashPassword(password)
		if err != nil {
			return err
		}
		updated, err := s.store.CompareAndSwapPasswordHash(ctx, userID, storedHash, upgradedHash)
		if err != nil {
			return err
		}
		if updated {
			return nil
		}

		provider, err := s.store.GetAuthProviderByMethodAndUserID(ctx, domain.ProviderPassword, userID)
		if err != nil || provider.PasswordHash == nil {
			if errors.Is(err, store.ErrorAuthProviderNotFound) || provider.PasswordHash == nil {
				return ErrInvalidCredentials
			}
			return err
		}
		storedHash = *provider.PasswordHash
		verification, err = VerifyPasswordHash(password, storedHash)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn(logging.EventAuthenticationOutcome,
					logging.OperationField(logging.OperationLogin),
					logging.OutcomeField(logging.OutcomeFailed),
					logging.ErrorCodeField(logging.ErrorInternalFailure),
				)
			}
			return ErrInvalidCredentials
		}
	}

	return ErrInvalidCredentials
}

func (s *Service) VerifyExternalIdentity(
	ctx context.Context,
	userID uuid.UUID,
	provider domain.Provider,
	providerUserID string,
) error {
	if providerUserID == "" {
		return ErrInvalidCredentials
	}
	linked, err := s.store.GetAuthProviderByProviderAndProviderUserID(ctx, provider, providerUserID)
	if err != nil {
		if errors.Is(err, store.ErrorAuthProviderNotFound) {
			return ErrInvalidCredentials
		}
		return err
	}
	if linked.UserID != userID {
		return ErrInvalidCredentials
	}
	return nil
}

func (s *Service) SetPassword(ctx context.Context, userID uuid.UUID, passwordHash string, now time.Time) error {
	return s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		if err := s.store.LockUserForAuthMethodMutation(txCtx, userID); err != nil {
			return err
		}
		user, err := s.store.GetUserByID(txCtx, userID)
		if err != nil {
			return err
		}

		_, err = s.store.GetAuthProviderByMethodAndUserID(txCtx, domain.ProviderPassword, userID)
		if err == nil {
			return ErrPasswordAlreadyExists
		}
		if !errors.Is(err, store.ErrorAuthProviderNotFound) {
			return err
		}
		markerAt := time.Now().UTC()
		if now.After(markerAt) {
			markerAt = now
		}
		if err := s.accessTokenRevocations.RevokeUser(txCtx, userID, markerAt); err != nil {
			return err
		}
		_, err = s.store.CreateAuthProvider(txCtx, domain.AuthProvider{
			UserID:       userID,
			Provider:     domain.ProviderPassword,
			PasswordHash: &passwordHash,
		})
		if err != nil {
			return err
		}
		if err := s.store.RevokeAllSessionsForUser(txCtx, userID, now); err != nil {
			return err
		}
		if err := s.store.DeleteRefreshTokensByUserID(txCtx, userID); err != nil {
			return err
		}
		if err := s.store.DeletePendingPasswordResetsByUserID(txCtx, userID); err != nil {
			return err
		}
		if err := s.enqueuePasswordChanged(txCtx, user, now); err != nil {
			return err
		}
		if err := s.publish(txCtx, webhook.NewUserUpdated(userID, now)); err != nil {
			return err
		}
		return s.securityEvents.CredentialPasswordAdded(txCtx, securityevent.Credential{UserID: userID})
	})
}

func (s *Service) DisableUser(ctx context.Context, userID uuid.UUID) error {
	return s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		user, err := s.store.GetUserByIDForUpdate(txCtx, userID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if err := s.accessTokenRevocations.RevokeUser(txCtx, userID, now); err != nil {
			return err
		}
		if err := s.store.DisableUser(txCtx, userID, now); err != nil {
			return err
		}
		if err := s.store.RevokeAllSessionsForUser(txCtx, userID, now); err != nil {
			return err
		}
		if err := s.store.DeleteRefreshTokensByUserID(txCtx, userID); err != nil {
			return err
		}
		if err := email.Enqueue(txCtx, s.store, user.Email, domain.EmailTemplateAccountDisabled, email.TemplateData{
			email.TemplateVariableOccurredAt: email.OccurredAt(now),
		}, now); err != nil {
			return err
		}
		return s.publish(txCtx, webhook.NewUserUpdated(userID, now))
	})
}

func (s *Service) ChangeUsername(ctx context.Context, userID uuid.UUID, username string) error {
	err := ValidateUsername(username)
	if err != nil {
		return err
	}

	err = s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		if err := s.store.UpdateUsername(txCtx, userID, username); err != nil {
			return err
		}
		return s.publish(txCtx, webhook.NewUserUpdated(userID, time.Now()))
	})
	if err != nil {
		if store.IsUniqueViolation(err, store.ConstraintUserUsername) {
			return ErrUsernameTaken
		}
		return err
	}

	return nil
}

func (s *Service) publish(ctx context.Context, evt webhook.Envelope) error {
	err := s.webhookPublisher.Publish(ctx, evt)
	if err != nil && s.logger != nil {
		s.logger.Log(ctx, logging.LevelError, logging.EventWebhookDelivery,
			logging.OperationField(logging.OperationWebhookPublish),
			logging.OutcomeField(logging.OutcomeFailed),
			logging.ErrorCodeField(logging.ErrorStorageUnavailable),
		)
	}
	return err
}

func (s *Service) IsProviderEnabled(provider domain.Provider) bool {
	if provider == domain.ProviderPassword {
		return true
	}

	for _, p := range s.oauthProviders.Providers {
		if domain.Provider(p.Name) == provider {
			return true
		}
	}

	return false
}

func (s *Service) enqueueAccountCreated(
	ctx context.Context,
	user domain.User,
	provider domain.Provider,
	now time.Time,
) error {
	return email.Enqueue(ctx, s.store, user.Email, domain.EmailTemplateAccountCreated, email.TemplateData{
		email.TemplateVariableUsername:   user.Username,
		email.TemplateVariableAuthMethod: string(provider),
		email.TemplateVariableOccurredAt: email.OccurredAt(now),
	}, now)
}

func (s *Service) enqueueAuthMethodChanged(
	ctx context.Context,
	user domain.User,
	provider domain.Provider,
	template domain.EmailTemplate,
	now time.Time,
) error {
	return email.Enqueue(ctx, s.store, user.Email, template, email.TemplateData{
		email.TemplateVariableAuthMethod: string(provider),
		email.TemplateVariableOccurredAt: email.OccurredAt(now),
	}, now)
}

func (s *Service) enqueuePasswordChanged(ctx context.Context, user domain.User, now time.Time) error {
	return email.Enqueue(ctx, s.store, user.Email, domain.EmailTemplatePasswordChanged, email.TemplateData{
		email.TemplateVariableOccurredAt: email.OccurredAt(now),
	}, now)
}

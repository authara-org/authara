package organization

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/authara-org/authara/internal/config"
	"github.com/authara-org/authara/internal/domain"
	emailpkg "github.com/authara-org/authara/internal/email"
	"github.com/authara-org/authara/internal/logging"
	"github.com/authara-org/authara/internal/session/token"
	"github.com/authara-org/authara/internal/store"
	"github.com/authara-org/authara/internal/store/tx"
	"github.com/authara-org/authara/internal/webhook"
	"github.com/google/uuid"
)

type Config struct {
	Store                            *store.Store
	Tx                               *tx.Manager
	WebhookPublisher                 webhook.Publisher
	Logger                           *logging.Logger
	InvitationTTL                    time.Duration
	Policy                           config.OrganizationPolicyReader
	UI                               config.UIPolicyReader
	PublicURL                        string
	Mode                             OrgMode
	InvitationDeliveryProfiles       map[string]config.InvitationDeliveryProfile
	DefaultInvitationDeliveryProfile string
	AccessTokenRevocations           *token.AccessTokenRevocations
}

type Service struct {
	store                            *store.Store
	tx                               *tx.Manager
	webhookPublisher                 webhook.Publisher
	logger                           *logging.Logger
	policy                           config.OrganizationPolicyReader
	ui                               config.UIPolicyReader
	publicURL                        string
	mode                             OrgMode
	invitationDeliveryProfiles       map[string]config.InvitationDeliveryProfile
	defaultInvitationDeliveryProfile string
	accessTokenRevocations           *token.AccessTokenRevocations
}

type UserOrganization struct {
	Organization domain.Organization
	Membership   domain.OrganizationMembership
}

type CreateOrganizationInput struct {
	Name            string
	CreatedByUserID uuid.UUID
}

func New(cfg Config) *Service {
	pub := cfg.WebhookPublisher
	if pub == nil {
		pub = webhook.NoopPublisher{}
	}
	policy := cfg.Policy
	if policy == nil {
		policy = config.OrganizationPolicyReaderFunc(func() config.OrganizationPolicy {
			return config.OrganizationPolicy{InvitationTTL: cfg.InvitationTTL}
		})
	}
	ui := cfg.UI
	if ui == nil {
		ui = config.UIPolicyReaderFunc(func() config.UIPolicy { return config.UIPolicy{UserEnabled: true} })
	}
	profiles := make(map[string]config.InvitationDeliveryProfile, len(cfg.InvitationDeliveryProfiles)+1)
	for key, profile := range cfg.InvitationDeliveryProfiles {
		profiles[key] = profile
	}
	if _, ok := profiles[config.DefaultInvitationDeliveryProfile]; !ok {
		profiles[config.DefaultInvitationDeliveryProfile] = config.InvitationDeliveryProfile{
			Target:         config.InvitationTargetHosted,
			EmailAction:    config.InvitationEmailLinkAndCode,
			TokenTransport: config.InvitationTokenQuery,
		}
	}
	defaultProfile := cfg.DefaultInvitationDeliveryProfile
	if defaultProfile == "" {
		defaultProfile = config.DefaultInvitationDeliveryProfile
	}

	return &Service{
		store:                            cfg.Store,
		tx:                               cfg.Tx,
		webhookPublisher:                 pub,
		logger:                           cfg.Logger,
		policy:                           policy,
		ui:                               ui,
		publicURL:                        strings.TrimRight(cfg.PublicURL, "/"),
		mode:                             cfg.Mode,
		invitationDeliveryProfiles:       profiles,
		defaultInvitationDeliveryProfile: defaultProfile,
		accessTokenRevocations:           cfg.AccessTokenRevocations,
	}
}

func (s *Service) EnsureDefaultOrganization(ctx context.Context, user domain.User) (domain.Organization, domain.OrganizationMembership, error) {
	var org domain.Organization
	var membership domain.OrganizationMembership
	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		var created bool
		var err error
		org, membership, created, err = s.EnsureInitialOrganization(txCtx, user, SignupSourceDirect)
		if err != nil || !created {
			return err
		}
		now := time.Now().UTC()
		if err := s.publish(txCtx, webhook.NewOrganizationCreated(org, now)); err != nil {
			return err
		}
		return s.publish(txCtx, webhook.NewOrganizationMembershipCreated(membership, now))
	})
	return org, membership, err
}

func (s *Service) EnsureInitialOrganization(ctx context.Context, user domain.User, source SignupSource) (domain.Organization, domain.OrganizationMembership, bool, error) {
	var org domain.Organization
	var membership domain.OrganizationMembership
	if user.AccountKind != domain.AccountKindStandard {
		return org, membership, false, ErrOrganizationOperationForbidden
	}
	plan, err := SignupOrganizationPlanFor(s.mode, source)
	if err != nil || !plan.CreateInitialOrg {
		return org, membership, false, err
	}

	created := false
	err = s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		var err error
		org, membership, created, err = s.store.EnsureOrganizationForUserWithCreated(
			txCtx,
			user.ID,
			defaultOrganizationName(user.Username, user.Email),
			plan.InitialOrgKind,
		)
		return err
	})
	return org, membership, created, err
}

func (s *Service) DefaultOrganizationForUser(ctx context.Context, userID uuid.UUID) (domain.Organization, domain.OrganizationMembership, error) {
	org, membership, err := s.store.GetPersonalOrganizationForUser(ctx, userID)
	if err == nil || !errors.Is(err, store.ErrOrganizationNotFound) {
		return org, membership, err
	}

	memberships, err := s.store.ListOrganizationMembershipsByUserID(ctx, userID)
	if err != nil {
		return domain.Organization{}, domain.OrganizationMembership{}, err
	}
	if len(memberships) == 0 {
		return domain.Organization{}, domain.OrganizationMembership{}, store.ErrOrganizationNotFound
	}
	membership = memberships[0]
	org, err = s.store.GetOrganizationByID(ctx, membership.OrganizationID)
	return org, membership, err
}

func (s *Service) RequireMembership(ctx context.Context, userID uuid.UUID, organizationID uuid.UUID) (domain.OrganizationMembership, error) {
	return s.store.GetOrganizationMembership(ctx, organizationID, userID)
}

func (s *Service) GetOrganization(ctx context.Context, organizationID uuid.UUID) (domain.Organization, error) {
	return s.store.GetOrganizationByID(ctx, organizationID)
}

func (s *Service) CreateOrganization(ctx context.Context, in CreateOrganizationInput) (domain.Organization, domain.OrganizationMembership, error) {
	if !s.mode.AllowsUserCreatedTeamOrgs() {
		return domain.Organization{}, domain.OrganizationMembership{}, ErrOrganizationOperationForbidden
	}
	if in.CreatedByUserID == uuid.Nil {
		return domain.Organization{}, domain.OrganizationMembership{}, store.ErrUserNotFound
	}

	var org domain.Organization
	var membership domain.OrganizationMembership
	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		user, err := s.store.GetUserByID(txCtx, in.CreatedByUserID)
		if err != nil {
			return err
		}
		if user.AccountKind != domain.AccountKindStandard {
			return ErrOrganizationOperationForbidden
		}

		createdBy := in.CreatedByUserID
		org, err = s.store.CreateOrganization(txCtx, domain.Organization{
			Name:            in.Name,
			Kind:            domain.OrganizationKindTeam,
			CreatedByUserID: &createdBy,
		})
		if err != nil {
			return err
		}

		membership, err = s.store.CreateOrganizationMembership(txCtx, domain.OrganizationMembership{
			OrganizationID: org.ID,
			UserID:         in.CreatedByUserID,
			Role:           domain.OrganizationRoleOwner,
		})
		if err != nil {
			return err
		}

		now := time.Now().UTC()
		if err := s.publish(txCtx, webhook.NewOrganizationCreated(org, now)); err != nil {
			return err
		}
		return s.publish(txCtx, webhook.NewOrganizationMembershipCreated(membership, now))
	})
	if err != nil {
		return domain.Organization{}, domain.OrganizationMembership{}, err
	}

	return org, membership, nil
}

func (s *Service) CreateOrganizationForOrglessUser(ctx context.Context, in CreateOrganizationInput) (domain.Organization, domain.OrganizationMembership, error) {
	if s.mode != OrgModeSingle {
		return domain.Organization{}, domain.OrganizationMembership{}, ErrOrganizationOperationForbidden
	}
	if in.CreatedByUserID == uuid.Nil {
		return domain.Organization{}, domain.OrganizationMembership{}, store.ErrUserNotFound
	}

	var org domain.Organization
	var membership domain.OrganizationMembership
	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		user, err := s.store.GetUserByIDForUpdate(txCtx, in.CreatedByUserID)
		if err != nil {
			return err
		}
		if user.AccountKind != domain.AccountKindStandard {
			return ErrOrganizationOperationForbidden
		}
		memberships, err := s.store.ListOrganizationMembershipsByUserID(txCtx, in.CreatedByUserID)
		if err != nil {
			return err
		}
		if len(memberships) != 0 {
			return ErrOrganizationSingleMembershipConflict
		}

		createdBy := in.CreatedByUserID
		org, err = s.store.CreateOrganization(txCtx, domain.Organization{
			Name:            in.Name,
			Kind:            domain.OrganizationKindTeam,
			CreatedByUserID: &createdBy,
		})
		if err != nil {
			return err
		}
		membership, err = s.store.CreateOrganizationMembership(txCtx, domain.OrganizationMembership{
			OrganizationID: org.ID,
			UserID:         in.CreatedByUserID,
			Role:           domain.OrganizationRoleOwner,
		})
		if err != nil {
			return err
		}

		now := time.Now().UTC()
		if err := s.publish(txCtx, webhook.NewOrganizationCreated(org, now)); err != nil {
			return err
		}
		return s.publish(txCtx, webhook.NewOrganizationMembershipCreated(membership, now))
	})
	if err != nil {
		return domain.Organization{}, domain.OrganizationMembership{}, err
	}
	return org, membership, nil
}

func (s *Service) UpdateOrganization(ctx context.Context, organizationID uuid.UUID, name string) (domain.Organization, error) {
	if organizationID == uuid.Nil {
		return domain.Organization{}, store.ErrOrganizationNotFound
	}
	var org domain.Organization
	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		var err error
		org, err = s.store.UpdateOrganizationName(txCtx, organizationID, name)
		if err != nil {
			return err
		}
		return s.publish(txCtx, webhook.NewOrganizationUpdated(org, time.Now().UTC()))
	})
	if err != nil {
		return domain.Organization{}, err
	}
	return org, nil
}

func (s *Service) ListUserOrganizations(ctx context.Context, userID uuid.UUID) ([]UserOrganization, error) {
	memberships, err := s.store.ListOrganizationMembershipsByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}

	out := make([]UserOrganization, 0, len(memberships))
	for _, membership := range memberships {
		org, err := s.store.GetOrganizationByID(ctx, membership.OrganizationID)
		if err != nil {
			return nil, err
		}
		out = append(out, UserOrganization{Organization: org, Membership: membership})
	}
	return out, nil
}

func (s *Service) ListUserOrganizationsPage(ctx context.Context, userID uuid.UUID, options ListOptions) (Page[UserOrganization], error) {
	cursor, limit, err := decodeListOptions(options, organizationsCursorKind, userID)
	if err != nil {
		return Page[UserOrganization]{}, err
	}
	rows, err := s.store.ListUserOrganizationsPage(ctx, userID, cursor, limit+1)
	if err != nil {
		return Page[UserOrganization]{}, err
	}
	items := make([]UserOrganization, 0, len(rows))
	for _, row := range rows {
		items = append(items, UserOrganization{Organization: row.Organization, Membership: row.Membership})
	}
	return finishPage(items, limit, organizationsCursorKind, userID, func(item UserOrganization) (time.Time, uuid.UUID) {
		return item.Membership.CreatedAt, item.Membership.OrganizationID
	})
}

func (s *Service) ListUserMemberships(ctx context.Context, userID uuid.UUID) ([]UserOrganization, error) {
	if _, err := s.store.GetUserByID(ctx, userID); err != nil {
		return nil, err
	}
	return s.ListUserOrganizations(ctx, userID)
}

func (s *Service) ListUserMembershipsPage(ctx context.Context, userID uuid.UUID, options ListOptions) (Page[UserOrganization], error) {
	if _, err := s.store.GetUserByID(ctx, userID); err != nil {
		return Page[UserOrganization]{}, err
	}
	cursor, limit, err := decodeListOptions(options, membershipsCursorKind, userID)
	if err != nil {
		return Page[UserOrganization]{}, err
	}
	rows, err := s.store.ListUserOrganizationsPage(ctx, userID, cursor, limit+1)
	if err != nil {
		return Page[UserOrganization]{}, err
	}
	items := make([]UserOrganization, 0, len(rows))
	for _, row := range rows {
		items = append(items, UserOrganization{Organization: row.Organization, Membership: row.Membership})
	}
	return finishPage(items, limit, membershipsCursorKind, userID, func(item UserOrganization) (time.Time, uuid.UUID) {
		return item.Membership.CreatedAt, item.Membership.OrganizationID
	})
}

func (s *Service) ListOrganizationMembers(ctx context.Context, organizationID uuid.UUID) ([]domain.OrganizationMember, error) {
	if _, err := s.store.GetOrganizationByID(ctx, organizationID); err != nil {
		return nil, err
	}
	return s.store.ListOrganizationMembersByOrganizationID(ctx, organizationID)
}

func (s *Service) ListOrganizationMembersPage(ctx context.Context, organizationID uuid.UUID, options ListOptions) (Page[domain.OrganizationMember], error) {
	if _, err := s.store.GetOrganizationByID(ctx, organizationID); err != nil {
		return Page[domain.OrganizationMember]{}, err
	}
	cursor, limit, err := decodeListOptions(options, membersCursorKind, organizationID)
	if err != nil {
		return Page[domain.OrganizationMember]{}, err
	}
	items, err := s.store.ListOrganizationMembersPage(ctx, organizationID, cursor, limit+1)
	if err != nil {
		return Page[domain.OrganizationMember]{}, err
	}
	return finishPage(items, limit, membersCursorKind, organizationID, func(item domain.OrganizationMember) (time.Time, uuid.UUID) {
		return item.Membership.CreatedAt, item.Membership.UserID
	})
}

func (s *Service) ListCurrentOrganizationMembers(ctx context.Context, userID uuid.UUID, organizationID uuid.UUID) ([]domain.OrganizationMember, error) {
	if !s.mode.HasVisibleOrganizations() {
		return nil, ErrOrganizationOperationForbidden
	}
	if _, err := s.store.GetOrganizationMembership(ctx, organizationID, userID); err != nil {
		return nil, err
	}
	return s.ListOrganizationMembers(ctx, organizationID)
}

func (s *Service) ListCurrentOrganizationMembersPage(ctx context.Context, userID uuid.UUID, organizationID uuid.UUID, options ListOptions) (Page[domain.OrganizationMember], error) {
	if !s.mode.HasVisibleOrganizations() {
		return Page[domain.OrganizationMember]{}, ErrOrganizationOperationForbidden
	}
	if _, err := s.store.GetOrganizationMembership(ctx, organizationID, userID); err != nil {
		return Page[domain.OrganizationMember]{}, err
	}
	return s.ListOrganizationMembersPage(ctx, organizationID, options)
}

func (s *Service) GetOrganizationMember(ctx context.Context, organizationID uuid.UUID, userID uuid.UUID) (domain.OrganizationMember, error) {
	if _, err := s.store.GetOrganizationByID(ctx, organizationID); err != nil {
		return domain.OrganizationMember{}, err
	}
	return s.store.GetOrganizationMember(ctx, organizationID, userID)
}

type UpdateOrganizationMemberInput struct {
	OrganizationID uuid.UUID
	UserID         uuid.UUID
	ActorUserID    uuid.UUID
	Role           domain.OrganizationRole
}

func (s *Service) UpdateOrganizationMember(ctx context.Context, in UpdateOrganizationMemberInput) (domain.OrganizationMembership, error) {
	if in.Role != domain.OrganizationRoleAdmin && in.Role != domain.OrganizationRoleMember {
		return domain.OrganizationMembership{}, ErrInvalidOrganizationRole
	}
	var membership domain.OrganizationMembership
	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		org, err := s.store.GetOrganizationByIDForUpdate(txCtx, in.OrganizationID)
		if err != nil {
			return err
		}
		actor, err := s.store.GetOrganizationMembership(txCtx, in.OrganizationID, in.ActorUserID)
		if err != nil {
			if errors.Is(err, store.ErrOrganizationMembershipNotFound) {
				return ErrOrganizationActorNotMember
			}
			return err
		}
		current, err := s.store.GetOrganizationMembership(txCtx, in.OrganizationID, in.UserID)
		if err != nil {
			return err
		}
		if actor.Role != domain.OrganizationRoleOwner &&
			(actor.Role != domain.OrganizationRoleAdmin || current.Role == domain.OrganizationRoleOwner) {
			return ErrOrganizationActorNotAllowed
		}
		if current.Role == domain.OrganizationRoleOwner {
			return ErrLastOrganizationOwner
		}
		if current.Role == in.Role {
			membership = current
			return nil
		}
		now := time.Now().UTC()
		if err := s.accessTokenRevocations.RevokeMembership(txCtx, in.UserID, in.OrganizationID, now); err != nil {
			return err
		}
		membership, err = s.store.UpdateOrganizationMembershipRole(txCtx, in.OrganizationID, in.UserID, in.Role)
		if err != nil {
			return err
		}
		user, err := s.store.GetUserByID(txCtx, in.UserID)
		if err != nil {
			return err
		}
		if err := emailpkg.Enqueue(txCtx, s.store, user.Email, domain.EmailTemplateOrganizationRoleChanged, emailpkg.TemplateData{
			emailpkg.TemplateVariableOrganizationName: org.Name,
			emailpkg.TemplateVariablePreviousRole:     string(current.Role),
			emailpkg.TemplateVariableRole:             string(membership.Role),
			emailpkg.TemplateVariableOccurredAt:       emailpkg.OccurredAt(now),
		}, now); err != nil {
			return err
		}
		return s.publish(txCtx, webhook.NewOrganizationMembershipUpdated(membership, now))
	})
	if err != nil {
		return domain.OrganizationMembership{}, err
	}
	return membership, nil
}

func (s *Service) DeleteOrganizationMember(ctx context.Context, organizationID uuid.UUID, userID uuid.UUID) error {
	return s.RemoveOrganizationMember(ctx, RemoveOrganizationMemberInput{
		OrganizationID: organizationID,
		UserID:         userID,
		ActorUserID:    userID,
	})
}

func (s *Service) Mode() OrgMode {
	return s.mode
}

func (s *Service) SignupOrganizationPlan(source SignupSource) (SignupOrganizationPlan, error) {
	return SignupOrganizationPlanFor(s.mode, source)
}

func defaultOrganizationName(username, email string) string {
	if name := strings.TrimSpace(username); name != "" {
		return name
	}
	if local, _, ok := strings.Cut(strings.TrimSpace(email), "@"); ok && local != "" {
		return local
	}
	return "Personal workspace"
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

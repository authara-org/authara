package challenge

import (
	"context"
	"errors"
	"time"

	"github.com/authara-org/authara/internal/config"
	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/securityevent"
	"github.com/authara-org/authara/internal/session/token"
	"github.com/authara-org/authara/internal/store"
	"github.com/authara-org/authara/internal/store/tx"
	"github.com/authara-org/authara/internal/webhook"
	"github.com/google/uuid"
)

type Config struct {
	Store                  *store.Store
	Tx                     *tx.Manager
	AllowlistEnabled       bool
	ChallengeTTL           time.Duration
	MaxAttempts            int
	MaxResends             int
	MinResendInterval      time.Duration
	Policy                 config.ChallengePolicyReader
	AuthenticationPolicy   config.AuthenticationPolicyReader
	AllowlistPolicy        config.AllowlistPolicyReader
	WebhookPublisher       webhook.Publisher
	AccessTokenRevocations *token.AccessTokenRevocations
	SecurityEvents         securityevent.Recorder
}

type Service struct {
	store                  *store.Store
	tx                     *tx.Manager
	policy                 config.ChallengePolicyReader
	authenticationPolicy   config.AuthenticationPolicyReader
	allowlistPolicy        config.AllowlistPolicyReader
	webhookPublisher       webhook.Publisher
	accessTokenRevocations *token.AccessTokenRevocations
	securityEvents         securityevent.Recorder
}

func New(cfg Config) *Service {
	pub := cfg.WebhookPublisher
	if pub == nil {
		pub = webhook.NoopPublisher{}
	}

	policy := cfg.Policy
	if policy == nil {
		policy = config.StaticChallengePolicy{Policy: config.ChallengePolicy{
			Enabled: true, TTL: cfg.ChallengeTTL, VerificationCodeTTL: cfg.ChallengeTTL,
			MaxAttempts: cfg.MaxAttempts, MaxResends: cfg.MaxResends,
			MinimumResendInterval: cfg.MinResendInterval,
		}}
	}
	allowlistPolicy := cfg.AllowlistPolicy
	if allowlistPolicy == nil {
		allowlistPolicy = config.AllowlistPolicyReaderFunc(func() config.AllowlistPolicy {
			return config.AllowlistPolicy{AllowlistEnabled: cfg.AllowlistEnabled}
		})
	}
	authenticationPolicy := cfg.AuthenticationPolicy
	if authenticationPolicy == nil {
		authenticationPolicy = config.AuthenticationPolicyReaderFunc(func() config.AuthenticationPolicy {
			return config.AuthenticationPolicy{}
		})
	}
	securityEvents := cfg.SecurityEvents
	if securityEvents == nil {
		securityEvents = securityevent.NoopRecorder{}
	}

	return &Service{
		store:                  cfg.Store,
		tx:                     cfg.Tx,
		policy:                 policy,
		authenticationPolicy:   authenticationPolicy,
		allowlistPolicy:        allowlistPolicy,
		webhookPublisher:       pub,
		accessTokenRevocations: cfg.AccessTokenRevocations,
		securityEvents:         securityEvents,
	}
}

func (s *Service) CreateOpaqueChallenge(
	ctx context.Context,
	now time.Time,
	purpose domain.ChallengePurpose,
	email string,
) (uuid.UUID, error) {
	policy := s.policy.CurrentChallenge()
	var challengeID uuid.UUID

	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		challenge, err := s.store.CreateChallenge(txCtx, domain.Challenge{
			Purpose:                  purpose,
			Email:                    email,
			ExpiresAt:                now.Add(policy.TTL),
			AttemptCount:             0,
			MaxAttempts:              policy.MaxAttempts,
			ResendCount:              0,
			MaxResends:               0,
			MinimumResendInterval:    policy.MinimumResendInterval,
			HasMinimumResendInterval: true,
		})

		challengeID = challenge.ID

		return err
	})
	if err != nil {
		return uuid.Nil, err
	}

	return challengeID, nil
}

func (s *Service) createChallenge(
	ctx context.Context,
	purpose domain.ChallengePurpose,
	email string,
	now time.Time,
	createPendingAction func(context.Context, domain.Challenge) error,
) (uuid.UUID, error) {
	policy := s.policy.CurrentChallenge()
	var challengeID uuid.UUID

	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		challenge, err := s.store.CreateChallenge(txCtx, domain.Challenge{
			Purpose:                  purpose,
			Email:                    email,
			ExpiresAt:                now.Add(policy.TTL),
			AttemptCount:             0,
			MaxAttempts:              policy.MaxAttempts,
			ResendCount:              0,
			MaxResends:               policy.MaxResends,
			MinimumResendInterval:    policy.MinimumResendInterval,
			HasMinimumResendInterval: true,
		})
		if err != nil {
			return err
		}

		challengeID = challenge.ID

		if err := createPendingAction(txCtx, challenge); err != nil {
			return err
		}

		template, err := s.emailTemplateForPurpose(purpose)
		if err != nil {
			return err
		}

		return s.enqueueChallengeEmail(txCtx, challenge.ID, email, template, now, challenge.ExpiresAt)
	})
	if err != nil {
		return uuid.Nil, err
	}

	return challengeID, nil
}

func (s *Service) ResendChallenge(
	ctx context.Context,
	challengeID uuid.UUID,
	now time.Time,
) error {
	return s.resendChallenge(ctx, challengeID, now, "")
}

func (s *Service) ResendPasswordResetChallenge(ctx context.Context, challengeID uuid.UUID, now time.Time, scope PasswordResetScope) error {
	return s.resendChallenge(ctx, challengeID, now, scope)
}

func (s *Service) resendChallenge(ctx context.Context, challengeID uuid.UUID, now time.Time, scope PasswordResetScope) error {
	policy := s.policy.CurrentChallenge()
	var resultErr error

	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		challenge, err := s.store.GetChallengeByIDForUpdate(txCtx, challengeID)
		if err != nil {
			return err
		}

		if scope != "" && challenge.Purpose != domain.ChallengePurposePasswordReset {
			return store.ErrorChallengeNotFound
		}
		if err := s.validateChallengeForResend(challenge, now, policy.MinimumResendInterval); err != nil {
			resultErr = err
			return nil
		}
		if err := s.lockPendingActionForResend(txCtx, challenge); err != nil {
			if errors.Is(err, ErrChallengeConsumed) {
				resultErr = err
				return nil
			}
			return err
		}

		if scope != "" {
			action, err := s.store.GetPendingPasswordResetByChallengeID(txCtx, challenge.ID)
			if err != nil {
				return err
			}
			if _, err := s.requirePasswordResetEligibility(txCtx, action.UserID, challenge.Email, scope); err != nil {
				if errors.Is(err, ErrPasswordResetUnavailable) {
					resultErr = ErrChallengeConsumed
					return nil
				}
				return err
			}
		}

		ok, err := s.store.IncrementChallengeResendCount(txCtx, challengeID, now)
		if err != nil {
			return err
		}
		if !ok {
			resultErr = ErrTooManyResends
			return nil
		}

		template, err := s.emailTemplateForPurpose(challenge.Purpose)
		if err != nil {
			return err
		}

		return s.enqueueChallengeEmail(txCtx, challengeID, challenge.Email, template, now, challenge.ExpiresAt)
	})
	if err != nil {
		return err
	}
	return resultErr
}

func (s *Service) lockPendingActionForResend(ctx context.Context, challenge domain.Challenge) error {
	userID, guarded, err := s.pendingActionUserID(ctx, challenge)
	if err != nil || !guarded {
		return err
	}
	if _, err := s.store.GetUserByIDForUpdate(ctx, userID); err != nil {
		if errors.Is(err, store.ErrUserNotFound) {
			return ErrChallengeConsumed
		}
		return err
	}
	currentUserID, _, err := s.pendingActionUserID(ctx, challenge)
	if err != nil {
		return err
	}
	if currentUserID != userID {
		return ErrChallengeConsumed
	}
	return nil
}

func (s *Service) pendingActionUserID(ctx context.Context, challenge domain.Challenge) (uuid.UUID, bool, error) {
	switch challenge.Purpose {
	case domain.ChallengePurposePasswordReset:
		action, err := s.store.GetPendingPasswordResetByChallengeID(ctx, challenge.ID)
		if errors.Is(err, store.ErrorPendingPasswordResetNotFound) {
			return uuid.Nil, true, ErrChallengeConsumed
		}
		return action.UserID, true, err
	case domain.ChallengePurposeEmailChange:
		action, err := s.store.GetPendingEmailChangeByChallengeID(ctx, challenge.ID)
		if errors.Is(err, store.ErrorPendingEmailChangeNotFound) {
			return uuid.Nil, true, ErrChallengeConsumed
		}
		return action.UserID, true, err
	case domain.ChallengePurposeEmailVerification:
		action, err := s.store.GetEmailVerificationTransactionByChallengeID(ctx, challenge.ID)
		if errors.Is(err, store.ErrEmailVerificationTransactionNotFound) {
			return uuid.Nil, true, ErrChallengeConsumed
		}
		return action.UserID, true, err
	default:
		return uuid.Nil, false, nil
	}
}

func (s *Service) verifyChallenge(
	ctx context.Context,
	challengeID uuid.UUID,
	purpose domain.ChallengePurpose,
	code string,
	verifier *VerificationCodeService,
	now time.Time,
	beforeVerify func(context.Context, domain.Challenge) error,
	afterVerify func(context.Context, domain.Challenge) error,
) (*domain.Challenge, error) {
	var challenge domain.Challenge
	var resultErr error

	err := s.tx.WithTransaction(ctx, func(txCtx context.Context) error {
		row, err := s.store.GetChallengeByIDForUpdate(txCtx, challengeID)
		if err != nil {
			return err
		}
		challenge = row

		if err := s.validateChallengeForVerify(challenge, now); err != nil {
			resultErr = err
			return nil
		}
		if challenge.Purpose != purpose {
			resultErr = ErrUnsupportedChallengePurpose
			return nil
		}
		if beforeVerify != nil {
			if err := beforeVerify(txCtx, challenge); err != nil {
				return err
			}
		}

		if err := verifier.VerifyCode(txCtx, challengeID, code, now); err != nil {
			if errors.Is(err, ErrInvalidVerificationCode) {
				if incErr := s.store.IncrementChallengeAttemptCount(txCtx, challengeID); incErr != nil {
					return incErr
				}
			}
			resultErr = err
			return nil
		}
		if afterVerify != nil {
			if err := afterVerify(txCtx, challenge); err != nil {
				return err
			}
		}

		if err := s.store.ConsumeChallenge(txCtx, challengeID, now); err != nil {
			if err == store.ErrorChallengeAlreadyConsumed {
				resultErr = ErrChallengeConsumed
				return nil
			}
			return err
		}

		challenge.ConsumedAt = &now
		return nil
	})
	if err != nil {
		return nil, err
	}
	if resultErr != nil {
		return nil, resultErr
	}

	return &challenge, nil
}

func (s *Service) validateChallengeForVerify(
	challenge domain.Challenge,
	now time.Time,
) error {
	if challenge.IsConsumed() {
		return ErrChallengeConsumed
	}
	if challenge.IsExpired(now) {
		return ErrChallengeExpired
	}
	if !challenge.HasAttemptsRemaining() {
		return ErrTooManyAttempts
	}

	return nil
}

func (s *Service) validateChallengeForResend(
	challenge domain.Challenge,
	now time.Time,
	legacyMinimumResendInterval time.Duration,
) error {
	if challenge.IsConsumed() {
		return ErrChallengeConsumed
	}
	if challenge.IsExpired(now) {
		return ErrChallengeExpired
	}
	if challenge.ResendCount >= challenge.MaxResends {
		return ErrTooManyResends
	}
	minimumResendInterval := challenge.MinimumResendInterval
	if !challenge.HasMinimumResendInterval {
		minimumResendInterval = legacyMinimumResendInterval
	}
	if challenge.LastSentAt != nil && now.Before(challenge.LastSentAt.Add(minimumResendInterval)) {
		return ErrResendTooSoon
	}

	return nil
}

func (s *Service) enqueueChallengeEmail(
	ctx context.Context,
	challengeID uuid.UUID,
	toEmail string,
	template domain.EmailTemplate,
	now time.Time,
	deliveryDeadline time.Time,
) error {
	_, err := s.store.CreateEmailJob(ctx, domain.EmailJob{
		ChallengeID:        &challengeID,
		ToEmail:            toEmail,
		Template:           template,
		Status:             domain.EmailJobStatusPending,
		AttemptCount:       0,
		NextAttemptAt:      now,
		DeliveryDeadlineAt: deliveryDeadline,
	})
	return err
}

func (s *Service) emailTemplateForPurpose(
	purpose domain.ChallengePurpose,
) (domain.EmailTemplate, error) {
	switch purpose {
	case domain.ChallengePurposeSignup:
		return domain.EmailTemplateSignupCode, nil
	case domain.ChallengePurposePasswordReset:
		return domain.EmailTemplatePasswordResetCode, nil
	case domain.ChallengePurposeEmailChange:
		return domain.EmailTemplateEmailChangeCode, nil
	case domain.ChallengePurposeEmailVerification:
		return domain.EmailTemplateEmailChangeCode, nil
	default:
		return "", ErrUnsupportedChallengePurpose
	}
}

package token

import (
	"time"

	"github.com/authara-org/authara/internal/domain"
	"github.com/authara-org/authara/internal/session/roles"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

type Audience string

const (
	AudienceApp      Audience = "app"
	AudienceAdmin    Audience = "admin"
	AudienceOperator Audience = "operator"
)

func (a Audience) valid() bool {
	return a == AudienceApp || a == AudienceAdmin || a == AudienceOperator
}

type AccessClaims struct {
	AccountKind   domain.AccountKind `json:"account_kind,omitempty"`
	SessionID     uuid.UUID          `json:"sid"`
	OrgID         uuid.UUID          `json:"org_id"`
	OrgRole       string             `json:"org_role"`
	Orgless       bool               `json:"orgless,omitempty"`
	Roles         []roles.Role       `json:"roles"`
	EmailVerified bool               `json:"email_verified"`

	jwt.RegisteredClaims
}

type AccessTokenService struct {
	keys        *KeySet
	issuer      string
	ttlProvider func() time.Duration
}

func NewAccessTokenService(
	keys *KeySet,
	issuer string,
	ttl time.Duration,
) *AccessTokenService {
	return NewAccessTokenServiceWithTTL(keys, issuer, func() time.Duration { return ttl })
}

func NewAccessTokenServiceWithTTL(
	keys *KeySet,
	issuer string,
	ttl func() time.Duration,
) *AccessTokenService {
	return &AccessTokenService{
		keys:        keys,
		issuer:      issuer,
		ttlProvider: ttl,
	}
}

func (s *AccessTokenService) Generate(
	userID uuid.UUID,
	sessionID uuid.UUID,
	organizationID uuid.UUID,
	organizationRole string,
	audience Audience,
	roles roles.Roles,
	now time.Time,
) (string, error) {
	return s.GenerateWithEmailVerification(userID, sessionID, organizationID, organizationRole, audience, roles, false, now)
}

func (s *AccessTokenService) GenerateWithEmailVerification(
	userID uuid.UUID,
	sessionID uuid.UUID,
	organizationID uuid.UUID,
	organizationRole string,
	audience Audience,
	roles roles.Roles,
	emailVerified bool,
	now time.Time,
) (string, error) {
	return s.generateWithEmailVerification(userID, sessionID, organizationID, organizationRole, false, domain.AccountKindStandard, audience, roles, emailVerified, now)
}

func (s *AccessTokenService) GenerateOrglessWithEmailVerification(
	userID uuid.UUID,
	sessionID uuid.UUID,
	audience Audience,
	roles roles.Roles,
	emailVerified bool,
	now time.Time,
) (string, error) {
	return s.GenerateOrglessForAccount(userID, sessionID, audience, roles, domain.AccountKindStandard, emailVerified, now)
}

func (s *AccessTokenService) GenerateOrglessForAccount(
	userID uuid.UUID,
	sessionID uuid.UUID,
	audience Audience,
	roles roles.Roles,
	kind domain.AccountKind,
	emailVerified bool,
	now time.Time,
) (string, error) {
	return s.generateWithEmailVerification(userID, sessionID, uuid.Nil, "", true, kind, audience, roles, emailVerified, now)
}

func (s *AccessTokenService) generateWithEmailVerification(
	userID uuid.UUID,
	sessionID uuid.UUID,
	organizationID uuid.UUID,
	organizationRole string,
	orgless bool,
	kind domain.AccountKind,
	audience Audience,
	roles roles.Roles,
	emailVerified bool,
	now time.Time,
) (string, error) {
	if !kind.Valid() || !audience.valid() {
		return "", ErrInvalidClaims
	}
	kid, key := s.keys.SigningKey()

	claims := AccessClaims{
		AccountKind:   kind,
		SessionID:     sessionID,
		OrgID:         organizationID,
		OrgRole:       organizationRole,
		Orgless:       orgless,
		Roles:         roles.List(),
		EmailVerified: emailVerified,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			Issuer:    s.issuer,
			Subject:   userID.String(),
			Audience:  jwt.ClaimStrings{string(audience)},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(s.ttlProvider())),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	token.Header["kid"] = kid

	signed, err := token.SignedString(key)
	if err != nil {
		return "", err
	}

	return signed, nil
}

func (s *AccessTokenService) Parse(tokenString string, expectedAudience Audience, now time.Time) (*AccessClaims, error) {
	return s.parse(tokenString, now, jwt.WithAudience(string(expectedAudience)))
}

func (s *AccessTokenService) ParseAny(tokenString string, now time.Time) (*AccessClaims, error) {
	return s.parse(
		tokenString,
		now,
		jwt.WithAudience(string(AudienceApp), string(AudienceAdmin), string(AudienceOperator)),
	)
}

func (s *AccessTokenService) parse(
	tokenString string,
	now time.Time,
	audienceOption jwt.ParserOption,
) (*AccessClaims, error) {
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		audienceOption,
		jwt.WithIssuer(s.issuer),
		jwt.WithTimeFunc(func() time.Time { return now }),
	)

	tok, err := parser.ParseWithClaims(
		tokenString,
		&AccessClaims{},
		s.keyFunc,
	)
	if err != nil {
		return nil, ErrInvalidToken
	}

	claims, ok := tok.Claims.(*AccessClaims)
	if !ok || !tok.Valid {
		return nil, ErrInvalidClaims
	}

	if err := validateAccessClaims(claims, now); err != nil {
		return nil, err
	}

	return claims, nil
}

func (s *AccessTokenService) keyFunc(t *jwt.Token) (any, error) {
	kid, ok := t.Header["kid"].(string)
	if !ok {
		return nil, ErrUnknownKey
	}

	key, ok := s.keys.VerificationKey(kid)
	if !ok {
		return nil, ErrUnknownKey
	}

	return key, nil
}

func validateAccessClaims(claims *AccessClaims, now time.Time) error {
	if claims.ExpiresAt == nil || claims.ExpiresAt.Time.Before(now) {
		return ErrExpiredToken
	}

	if claims.IssuedAt == nil || claims.Subject == "" || claims.SessionID == uuid.Nil {
		return ErrInvalidClaims
	}
	if len(claims.Audience) != 1 || !Audience(claims.Audience[0]).valid() {
		return ErrInvalidClaims
	}
	// Previously issued tokens omitted account_kind and represented standard accounts.
	if claims.AccountKind == "" {
		claims.AccountKind = domain.AccountKindStandard
	}
	if !claims.AccountKind.Valid() || (claims.AccountKind == domain.AccountKindStaff && !claims.Orgless) {
		return ErrInvalidClaims
	}
	if claims.Orgless {
		if claims.OrgID != uuid.Nil || claims.OrgRole != "" {
			return ErrInvalidClaims
		}
		return nil
	}
	if claims.OrgID == uuid.Nil || claims.OrgRole == "" {
		return ErrInvalidClaims
	}

	return nil
}

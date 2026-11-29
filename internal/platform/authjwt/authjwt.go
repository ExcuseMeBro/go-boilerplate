// Package authjwt issues and verifies HS256 access tokens and provides the
// Fiber middleware that protects service routes.
//
// The auth service signs tokens; every other service only verifies them with
// the same JWT_SECRET, so no request needs a synchronous call to auth.
package authjwt

import (
	"errors"
	"strings"
	"time"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/apierr"
	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
)

// MinSecretBytes is the smallest accepted HMAC key.
const MinSecretBytes = 32

// Claims are the verified token contents.
type Claims struct {
	jwt.RegisteredClaims
	Email string `json:"email"`
}

// UserID returns the subject.
func (c Claims) UserID() string { return c.Subject }

// Manager signs and verifies tokens for one issuer/audience.
type Manager struct {
	secret   []byte
	issuer   string
	audience string
	ttl      time.Duration
	now      func() time.Time
}

// New validates the secret length.
func New(secret, issuer, audience string, ttl time.Duration) (*Manager, error) {
	if len(secret) < MinSecretBytes {
		return nil, errors.New("authjwt: secret too short")
	}
	if ttl <= 0 {
		return nil, errors.New("authjwt: ttl must be positive")
	}
	return &Manager{secret: []byte(secret), issuer: issuer, audience: audience, ttl: ttl, now: time.Now}, nil
}

// TTL is the access token lifetime.
func (m *Manager) TTL() time.Duration { return m.ttl }

// Issue signs a token for userID.
func (m *Manager) Issue(userID, email, tokenID string) (string, error) {
	now := m.now()
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			Issuer:    m.issuer,
			Audience:  jwt.ClaimStrings{m.audience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(m.ttl)),
			ID:        tokenID,
		},
		Email: email,
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(m.secret)
}

// Verify parses and fully validates a token: HS256 only, signature, exp, nbf,
// issuer, audience and a non-empty subject.
func (m *Manager) Verify(token string) (Claims, error) {
	var claims Claims
	parsed, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) { return m.secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(m.issuer),
		jwt.WithAudience(m.audience),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(m.now),
		jwt.WithLeeway(5*time.Second),
	)
	if err != nil || !parsed.Valid || claims.Subject == "" {
		return Claims{}, errors.New("authjwt: invalid token")
	}
	return claims, nil
}

const claimsKey = "auth_claims"

// Middleware requires a valid "Authorization: Bearer <token>" header.
func (m *Manager) Middleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		scheme, token, ok := strings.Cut(c.Get(fiber.HeaderAuthorization), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
			return apierr.ErrUnauthorized
		}
		claims, err := m.Verify(strings.TrimSpace(token))
		if err != nil {
			return apierr.ErrUnauthorized
		}
		c.Locals(claimsKey, claims)
		return c.Next()
	}
}

// FromCtx returns the claims set by Middleware.
func FromCtx(c fiber.Ctx) (Claims, bool) {
	claims, ok := c.Locals(claimsKey).(Claims)
	return claims, ok
}

// Settings are the JWT values every service reads from the environment.
type Settings struct {
	Secret   string
	Issuer   string
	Audience string
	TTL      time.Duration
}

// Reader is the subset of config.Reader used here (avoids an import cycle
// and keeps this package easy to test).
type Reader interface {
	Secret(key string, minLen int) string
	String(key, def string) string
	Duration(key string, def time.Duration) time.Duration
}

// ReadSettings reads JWT_SECRET, JWT_ISSUER, JWT_AUDIENCE and JWT_TTL.
func ReadSettings(r Reader) Settings {
	return Settings{
		Secret:   r.Secret("JWT_SECRET", MinSecretBytes),
		Issuer:   r.String("JWT_ISSUER", "go-boilerplate-auth"),
		Audience: r.String("JWT_AUDIENCE", "go-boilerplate"),
		TTL:      r.Duration("JWT_TTL", 15*time.Minute),
	}
}

// Manager builds a Manager from validated settings.
func (s Settings) Manager() (*Manager, error) { return New(s.Secret, s.Issuer, s.Audience, s.TTL) }

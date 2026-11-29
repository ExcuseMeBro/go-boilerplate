// Package auth is the identity service: registration, login and the current
// user. It owns the users table and announces new users with the
// user.registered event through its transactional outbox.
package auth

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"net/mail"
	"strings"
	"time"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/apierr"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/authjwt"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// Migrations are this service's schema, applied by `auth migrate`.
//
//go:embed migrations/*.sql
var migrations embed.FS

// Migrations returns the embedded migration files at the FS root.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the embed pattern guarantees the directory exists
	}
	return sub
}

// User is the public view of an account.
type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

// account includes the password hash and never leaves this package.
type account struct {
	User
	PasswordHash string
}

// ErrEmailTaken is returned by Store.Create for a duplicate email.
var ErrEmailTaken = errors.New("auth: email already registered")

// ErrNotFound is returned by Store lookups.
var ErrNotFound = errors.New("auth: user not found")

// Store persists accounts. Create must also record the user.registered event
// in the same transaction.
type Store interface {
	Create(ctx context.Context, a account) error
	ByEmail(ctx context.Context, email string) (account, error)
	ByID(ctx context.Context, id string) (account, error)
}

// Service implements the use cases.
type Service struct {
	store      Store
	tokens     *authjwt.Manager
	bcryptCost int
	dummyHash  []byte
	now        func() time.Time
}

// NewService builds the service. bcryptCost 0 means bcrypt.DefaultCost.
func NewService(store Store, tokens *authjwt.Manager, bcryptCost int) (*Service, error) {
	if bcryptCost == 0 {
		bcryptCost = bcrypt.DefaultCost
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("timing-equaliser-not-a-password"), bcryptCost)
	if err != nil {
		return nil, err
	}
	return &Service{store: store, tokens: tokens, bcryptCost: bcryptCost, dummyHash: dummy, now: time.Now}, nil
}

// Credentials is the register/login body.
type Credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// Session is returned after register and login.
type Session struct {
	User        User   `json:"user"`
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
}

const (
	minPassword = 8
	maxPassword = 72 // bcrypt ignores bytes beyond 72
)

func normalise(c Credentials) (Credentials, map[string]string) {
	fields := map[string]string{}
	email := strings.ToLower(strings.TrimSpace(c.Email))
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || len(email) > 254 {
		fields["email"] = "must be a valid email address"
	}
	if n := len(c.Password); n < minPassword || n > maxPassword {
		fields["password"] = "must be 8 to 72 bytes"
	}
	return Credentials{Email: email, Password: c.Password}, fields
}

// Register creates an account and returns a session.
func (s *Service) Register(ctx context.Context, in Credentials) (Session, error) {
	c, fields := normalise(in)
	if len(fields) > 0 {
		return Session{}, apierr.Validation(fields)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(c.Password), s.bcryptCost)
	if err != nil {
		return Session{}, err
	}
	a := account{
		User:         User{ID: uuid.NewString(), Email: c.Email, CreatedAt: s.now().UTC()},
		PasswordHash: string(hash),
	}
	if err := s.store.Create(ctx, a); err != nil {
		if errors.Is(err, ErrEmailTaken) {
			return Session{}, apierr.New(409, "email_taken", "this email is already registered")
		}
		return Session{}, err
	}
	return s.session(a.User)
}

// errBadCredentials is deliberately the same for unknown email and wrong
// password, so login does not reveal which accounts exist.
var errBadCredentials = apierr.New(401, "invalid_credentials", "email or password is incorrect")

// Login verifies credentials and returns a session.
func (s *Service) Login(ctx context.Context, in Credentials) (Session, error) {
	c, fields := normalise(in)
	if fields["email"] != "" || c.Password == "" || len(c.Password) > maxPassword {
		return Session{}, errBadCredentials
	}
	a, err := s.store.ByEmail(ctx, c.Email)
	if errors.Is(err, ErrNotFound) {
		// Spend the same time as a real comparison.
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(c.Password))
		return Session{}, errBadCredentials
	}
	if err != nil {
		return Session{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(a.PasswordHash), []byte(c.Password)) != nil {
		return Session{}, errBadCredentials
	}
	return s.session(a.User)
}

// Me returns the account behind a verified token.
func (s *Service) Me(ctx context.Context, userID string) (User, error) {
	a, err := s.store.ByID(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		// The token is valid but the account is gone.
		return User{}, apierr.ErrUnauthorized
	}
	return a.User, err
}

func (s *Service) session(u User) (Session, error) {
	tok, err := s.tokens.Issue(u.ID, u.Email, uuid.NewString())
	if err != nil {
		return Session{}, err
	}
	return Session{User: u, AccessToken: tok, TokenType: "Bearer", ExpiresIn: int(s.tokens.TTL().Seconds())}, nil
}

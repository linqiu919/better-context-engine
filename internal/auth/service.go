package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/store"
	"golang.org/x/crypto/argon2"
)

var ErrInvalidCredentials = errors.New("invalid credentials")

type Service struct {
	store store.Store
	ttl   time.Duration
}

func New(st store.Store, ttl time.Duration) *Service { return &Service{store: st, ttl: ttl} }

// Hashing a password takes 64 MB, so only a few run at once and the rest wait.
// Anybody can ask for a login, so a login that would wait behind too many others
// is turned away with ErrBusy instead.
const (
	hashingAtOnce  = 4
	loginsInQueue  = 64
	argonMemoryKiB = 64 * 1024
)

var (
	ErrBusy = errors.New("too many logins at once")

	hashing = make(chan struct{}, hashingAtOnce)
	logins  atomic.Int32
)

func argonKey(password string, salt []byte, size uint32) []byte {
	hashing <- struct{}{}
	defer func() { <-hashing }()
	return argon2.IDKey([]byte(password), salt, 3, argonMemoryKiB, 2, size)
}

// ValidatePassword enforces the minimum password policy before any
// expensive hashing or external checks run.
func ValidatePassword(password string) error {
	if utf8.RuneCountInString(password) < 10 {
		return errors.New("password must contain at least 10 characters")
	}
	return nil
}

func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hash := argonKey(password, salt, 32)
	return fmt.Sprintf("argon2id$v=19$m=65536,t=3,p=2$%s$%s", base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(hash)), nil
}

func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 || parts[0] != "argon2id" {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[3])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[4])
	if err1 != nil || err2 != nil || len(salt) == 0 || len(want) == 0 {
		return false
	}
	got := argonKey(password, salt, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// dummyHash keeps the unknown-username path as expensive as verifying a real
// account, so login response timing cannot be used to enumerate usernames.
var dummyHash, _ = HashPassword(identity.NewToken(16))

func (s *Service) Login(ctx context.Context, username, password string) (domain.User, string, domain.Session, error) {
	defer logins.Add(-1)
	if logins.Add(1) > loginsInQueue {
		return domain.User{}, "", domain.Session{}, ErrBusy
	}
	user, err := s.store.UserByUsername(ctx, username)
	if err != nil {
		VerifyPassword(dummyHash, password)
		return domain.User{}, "", domain.Session{}, ErrInvalidCredentials
	}
	if !VerifyPassword(user.PasswordHash, password) || user.Disabled {
		return domain.User{}, "", domain.Session{}, ErrInvalidCredentials
	}
	raw, session, err := s.StartSession(ctx, user)
	if err != nil {
		return domain.User{}, "", domain.Session{}, err
	}
	return user, raw, session, nil
}

// StartSession issues a session for an already-authenticated user (password
// login, registration, OAuth callback) and bumps last activity.
func (s *Service) StartSession(ctx context.Context, user domain.User) (string, domain.Session, error) {
	raw := identity.NewToken(32)
	session := domain.Session{TokenHash: TokenHash(raw), CSRFToken: identity.NewToken(24), UserID: user.ID, ExpiresAt: time.Now().Add(s.ttl)}
	if err := s.store.CreateSession(ctx, session); err != nil {
		return "", domain.Session{}, err
	}
	// The account may have been disabled, or its password replaced, since user
	// was read; whoever did that ended the sessions there were then.
	now, err := s.store.UserByID(ctx, user.ID)
	if err != nil || now.Disabled || now.PasswordHash != user.PasswordHash {
		_ = s.store.DeleteSession(context.WithoutCancel(ctx), session.TokenHash)
		if err != nil {
			return "", domain.Session{}, err
		}
		return "", domain.Session{}, ErrInvalidCredentials
	}
	_ = s.store.TouchUser(ctx, user.ID, time.Now())
	return raw, session, nil
}

func (s *Service) Authenticate(ctx context.Context, raw string) (domain.User, domain.Session, error) {
	if raw == "" {
		return domain.User{}, domain.Session{}, ErrInvalidCredentials
	}
	session, err := s.store.SessionByTokenHash(ctx, TokenHash(raw))
	if err != nil {
		return domain.User{}, domain.Session{}, ErrInvalidCredentials
	}
	user, err := s.store.UserByID(ctx, session.UserID)
	if err != nil || user.Disabled {
		return domain.User{}, domain.Session{}, ErrInvalidCredentials
	}
	return user, session, nil
}

func (s *Service) Logout(ctx context.Context, raw string) error {
	return s.store.DeleteSession(ctx, TokenHash(raw))
}

func TokenHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

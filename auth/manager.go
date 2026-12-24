package auth

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// NormalizeEmail preserves the local part and lowercases the domain. A letter
// outside ASCII never becomes an ASCII one: U+0130 and U+212A, whose lower case
// is "i" and "k", stay as they are, so that the domain remains another than the
// one it resembles.
func NormalizeEmail(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at < 0 {
		return email
	}
	return email[:at+1] + strings.Map(lowerInDomain, email[at+1:])
}

func lowerInDomain(letter rune) rune {
	lowered := unicode.ToLower(letter)
	if letter > unicode.MaxASCII && lowered <= unicode.MaxASCII {
		return letter
	}
	return lowered
}

// NormalizeUsername applies Unicode NFKC normalization.
func NormalizeUsername(username string) string {
	return norm.NFKC.String(username)
}

// CreateUserOptions is shared by normal and superuser creation.
type CreateUserOptions struct {
	Username    string
	Email       string
	Password    *string
	IsStaff     bool
	IsActive    *bool
	IsSuperuser bool
}

// UserStore is the persistence boundary used by Manager. The default
// implementation is Bun-backed; unit tests can use a deterministic store.
type UserStore interface {
	InsertUser(ctx context.Context, user *User) error
	UserByUsername(ctx context.Context, username string) (*User, error)
}

// PasswordUpdater is the optional persistence capability required by
// changepassword. The default BunStore implements it.
type PasswordUpdater interface {
	UpdatePassword(ctx context.Context, user *User) error
}

type UserByIDStore interface {
	UserByID(ctx context.Context, id string) (*User, error)
}

type UsersByEmailStore interface {
	UsersByEmail(ctx context.Context, email string) ([]*User, error)
}

// Manager owns user behavior over a replaceable persistence boundary.
type Manager struct {
	store  UserStore
	hasher *PasswordHasher
}

func NewManager(store UserStore, hasher *PasswordHasher) *Manager {
	return &Manager{store: store, hasher: hasher}
}

func (m *Manager) CreateUser(ctx context.Context, opts CreateUserOptions) (*User, error) {
	username := NormalizeUsername(opts.Username)
	if username == "" {
		return nil, ErrUsernameRequired
	}

	active := true
	if opts.IsActive != nil {
		active = *opts.IsActive
	}
	user := &User{
		Username:    username,
		Email:       NormalizeEmail(opts.Email),
		IsStaff:     opts.IsStaff,
		IsActive:    active,
		IsSuperuser: opts.IsSuperuser,
		DateJoined:  time.Now().UTC(),
	}
	if err := user.SetPassword(m.hasher, opts.Password); err != nil {
		return nil, err
	}
	if err := m.store.InsertUser(ctx, user); err != nil {
		return nil, err
	}
	return user, nil
}

func (m *Manager) CreateSuperuser(ctx context.Context, opts CreateUserOptions) (*User, error) {
	if !opts.IsStaff {
		return nil, ErrSuperuserNotStaff
	}
	if !opts.IsSuperuser {
		return nil, ErrSuperuserFlag
	}
	return m.CreateUser(ctx, opts)
}

func (m *Manager) ChangePassword(ctx context.Context, username, password string) error {
	user, err := m.store.UserByUsername(ctx, NormalizeUsername(username))
	if err != nil {
		return err
	}
	return m.SetPassword(ctx, user, password)
}

func (m *Manager) SetPassword(ctx context.Context, user *User, password string) error {
	updater, ok := m.store.(PasswordUpdater)
	if !ok {
		return errors.New("godjango auth: user store does not support password updates")
	}
	if err := user.SetPassword(m.hasher, &password); err != nil {
		return err
	}
	return updater.UpdatePassword(ctx, user)
}

func (m *Manager) UserByID(ctx context.Context, id string) (*User, error) {
	store, ok := m.store.(UserByIDStore)
	if !ok {
		return nil, errors.New("godjango auth: user store does not support ID lookup")
	}
	return store.UserByID(ctx, id)
}

// UsersByEmail finds the accounts with this address, whatever the case of its
// ASCII letters and without the spaces around it. The store is asked for the
// address as it was typed, which finds one that was stored that way, and with
// its domain in lower case, which is how CreateUser stores it: a store folds the
// case of ASCII letters only, so it would not match "Ü" with "ü". An address
// that was stored with spaces around it is found when it is given with them.
func (m *Manager) UsersByEmail(ctx context.Context, email string) ([]*User, error) {
	store, ok := m.store.(UsersByEmailStore)
	if !ok {
		return nil, errors.New("godjango auth: user store does not support email lookup")
	}
	spellings := []string{email, NormalizeEmail(email)}
	// Spaces alone trim to the address of every account that has none.
	if trimmed := strings.TrimSpace(email); trimmed != "" {
		spellings = append([]string{trimmed, NormalizeEmail(trimmed)}, spellings...)
	}
	var found []*User
	var asked []string
	for _, spelling := range spellings {
		if slices.Contains(asked, spelling) {
			continue
		}
		asked = append(asked, spelling)
		users, err := store.UsersByEmail(ctx, spelling)
		if err != nil {
			return nil, err
		}
		for _, user := range users {
			if !slices.ContainsFunc(found, func(other *User) bool { return sameAccount(other, user) }) {
				found = append(found, user)
			}
		}
	}
	return found, nil
}

// sameAccount reports whether two lookups returned one account.
func sameAccount(one, other *User) bool {
	if one == nil || other == nil {
		return one == other
	}
	return one.ID == other.ID && one.Username == other.Username
}

// Authenticate returns the active user with this name and password, and no user
// and no error otherwise. Every refusal costs one password hash at the current
// strength, so that its time does not tell which accounts exist, have no usable
// password, hold a hash that cannot be read or one made with fewer iterations.
func (m *Manager) Authenticate(ctx context.Context, username, password string) (*User, error) {
	user, err := m.store.UserByUsername(ctx, NormalizeUsername(username))
	if errors.Is(err, ErrUserNotFound) {
		return nil, m.spendHash(password)
	}
	if err != nil {
		return nil, err
	}
	if !m.hasher.IsUsable(user.PasswordHash) {
		return nil, m.spendHash(password)
	}

	ok, err := user.CheckPassword(m.hasher, password)
	switch {
	case errors.Is(err, ErrUnknownPasswordAlgorithm), errors.Is(err, ErrInvalidPasswordEncoding):
		slog.WarnContext(ctx, "stored password hash cannot be read", "user_id", user.ID, "error", err)
		return nil, m.spendHash(password)
	case err != nil:
		return nil, err
	case ok && user.IsActive:
		return user, nil
	default:
		return nil, m.hasher.spendRest(password, user.PasswordHash)
	}
}

// spendHash does the work of one password hash for a refusal that did none.
func (m *Manager) spendHash(password string) error {
	_, err := m.hasher.Encode(&password)
	return err
}

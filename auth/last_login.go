package auth

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// LastLoginStore is the optional persistence capability behind
// Manager.RecordLogin. The default BunStore has it.
type LastLoginStore interface {
	UpdateLastLogin(ctx context.Context, user *User, at time.Time) error
}

// RecordLogin stores the moment a user signs in. Whoever signs a user in calls
// it before the session changes: a password reset token is signed over the last
// login, so a link sent before stops working. With a store that has no
// UpdateLastLogin it does nothing.
func (m *Manager) RecordLogin(ctx context.Context, user *User) error {
	store, ok := m.store.(LastLoginStore)
	if !ok {
		return nil
	}
	// PostgreSQL keeps microseconds, and the value in memory has to be the
	// stored one.
	at := time.Now().UTC().Truncate(time.Microsecond)
	if err := store.UpdateLastLogin(ctx, user, at); err != nil {
		return err
	}
	user.LastLogin = &at
	return nil
}

// UpdateLastLogin sets the user's last login. It returns ErrUserNotFound when
// the user no longer exists. Like a session write it runs READ COMMITTED on
// PostgreSQL, so that two sign-ins of one user at the same moment both succeed.
func (store *BunStore) UpdateLastLogin(ctx context.Context, user *User, at time.Time) error {
	return store.writeSession(ctx, func(ctx context.Context, idb bun.IDB) error {
		result, err := idb.NewUpdate().
			Model((*User)(nil)).
			Set("last_login = ?", at).
			Where("id = ?", user.ID).
			Exec(ctx)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrUserNotFound
		}
		return nil
	})
}

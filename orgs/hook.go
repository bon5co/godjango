package orgs

import (
	"context"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/uptrace/bun"
)

// PersonalOrganizationHook returns the auth user-created hook that gives every
// new user a personal organization (S10): named after the username, slug
// derived from the username, personal_user_id set to the user, and an owner
// membership for them. It runs in the user-creation transaction, so if the
// organization cannot be created no user exists afterwards (S10a).
//
// Register it wherever the project builds an auth store:
//
//	auth.NewBunStore(db, auth.WithUserCreatedHook(orgs.PersonalOrganizationHook()))
//
// RULING(Handler 2026-12-20): every user always has a personal organization; no setting turns this off.
func PersonalOrganizationHook() auth.UserCreatedHook {
	return func(ctx context.Context, tx bun.IDB, user *auth.User) error {
		userID := user.ID
		_, err := createOrganization(ctx, tx, time.Now().UTC(), createParams{
			Name:           personalName(user.Username),
			SlugBase:       SlugFromName(user.Username),
			OwnerID:        user.ID,
			PersonalUserID: &userID,
		})
		return err
	}
}

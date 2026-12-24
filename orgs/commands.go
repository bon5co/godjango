package orgs

import (
	"context"
	"errors"
	"fmt"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/management"
)

// Commands are the management commands of organizations, for the commands a
// project registers:
//
//	setorgowner <organization-slug> <username>
//
// makes an active user an owner of the organization, member before or not. It
// is the way out when nobody is left to name an owner.
func Commands(services management.ProjectServices) []management.Command {
	return []management.Command{{
		Name:    "setorgowner",
		Summary: "Make a user an owner of an organization: setorgowner <organization-slug> <username>",
		Run: func(ctx context.Context, args []string, streams management.Streams) error {
			return setOwnerCommand(ctx, services, args, streams)
		},
	}}
}

func setOwnerCommand(
	ctx context.Context,
	services management.ProjectServices,
	args []string,
	streams management.Streams,
) (result error) {
	if len(args) != 2 {
		return &management.ExitError{
			Code: management.ExitUsage,
			Err:  errors.New("usage: setorgowner <organization-slug> <username>"),
		}
	}
	defer func() {
		if result != nil {
			result = &management.ExitError{Code: management.ExitFailure, Err: result}
		}
	}()
	if services.Database == nil {
		return errors.New("godjango orgs: setorgowner needs the database service of the project")
	}
	db, closeDatabase, err := services.Database(ctx)
	if err != nil {
		return err
	}
	if closeDatabase != nil {
		defer func() { result = errors.Join(result, closeDatabase()) }()
	}
	return setOwner(ctx, db, args[0], args[1], streams)
}

func setOwner(ctx context.Context, db *database.DB, slug, username string, streams management.Streams) error {
	store := NewStore(db)
	organization, err := store.OrganizationBySlug(ctx, slug)
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("godjango orgs: no organization has the slug %q", slug)
	}
	if err != nil {
		return err
	}
	// As sign-in reads it.
	user, err := auth.NewBunStore(db).UserByUsername(ctx, auth.NormalizeUsername(username))
	if errors.Is(err, auth.ErrUserNotFound) {
		return fmt.Errorf("godjango orgs: no user has the username %q", username)
	}
	if err != nil {
		return err
	}
	if err := store.SetOwner(ctx, organization.ID, user.ID); err != nil {
		return err
	}
	_, err = fmt.Fprintf(streams.Out, "%s is an owner of %s.\n", user.Username, organization.Slug)
	return err
}

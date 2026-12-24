package orgs

import (
	"context"

	"github.com/uptrace/bun"
)

// RenameOrganization changes an organization's name. The slug never changes.
// Clean the name with CleanName first. It returns ErrNotFound when the
// organization no longer exists, whatever the database's default isolation is:
// the update runs in RunInTx (READ COMMITTED on PostgreSQL, S3f), where an
// update that waited for a row lock and finds the row deleted matches nothing,
// instead of failing with a serialization error.
func (store *Store) RenameOrganization(ctx context.Context, organizationID, name string) error {
	organizationID, ok := canonicalID(organizationID)
	if !ok {
		return ErrNotFound
	}
	return store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		result, err := tx.NewRaw(
			"UPDATE orgs_organizations SET name = ? WHERE id = ?", name, organizationID,
		).Exec(ctx)
		if err != nil {
			return err
		}
		return requireRow(result)
	})
}

// DeleteOrganization deletes a non-personal organization. Its memberships and
// invitations go with it (cascade). A personal organization answers
// ErrPersonalDelete whatever the caller's role, and an organization that is
// already gone answers ErrNotFound.
func (store *Store) DeleteOrganization(ctx context.Context, organizationID string) error {
	organizationID, ok := canonicalID(organizationID)
	if !ok {
		return ErrNotFound
	}
	return store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		result, err := tx.NewRaw(
			"DELETE FROM orgs_organizations WHERE id = ? AND personal_user_id IS NULL", organizationID,
		).Exec(ctx)
		if err != nil {
			return err
		}
		if requireRow(result) == nil {
			return nil
		}
		found, err := organizationWhere(ctx, tx, "id = ?", organizationID)
		if err != nil {
			return err
		}
		if found.IsPersonal() {
			return ErrPersonalDelete
		}
		return ErrNotFound
	})
}

type rowsAffected interface{ RowsAffected() (int64, error) }

// requireRow turns an update or delete that touched no row into ErrNotFound.
func requireRow(result rowsAffected) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

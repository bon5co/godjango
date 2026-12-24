package orgs

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"modernc.org/sqlite"
)

// lastOwnerMark names the refusal of the database to delete the user who is the
// last active owner of an organization: PostgreSQL gives it as the constraint,
// with the code restrict_violation, and SQLite at the start of the message.
const lastOwnerMark = "orgs_last_owner"

// IsLastOwner reports whether err says that an organization would be left
// without an active owner: ErrLastOwner of a member change, or the database
// refusing to delete a user. Deleting a user is refused while an organization
// other than the user's personal one has no other active owner; SetOwner (or
// the setorgowner command) names one.
func IsLastOwner(err error) bool {
	if errors.Is(err, ErrLastOwner) {
		return true
	}
	var postgres *pgconn.PgError
	if errors.As(err, &postgres) {
		return postgres.Code == "23001" && postgres.ConstraintName == lastOwnerMark
	}
	var lite *sqlite.Error
	if errors.As(err, &lite) {
		// The driver puts the name of the result code before the message.
		return strings.HasPrefix(strings.TrimPrefix(lite.Error(), "constraint failed: "), lastOwnerMark)
	}
	return false
}

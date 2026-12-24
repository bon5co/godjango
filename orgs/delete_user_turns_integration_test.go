//go:build integration

// Every write of the store that refers to a user takes that user's row before
// anything else, as a delete of the user does, so the two take turns in
// whichever order they arrive. PostgreSQL only: SQLite has one writer at a time.

package orgs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/orgs"
)

// turnCast is what one case works with: olga and bob own acme, carol is an
// admin of it and dave has nothing to do with it yet.
type turnCast struct {
	env                    keepOwners
	olga, bob, carol, dave *auth.User
	acme                   *orgs.Organization
}

type turnWrite struct {
	name string
	// lock is a fragment of the query after which the write holds its locks.
	lock string
	// prepare returns the user the write refers to and the write.
	prepare func(t *testing.T, cast turnCast) (*auth.User, func(context.Context) error)
	// deletion is what deleting that user answers once the write went first:
	// nil, or the refusal of the last owner.
	deletion error
}

// turnAcceptOwn has carol invite herself and accept, so that one invitation
// names her twice. Deleting her then clears both names, and PostgreSQL checks
// the invitation's organization again, which needs that row.
func turnAcceptOwn(t *testing.T, cast turnCast) {
	t.Helper()
	ctx := context.Background()
	_, token, err := cast.env.store.CreateInvitation(ctx, orgs.NewInvitation{
		OrganizationID: cast.acme.ID, Email: "carol@example.com", Role: orgs.RoleMember,
		InvitedByID: cast.carol.ID, Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cast.env.store.AcceptInvitation(ctx, token, cast.carol.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func turnWrites() []turnWrite {
	return []turnWrite{
		{name: "CreateInvitation by the inviter", lock: "FOR NO KEY UPDATE",
			prepare: func(_ *testing.T, cast turnCast) (*auth.User, func(context.Context) error) {
				return cast.carol, func(ctx context.Context) error {
					_, _, err := cast.env.store.CreateInvitation(ctx, orgs.NewInvitation{
						OrganizationID: cast.acme.ID, Email: "new@example.com", Role: orgs.RoleMember,
						InvitedByID: cast.carol.ID, Now: time.Now(),
					})
					return err
				}
			}},
		{name: "AcceptInvitation", lock: "FOR SHARE",
			prepare: func(t *testing.T, cast turnCast) (*auth.User, func(context.Context) error) {
				_, token, err := cast.env.store.CreateInvitation(context.Background(), orgs.NewInvitation{
					OrganizationID: cast.acme.ID, Email: "dave@example.com", Role: orgs.RoleOwner,
					InvitedByID: cast.olga.ID, Now: time.Now(),
				})
				if err != nil {
					t.Fatal(err)
				}
				return cast.dave, func(ctx context.Context) error {
					_, err := cast.env.store.AcceptInvitation(ctx, token, cast.dave.ID, time.Now())
					return err
				}
			}},
		{name: "AddMembership", lock: "auth_users",
			prepare: func(_ *testing.T, cast turnCast) (*auth.User, func(context.Context) error) {
				return cast.dave, func(ctx context.Context) error {
					return cast.env.store.AddMembership(ctx, cast.acme.ID, cast.dave.ID, orgs.RoleOwner)
				}
			}},
		{name: "CreateOrganization", lock: "auth_users", deletion: orgs.ErrLastOwner,
			prepare: func(_ *testing.T, cast turnCast) (*auth.User, func(context.Context) error) {
				return cast.dave, func(ctx context.Context) error {
					_, err := cast.env.store.CreateOrganization(ctx, orgs.NewOrganization{
						Name: "Bookshelf", Slug: "bookshelf", OwnerID: cast.dave.ID,
					})
					return err
				}
			}},
		{name: "SetOwner of somebody new", lock: "FOR UPDATE",
			prepare: func(_ *testing.T, cast turnCast) (*auth.User, func(context.Context) error) {
				return cast.dave, func(ctx context.Context) error {
					return cast.env.store.SetOwner(ctx, cast.acme.ID, cast.dave.ID)
				}
			}},
		{name: "SetOwner of a member", lock: "FOR UPDATE",
			prepare: func(_ *testing.T, cast turnCast) (*auth.User, func(context.Context) error) {
				return cast.carol, func(ctx context.Context) error {
					return cast.env.store.SetOwner(ctx, cast.acme.ID, cast.carol.ID)
				}
			}},
		{name: "ChangeMemberRole of the target", lock: "FOR UPDATE",
			prepare: func(_ *testing.T, cast turnCast) (*auth.User, func(context.Context) error) {
				return cast.carol, func(ctx context.Context) error {
					return cast.env.store.ChangeMemberRole(ctx, cast.acme.ID, cast.olga.ID, cast.carol.ID, orgs.RoleOwner, nil)
				}
			}},
		{name: "ChangeMemberRole by the actor", lock: "FOR UPDATE",
			prepare: func(_ *testing.T, cast turnCast) (*auth.User, func(context.Context) error) {
				return cast.olga, func(ctx context.Context) error {
					return cast.env.store.ChangeMemberRole(ctx, cast.acme.ID, cast.olga.ID, cast.carol.ID, orgs.RoleMember, nil)
				}
			}},
		{name: "RemoveMember of the target", lock: "FOR UPDATE",
			prepare: func(t *testing.T, cast turnCast) (*auth.User, func(context.Context) error) {
				turnAcceptOwn(t, cast)
				return cast.carol, func(ctx context.Context) error {
					return cast.env.store.RemoveMember(ctx, cast.acme.ID, cast.olga.ID, cast.carol.ID, nil)
				}
			}},
		{name: "RemoveMember by the actor", lock: "FOR UPDATE",
			prepare: func(_ *testing.T, cast turnCast) (*auth.User, func(context.Context) error) {
				return cast.olga, func(ctx context.Context) error {
					return cast.env.store.RemoveMember(ctx, cast.acme.ID, cast.olga.ID, cast.carol.ID, nil)
				}
			}},
		{name: "LeaveOrganization", lock: "FOR UPDATE",
			prepare: func(t *testing.T, cast turnCast) (*auth.User, func(context.Context) error) {
				turnAcceptOwn(t, cast)
				return cast.carol, func(ctx context.Context) error {
					return cast.env.store.LeaveOrganization(ctx, cast.acme.ID, cast.carol.ID, nil)
				}
			}},
	}
}

func turnNewCast(t *testing.T) turnCast {
	t.Helper()
	env := keepPostgresOwners(t)
	cast := turnCast{env: env, olga: env.user("olga"), bob: env.user("bob"), carol: env.user("carol"), dave: env.user("dave")}
	cast.acme = env.organization("acme",
		keepMember{cast.olga, orgs.RoleOwner}, keepMember{cast.bob, orgs.RoleOwner}, keepMember{cast.carol, orgs.RoleAdmin})
	return cast
}

// turnAwaitLockWaits returns true once that many backends of the database wait
// on a lock, and false when done delivers first.
func turnAwaitLockWaits(t *testing.T, db *database.DB, done <-chan error, want int) (error, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			return err, false
		case <-tick.C:
		}
		var waiting int
		if err := db.Bun().NewRaw(
			"SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'",
		).Scan(ctx, &waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= want {
			return nil, true
		}
	}
}

func turnAfterwards(t *testing.T, cast turnCast, victim *auth.User, deleted bool) {
	t.Helper()
	if got := cast.env.count("SELECT count(*) FROM auth_users WHERE id = ?", victim.ID); got != map[bool]int{true: 0, false: 1}[deleted] {
		t.Errorf("%d rows of %s are left, deleted = %t", got, victim.Username, deleted)
	}
	if got := cast.env.count("SELECT count(*) FROM orgs_organizations o WHERE NOT EXISTS (" +
		"SELECT 1 FROM orgs_memberships m JOIN auth_users u ON u.id = m.user_id " +
		"WHERE m.organization_id = o.id AND m.role = 'owner' AND u.is_active)"); got != 0 {
		t.Errorf("%d organizations have no owner", got)
	}
}

func TestAStoreWriteThatCameFirstMakesTheDeleteOfItsUserWait(t *testing.T) {
	for _, write := range turnWrites() {
		t.Run(write.name, func(t *testing.T) {
			cast := turnNewCast(t)
			victim, run := write.prepare(t, cast)
			hook := &turnHoldAfter{fragment: write.lock, reached: make(chan struct{}), release: make(chan struct{})}
			cast.env.db.Bun().AddQueryHook(hook)

			written := make(chan error, 1)
			go func() { written <- run(context.Background()) }()
			select {
			case <-hook.reached:
			case err := <-written:
				t.Fatalf("the write ended with %v without a query holding %q", err, write.lock)
			}
			deleted := make(chan error, 1)
			go func() { deleted <- cast.env.delete(victim) }()
			if err, waiting := turnAwaitLockWaits(t, cast.env.db, deleted, 1); !waiting {
				close(hook.release)
				<-written
				t.Fatalf("the delete answered %v while the write was under way", err)
			}
			close(hook.release)

			writeErr, deleteErr := <-written, <-deleted
			if writeErr != nil {
				t.Errorf("the write = %v", writeErr)
			}
			switch {
			case write.deletion == nil && deleteErr != nil:
				t.Errorf("the delete = %v", deleteErr)
			case write.deletion != nil && !orgs.IsLastOwner(deleteErr):
				t.Errorf("the delete = %v, want it refused for the last owner", deleteErr)
			}
			turnAfterwards(t, cast, victim, write.deletion == nil)
		})
	}
}

func TestAStoreWriteThatCameSecondFindsItsDeletedUserGone(t *testing.T) {
	for _, write := range turnWrites() {
		t.Run(write.name, func(t *testing.T) {
			ctx := context.Background()
			cast := turnNewCast(t)
			victim, run := write.prepare(t, cast)
			// The trigger of an application holds the delete open after the
			// framework's own trigger, with every lock that one took.
			for _, statement := range []string{
				"CREATE FUNCTION zz_hold() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN PERFORM pg_advisory_xact_lock(4242); RETURN OLD; END'",
				"CREATE TRIGGER zz_hold BEFORE DELETE ON auth_users FOR EACH ROW EXECUTE FUNCTION zz_hold()",
			} {
				if _, err := cast.env.db.Bun().ExecContext(ctx, statement); err != nil {
					t.Fatal(err)
				}
			}
			holder, err := cast.env.db.Bun().BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = holder.Rollback() }()
			if _, err := holder.ExecContext(ctx, "SELECT pg_advisory_xact_lock(4242)"); err != nil {
				t.Fatal(err)
			}

			deleted := make(chan error, 1)
			go func() { deleted <- cast.env.delete(victim) }()
			if err, waiting := turnAwaitLockWaits(t, cast.env.db, deleted, 1); !waiting {
				t.Fatalf("the delete answered %v", err)
			}
			written := make(chan error, 1)
			go func() { written <- run(ctx) }()
			if err, waiting := turnAwaitLockWaits(t, cast.env.db, written, 2); !waiting {
				_ = holder.Rollback()
				<-deleted
				t.Fatalf("the write answered %v while its user was being deleted", err)
			}
			if err := holder.Rollback(); err != nil {
				t.Fatal(err)
			}

			deleteErr, writeErr := <-deleted, <-written
			if deleteErr != nil {
				t.Errorf("the delete = %v", deleteErr)
			}
			if !errors.Is(writeErr, orgs.ErrNotFound) {
				t.Errorf("the write = %v, want ErrNotFound", writeErr)
			}
			turnAfterwards(t, cast, victim, true)
		})
	}
}

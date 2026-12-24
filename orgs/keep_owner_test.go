package orgs_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/orgs"
	"github.com/jackc/pgx/v5/pgconn"
)

// keepOwners is a database with a store and the helpers the owner tests share.
type keepOwners struct {
	t     *testing.T
	db    *database.DB
	store *orgs.Store
	users *auth.Manager
}

func keepNewOwners(t *testing.T, db *database.DB) keepOwners {
	return keepOwners{
		t: t, db: db, store: orgs.NewStore(db),
		users: auth.NewManager(
			auth.NewBunStore(db, auth.WithUserCreatedHook(orgs.PersonalOrganizationHook())),
			auth.NewPasswordHasher(),
		),
	}
}

func keepEachOwners(t *testing.T, run func(t *testing.T, env keepOwners)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { run(t, keepNewOwners(t, testdb.SQLite(t, auth.App, orgs.App))) })
	if keepPostgres() {
		t.Run("postgres", func(t *testing.T) { run(t, keepNewOwners(t, testdb.Postgres(t, auth.App, orgs.App))) })
	}
}

func (env keepOwners) user(name string) *auth.User {
	env.t.Helper()
	user, err := env.users.CreateUser(context.Background(), auth.CreateUserOptions{Username: name, Email: name + "@example.com"})
	if err != nil {
		env.t.Fatal(err)
	}
	return user
}

// organization creates one with these members, the first of them its creator.
func (env keepOwners) organization(slug string, members ...keepMember) *orgs.Organization {
	env.t.Helper()
	ctx := context.Background()
	created, err := env.store.CreateOrganization(ctx, orgs.NewOrganization{Name: slug, Slug: slug, OwnerID: members[0].user.ID})
	if err != nil {
		env.t.Fatal(err)
	}
	for _, member := range members[1:] {
		if err := env.store.AddMembership(ctx, created.ID, member.user.ID, member.role); err != nil {
			env.t.Fatal(err)
		}
	}
	return created
}

type keepMember struct {
	user *auth.User
	role orgs.Role
}

func (env keepOwners) deactivate(users ...*auth.User) {
	env.t.Helper()
	for _, user := range users {
		if _, err := env.db.Bun().NewRaw("UPDATE auth_users SET is_active = ? WHERE id = ?", false, user.ID).
			Exec(context.Background()); err != nil {
			env.t.Fatal(err)
		}
	}
}

func (env keepOwners) delete(users ...*auth.User) error {
	ids := make([]any, len(users))
	for index, user := range users {
		ids[index] = user.ID
	}
	_, err := env.db.Bun().NewRaw(
		"DELETE FROM auth_users WHERE id IN (?"+strings.Repeat(", ?", len(users)-1)+")", ids...,
	).Exec(context.Background())
	return err
}

func (env keepOwners) count(query string, args ...any) int {
	env.t.Helper()
	var count int
	if err := env.db.Bun().NewRaw(query, args...).Scan(context.Background(), &count); err != nil {
		env.t.Fatal(err)
	}
	return count
}

func (env keepOwners) activeOwners(organization *orgs.Organization) int {
	env.t.Helper()
	return env.count("SELECT count(*) FROM orgs_memberships m JOIN auth_users u ON u.id = m.user_id "+
		"WHERE m.organization_id = ? AND m.role = 'owner' AND u.is_active", organization.ID)
}

func (env keepOwners) role(organization *orgs.Organization, user *auth.User) string {
	env.t.Helper()
	membership, err := env.store.Membership(context.Background(), organization.ID, user.ID)
	if errors.Is(err, orgs.ErrNotFound) {
		return ""
	}
	if err != nil {
		env.t.Fatal(err)
	}
	return string(membership.Role)
}

func TestDeletingAUserIsRefusedOnlyWhenAnOrganizationWouldLoseItsLastActiveOwner(t *testing.T) {
	for name, test := range map[string]struct {
		// prepare returns the users to delete and whether that is refused.
		prepare func(env keepOwners) (users []*auth.User, refused bool)
	}{
		"the only owner": {func(env keepOwners) ([]*auth.User, bool) {
			olga, bob := env.user("olga"), env.user("bob")
			env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleAdmin})
			return []*auth.User{olga}, true
		}},
		"the only owner and only member": {func(env keepOwners) ([]*auth.User, bool) {
			olga := env.user("olga")
			env.organization("acme", keepMember{olga, orgs.RoleOwner})
			return []*auth.User{olga}, true
		}},
		"one of two active owners": {func(env keepOwners) ([]*auth.User, bool) {
			olga, bob := env.user("olga"), env.user("bob")
			env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleOwner})
			return []*auth.User{olga}, false
		}},
		"the only active owner": {func(env keepOwners) ([]*auth.User, bool) {
			olga, bob := env.user("olga"), env.user("bob")
			env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleOwner})
			env.deactivate(bob)
			return []*auth.User{olga}, true
		}},
		"the only owner, deactivated": {func(env keepOwners) ([]*auth.User, bool) {
			olga := env.user("olga")
			env.organization("acme", keepMember{olga, orgs.RoleOwner})
			env.deactivate(olga)
			return []*auth.User{olga}, true
		}},
		"a deactivated owner beside an active one": {func(env keepOwners) ([]*auth.User, bool) {
			olga, bob := env.user("olga"), env.user("bob")
			env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleOwner})
			env.deactivate(bob)
			return []*auth.User{bob}, false
		}},
		"an admin": {func(env keepOwners) ([]*auth.User, bool) {
			olga, bob := env.user("olga"), env.user("bob")
			env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleAdmin})
			return []*auth.User{bob}, false
		}},
		"a user with only a personal organization": {func(env keepOwners) ([]*auth.User, bool) {
			return []*auth.User{env.user("olga")}, false
		}},
		"a second owner of another's personal organization": {func(env keepOwners) ([]*auth.User, bool) {
			olga, bob := env.user("olga"), env.user("bob")
			keepShare(env, olga, bob)
			return []*auth.User{bob}, false
		}},
		"the only active owner of another's personal organization": {func(env keepOwners) ([]*auth.User, bool) {
			olga, bob := env.user("olga"), env.user("bob")
			keepShare(env, olga, bob)
			env.deactivate(olga)
			return []*auth.User{bob}, true
		}},
		"the personal user of a shared personal organization": {func(env keepOwners) ([]*auth.User, bool) {
			olga, bob := env.user("olga"), env.user("bob")
			keepShare(env, olga, bob)
			env.deactivate(bob)
			return []*auth.User{olga}, false
		}},
		"both owners of an organization at once": {func(env keepOwners) ([]*auth.User, bool) {
			olga, bob := env.user("olga"), env.user("bob")
			env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleOwner})
			return []*auth.User{olga, bob}, true
		}},
		// The organization goes with its personal user, so its other owner
		// does not have to stay for it.
		"a personal user and the co-owner at once": {func(env keepOwners) ([]*auth.User, bool) {
			olga, bob := env.user("olga"), env.user("bob")
			keepShare(env, olga, bob)
			return []*auth.User{olga, bob}, false
		}},
	} {
		t.Run(name, func(t *testing.T) {
			keepEachOwners(t, func(t *testing.T, env keepOwners) {
				users, refused := test.prepare(env)
				rows := "SELECT (SELECT count(*) FROM auth_users) * 10000 + (SELECT count(*) FROM orgs_organizations) * 100 + (SELECT count(*) FROM orgs_memberships)"
				before := env.count(rows)
				err := env.delete(users...)
				if !refused {
					if err != nil {
						t.Fatalf("delete = %v, want it done", err)
					}
					for _, user := range users {
						if got := env.count("SELECT count(*) FROM auth_users WHERE id = ?", user.ID); got != 0 {
							t.Errorf("%s is still there", user.Username)
						}
					}
					return
				}
				if !orgs.IsLastOwner(err) || !orgs.IsLastOwner(fmt.Errorf("delete user: %w", err)) ||
					!orgs.IsLastOwner(errors.Join(errors.New("other"), err)) {
					t.Fatalf("delete = %v, want a refusal IsLastOwner knows", err)
				}
				var postgres *pgconn.PgError
				if errors.As(err, &postgres) {
					if postgres.Code != "23001" || postgres.ConstraintName != "orgs_last_owner" {
						t.Errorf("code %q constraint %q", postgres.Code, postgres.ConstraintName)
					}
				} else if !strings.Contains(err.Error(), "orgs_last_owner") {
					t.Errorf("message %q", err)
				}
				if after := env.count(rows); after != before {
					t.Errorf("a refused delete changed the rows: %d, then %d", before, after)
				}
			})
		})
	}
}

// keepShare makes guest a second owner of the personal organization of host.
func keepShare(env keepOwners, host, guest *auth.User) *orgs.Organization {
	env.t.Helper()
	personal, err := env.store.PersonalOrganization(context.Background(), host.ID)
	if err != nil {
		env.t.Fatal(err)
	}
	if err := env.store.AddMembership(context.Background(), personal.ID, guest.ID, orgs.RoleOwner); err != nil {
		env.t.Fatal(err)
	}
	return personal
}

func TestIsLastOwnerTellsByTheMarksOfTheRefusal(t *testing.T) {
	refusal := &pgconn.PgError{Code: "23001", ConstraintName: "orgs_last_owner"}
	for name, test := range map[string]struct {
		err  error
		want bool
	}{
		"nil":                 {nil, false},
		"ErrLastOwner":        {orgs.ErrLastOwner, true},
		"wrapped":             {fmt.Errorf("leave: %w", orgs.ErrLastOwner), true},
		"ErrNotFound":         {orgs.ErrNotFound, false},
		"same words":          {errors.New("orgs_last_owner"), false},
		"the refusal":         {refusal, true},
		"wrapped refusal":     {fmt.Errorf("delete: %w", refusal), true},
		"another constraint":  {&pgconn.PgError{Code: "23001", ConstraintName: "books_author"}, false},
		"another code":        {&pgconn.PgError{Code: "23503", ConstraintName: "orgs_last_owner"}, false},
		"no constraint named": {&pgconn.PgError{Code: "23001", Message: "orgs_last_owner"}, false},
	} {
		if got := orgs.IsLastOwner(test.err); got != test.want {
			t.Errorf("%s: IsLastOwner = %v, want %v", name, got, test.want)
		}
	}
	keepEachOwners(t, func(t *testing.T, env keepOwners) {
		env.user("olga")
		_, err := env.db.Bun().ExecContext(context.Background(),
			"INSERT INTO auth_users (id, username, email, password_hash, date_joined) "+
				"SELECT id, username, email, password_hash, date_joined FROM auth_users")
		if err == nil || orgs.IsLastOwner(err) {
			t.Errorf("another constraint of the database: %v", err)
		}
	})
}

func TestMemberWritesCountActiveOwnersWhateverTheRulesSay(t *testing.T) {
	ctx := context.Background()
	// write performs one of the three writes on target, without any rule.
	writes := map[string]func(env keepOwners, organization string, actor, target string, decide func(orgs.MemberFacts) error) error{
		"demote": func(env keepOwners, organization, actor, target string, decide func(orgs.MemberFacts) error) error {
			return env.store.ChangeMemberRole(ctx, organization, actor, target, orgs.RoleAdmin, decide)
		},
		"remove": func(env keepOwners, organization, actor, target string, decide func(orgs.MemberFacts) error) error {
			return env.store.RemoveMember(ctx, organization, actor, target, decide)
		},
		"leave": func(env keepOwners, organization, _, target string, decide func(orgs.MemberFacts) error) error {
			return env.store.LeaveOrganization(ctx, organization, target, decide)
		},
	}
	for name, test := range map[string]struct {
		// ownerActive and otherActive describe the two owners; other false
		// makes the second member an admin instead.
		targetActive, secondOwner, secondActive bool
		owners                                  int
		refused                                 bool
	}{
		"sole owner":                             {true, false, true, 1, true},
		"beside an active owner":                 {true, true, true, 2, false},
		"beside a deactivated owner":             {true, true, false, 1, true},
		"deactivated beside an active owner":     {false, true, true, 2, false},
		"deactivated beside a deactivated owner": {false, true, false, 1, true},
		"deactivated sole owner":                 {false, false, true, 1, true},
	} {
		for write, run := range writes {
			for _, ruled := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/ruled=%v", name, write, ruled), func(t *testing.T) {
					keepEachOwners(t, func(t *testing.T, env keepOwners) {
						olga, bob := env.user("olga"), env.user("bob")
						role := orgs.RoleAdmin
						if test.secondOwner {
							role = orgs.RoleOwner
						}
						acme := env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, role})
						if !test.targetActive {
							env.deactivate(olga)
						}
						if !test.secondActive {
							env.deactivate(bob)
						}
						seen := -1
						var decide func(orgs.MemberFacts) error
						if ruled {
							decide = func(facts orgs.MemberFacts) error { seen = facts.Owners; return nil }
						}
						err := run(env, acme.ID, bob.ID, olga.ID, decide)
						if ruled && seen != test.owners {
							t.Errorf("MemberFacts.Owners = %d, want %d", seen, test.owners)
						}
						if test.refused {
							if !errors.Is(err, orgs.ErrLastOwner) || env.role(acme, olga) != "owner" {
								t.Errorf("err = %v, olga is %q; want ErrLastOwner and no change", err, env.role(acme, olga))
							}
							return
						}
						if err != nil || env.role(acme, olga) == "owner" {
							t.Errorf("err = %v, olga is %q; want the write done", err, env.role(acme, olga))
						}
					})
				})
			}
		}
	}
	// A write that keeps the ownership is not refused.
	keepEachOwners(t, func(t *testing.T, env keepOwners) {
		olga, bob := env.user("olga"), env.user("bob")
		acme := env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleMember})
		if err := env.store.ChangeMemberRole(ctx, acme.ID, olga.ID, olga.ID, orgs.RoleOwner, nil); err != nil {
			t.Errorf("the role the last owner has: %v", err)
		}
		if err := env.store.ChangeMemberRole(ctx, acme.ID, olga.ID, bob.ID, orgs.RoleAdmin, nil); err != nil {
			t.Errorf("another member's role: %v", err)
		}
		if err := env.store.RemoveMember(ctx, acme.ID, olga.ID, bob.ID, nil); err != nil {
			t.Errorf("removing another member: %v", err)
		}
		refusal := errors.New("no")
		if err := env.store.LeaveOrganization(ctx, acme.ID, olga.ID, func(orgs.MemberFacts) error { return refusal }); err != refusal {
			t.Errorf("err = %v, want the rule's own", err)
		}
		// Deactivating a user is never refused.
		env.deactivate(olga)
		if env.activeOwners(acme) != 0 {
			t.Error("olga is still active")
		}
	})
}

func TestSetOwnerMakesAnActiveUserAnOwner(t *testing.T) {
	ctx := context.Background()
	keepEachOwners(t, func(t *testing.T, env keepOwners) {
		olga, bob, carol, dave := env.user("olga"), env.user("bob"), env.user("carol"), env.user("dave")
		acme := env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleMember})
		env.deactivate(olga, dave)
		joined, err := env.store.Membership(ctx, acme.ID, bob.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, user := range []*auth.User{bob, carol, carol} {
			if err := env.store.SetOwner(ctx, acme.ID, user.ID); err != nil {
				t.Fatalf("SetOwner(%s) = %v", user.Username, err)
			}
			if got := env.role(acme, user); got != "owner" {
				t.Errorf("%s is %q", user.Username, got)
			}
		}
		after, err := env.store.Membership(ctx, acme.ID, bob.ID)
		if err != nil || !after.CreatedAt.Equal(joined.CreatedAt) {
			t.Errorf("a member made owner keeps the joining date: %v, then %v (%v)", joined.CreatedAt, after, err)
		}
		if err := env.store.SetOwner(ctx, acme.ID, dave.ID); err == nil || errors.Is(err, orgs.ErrNotFound) ||
			!strings.Contains(err.Error(), "deactivated") {
			t.Errorf("a deactivated user: %v", err)
		}
		if got := env.role(acme, dave); got != "" {
			t.Errorf("dave is %q", got)
		}
		missing := "00000000-0000-0000-0000-000000000000"
		for name, ids := range map[string][2]string{
			"organization":           {missing, bob.ID},
			"user":                   {acme.ID, missing},
			"malformed organization": {"42", bob.ID},
			"malformed user":         {acme.ID, "42"},
		} {
			if err := env.store.SetOwner(ctx, ids[0], ids[1]); !errors.Is(err, orgs.ErrNotFound) {
				t.Errorf("unknown %s: %v, want ErrNotFound", name, err)
			}
		}
	})
}

// keepAwaitLockWait returns when a backend of the database waits on a lock, or
// with false when done delivers first.
func keepAwaitLockWait(t *testing.T, db *database.DB, done <-chan error) (error, bool) {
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
		if waiting > 0 {
			return nil, true
		}
	}
}

// keepRefused fails unless err is the refusal of the last owner or, under an
// isolation that reads an old snapshot, a serialization failure.
func keepRefused(t *testing.T, level sql.IsolationLevel, err error) {
	t.Helper()
	var postgres *pgconn.PgError
	stale := level != sql.LevelReadCommitted && errors.As(err, &postgres) && postgres.Code == "40001"
	if !orgs.IsLastOwner(err) && !stale {
		t.Errorf("the second write = %v, want it refused", err)
	}
}

var keepLevels = []sql.IsolationLevel{sql.LevelReadCommitted, sql.LevelRepeatableRead, sql.LevelSerializable}

func keepPostgresOwners(t *testing.T) keepOwners {
	t.Helper()
	if !keepPostgres() {
		t.Skip("GODJANGO_TEST_DATABASE_URL is not set")
	}
	return keepNewOwners(t, testdb.Postgres(t, auth.App, orgs.App))
}

func TestDeletingTheLastTwoOwnersAtOnceKeepsOne(t *testing.T) {
	ctx := context.Background()
	for _, level := range keepLevels {
		t.Run(level.String(), func(t *testing.T) {
			env := keepPostgresOwners(t)
			olga, bob := env.user("olga"), env.user("bob")
			acme := env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleOwner})
			options := &sql.TxOptions{Isolation: level}
			first, err := env.db.Bun().BeginTx(ctx, options)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = first.Rollback() }()
			second, err := env.db.Bun().BeginTx(ctx, options)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = second.Rollback() }()
			if _, err := first.NewRaw("DELETE FROM auth_users WHERE id = ?", olga.ID).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := second.NewRaw("DELETE FROM auth_users WHERE id = ?", bob.ID).Exec(ctx)
				done <- err
			}()
			if err, waiting := keepAwaitLockWait(t, env.db, done); !waiting {
				t.Fatalf("the second delete answered %v while the first was open", err)
			}
			if err := first.Commit(); err != nil {
				t.Fatal(err)
			}
			keepRefused(t, level, <-done)
			if got := env.activeOwners(acme); got != 1 {
				t.Errorf("active owners = %d, want 1", got)
			}
		})
		// The snapshot of the second transaction is older than the first
		// delete, and nothing makes it wait.
		t.Run(level.String()+" after the first commit", func(t *testing.T) {
			env := keepPostgresOwners(t)
			olga, bob := env.user("olga"), env.user("bob")
			acme := env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleOwner})
			second, err := env.db.Bun().BeginTx(ctx, &sql.TxOptions{Isolation: level})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = second.Rollback() }()
			var users int
			if err := second.NewRaw("SELECT count(*) FROM auth_users").Scan(ctx, &users); err != nil {
				t.Fatal(err)
			}
			if err := env.delete(olga); err != nil {
				t.Fatal(err)
			}
			_, err = second.NewRaw("DELETE FROM auth_users WHERE id = ?", bob.ID).Exec(ctx)
			keepRefused(t, level, err)
			if got := env.activeOwners(acme); got != 1 {
				t.Errorf("active owners = %d, want 1", got)
			}
		})
	}
}

func TestADeletionRacingADemotionKeepsAnOwner(t *testing.T) {
	ctx := context.Background()
	for _, level := range keepLevels {
		t.Run("demotion first, "+level.String(), func(t *testing.T) {
			env := keepPostgresOwners(t)
			olga, bob := env.user("olga"), env.user("bob")
			acme := env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleOwner})
			locked, release := make(chan struct{}), make(chan struct{})
			demoted := make(chan error, 1)
			go func() {
				demoted <- env.store.ChangeMemberRole(ctx, acme.ID, olga.ID, bob.ID, orgs.RoleAdmin,
					func(orgs.MemberFacts) error {
						close(locked)
						<-release
						return nil
					})
			}()
			<-locked
			deleter, err := env.db.Bun().BeginTx(ctx, &sql.TxOptions{Isolation: level})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = deleter.Rollback() }()
			done := make(chan error, 1)
			go func() {
				_, err := deleter.NewRaw("DELETE FROM auth_users WHERE id = ?", olga.ID).Exec(ctx)
				done <- err
			}()
			if err, waiting := keepAwaitLockWait(t, env.db, done); !waiting {
				close(release)
				t.Fatalf("the delete answered %v while the demotion was open", err)
			}
			close(release)
			if err := <-demoted; err != nil {
				t.Fatal(err)
			}
			keepRefused(t, level, <-done)
			if got := env.activeOwners(acme); got != 1 {
				t.Errorf("active owners = %d, want 1", got)
			}
		})
	}
	t.Run("deletion first", func(t *testing.T) {
		env := keepPostgresOwners(t)
		olga, bob := env.user("olga"), env.user("bob")
		acme := env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleOwner})
		deleter, err := env.db.Bun().BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = deleter.Rollback() }()
		if _, err := deleter.NewRaw("DELETE FROM auth_users WHERE id = ?", olga.ID).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			done <- env.store.ChangeMemberRole(ctx, acme.ID, bob.ID, bob.ID, orgs.RoleAdmin, nil)
		}()
		if err, waiting := keepAwaitLockWait(t, env.db, done); !waiting {
			t.Fatalf("the demotion answered %v while the delete was open", err)
		}
		if err := deleter.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, orgs.ErrLastOwner) {
			t.Errorf("the demotion = %v, want ErrLastOwner", err)
		}
		if got := env.activeOwners(acme); got != 1 {
			t.Errorf("active owners = %d, want 1", got)
		}
	})
}

func TestTwoDeletesReleasedTogetherKeepAnOwner(t *testing.T) {
	keepEachOwners(t, func(t *testing.T, env keepOwners) {
		for round := range 10 {
			first, second := env.user(fmt.Sprintf("a%d", round)), env.user(fmt.Sprintf("b%d", round))
			organization := env.organization(fmt.Sprintf("round-%d", round),
				keepMember{first, orgs.RoleOwner}, keepMember{second, orgs.RoleOwner})
			start, results := make(chan struct{}), make(chan error, 2)
			for _, user := range []*auth.User{first, second} {
				go func() {
					<-start
					results <- env.delete(user)
				}()
			}
			close(start)
			one, other := <-results, <-results
			if (one == nil) == (other == nil) || (one != nil && !orgs.IsLastOwner(one)) ||
				(other != nil && !orgs.IsLastOwner(other)) {
				t.Fatalf("round %d: %v and %v, want one done and one refused", round, one, other)
			}
			if got := env.activeOwners(organization); got != 1 {
				t.Fatalf("round %d: active owners = %d", round, got)
			}
		}
	})
}

// keepFirstOrgs is the organizations app with its first migration alone, as a
// database set up before the others has it.
type keepFirstOrgs struct{}

func (keepFirstOrgs) Name() string { return "orgs" }

func (keepFirstOrgs) MigrationFS() fs.FS {
	files := fstest.MapFS{}
	all := orgs.App.MigrationFS()
	names, err := fs.Glob(all, "20261220120000_*.sql")
	if err != nil {
		panic(err)
	}
	for _, name := range names {
		content, err := fs.ReadFile(all, name)
		if err != nil {
			panic(err)
		}
		files[name] = &fstest.MapFile{Data: content}
	}
	return files
}

func TestTheOwnerMigrationAppliesToAnExistingDatabaseAndRollsBack(t *testing.T) {
	ctx := context.Background()
	databases := map[string]func(t *testing.T) *database.DB{
		"sqlite": func(t *testing.T) *database.DB { return testdb.SQLite(t, auth.App, keepFirstOrgs{}) },
	}
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" {
		databases["postgres"] = func(t *testing.T) *database.DB { return testdb.Postgres(t, auth.App, keepFirstOrgs{}) }
	}
	for name, open := range databases {
		t.Run(name, func(t *testing.T) {
			env := keepNewOwners(t, open(t))
			olga, bob := env.user("olga"), env.user("bob")
			acme := env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleAdmin})

			runner := testdb.Runner(t, env.db, auth.App, orgs.App)
			applied, err := runner.Apply(ctx)
			if err != nil || strings.Join(applied, ",") != "20261223120000_orgs_keep_an_owner" {
				t.Fatalf("applied %v, %v", applied, err)
			}
			if err := env.delete(olga); !orgs.IsLastOwner(err) {
				t.Fatalf("delete of the last owner = %v", err)
			}
			rolledBack, err := runner.Rollback(ctx, migrations.ConfirmRollback)
			if err != nil || strings.Join(rolledBack, ",") != "20261223120000_orgs_keep_an_owner" {
				t.Fatalf("rolled back %v, %v", rolledBack, err)
			}
			if err := env.delete(olga); err != nil {
				t.Fatalf("delete after the rollback = %v", err)
			}
			if got := env.role(acme, bob); got != "admin" {
				t.Errorf("bob is %q", got)
			}
		})
	}
}

//go:build integration

package orgs_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bon5co/godjango/orgs"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/uptrace/bun"
)

// turnHoldAfter stops the first query of the store that carries fragment,
// after it ran, until release is closed.
type turnHoldAfter struct {
	fragment         string
	reached, release chan struct{}
	done             atomic.Bool
}

func (hook *turnHoldAfter) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (hook *turnHoldAfter) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	if strings.Contains(event.Query, hook.fragment) && hook.done.CompareAndSwap(false, true) {
		close(hook.reached)
		<-hook.release
	}
}

func turnDeadlocked(err error) bool {
	var postgres *pgconn.PgError
	return errors.As(err, &postgres) && postgres.Code == "40P01"
}

// An owner is deleted while a request of theirs creates an invitation. One of
// the two may find the other done first; neither may be aborted as the victim
// of a deadlock.
func TestDeletingAnOwnerWhoIsInvitingDoesNotDeadlock(t *testing.T) {
	ctx := context.Background()
	env := keepPostgresOwners(t)
	olga, bob := env.user("olga"), env.user("bob")
	acme := env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{bob, orgs.RoleOwner})

	hook := &turnHoldAfter{fragment: "FOR NO KEY UPDATE", reached: make(chan struct{}), release: make(chan struct{})}
	env.db.Bun().AddQueryHook(hook)
	invited := make(chan error, 1)
	go func() {
		_, _, err := env.store.CreateInvitation(ctx, orgs.NewInvitation{
			OrganizationID: acme.ID, Email: "new@example.com", Role: orgs.RoleMember,
			InvitedByID: olga.ID, Now: time.Now(),
		})
		invited <- err
	}()
	<-hook.reached
	deleted := make(chan error, 1)
	go func() { deleted <- env.delete(olga) }()
	if err, waiting := keepAwaitLockWait(t, env.db, deleted); !waiting {
		close(hook.release)
		t.Fatalf("the delete answered %v while the invitation was being written", err)
	}
	close(hook.release)
	inviteErr, deleteErr := <-invited, <-deleted
	if turnDeadlocked(inviteErr) || turnDeadlocked(deleteErr) {
		t.Errorf("deadlock: CreateInvitation = %v, delete of the user = %v", inviteErr, deleteErr)
	}
}

// An organization keeps an owner. A plain member is being deleted while the
// owner hands the organization to them and leaves. The app's own trigger only
// holds the delete open between the framework's check and the row's removal.
func TestOwnershipHandedToAUserBeingDeletedKeepsAnOwner(t *testing.T) {
	ctx := context.Background()
	env := keepPostgresOwners(t)
	olga, carol := env.user("olga"), env.user("carol")
	acme := env.organization("acme", keepMember{olga, orgs.RoleOwner}, keepMember{carol, orgs.RoleMember})
	for _, statement := range []string{
		"CREATE FUNCTION zz_hold() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN PERFORM pg_advisory_xact_lock(4242); RETURN OLD; END'",
		"CREATE TRIGGER zz_hold BEFORE DELETE ON auth_users FOR EACH ROW EXECUTE FUNCTION zz_hold()",
	} {
		if _, err := env.db.Bun().ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	holder, err := env.db.Bun().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	if _, err := holder.ExecContext(ctx, "SELECT pg_advisory_xact_lock(4242)"); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- env.delete(carol) }()
	if err, waiting := keepAwaitLockWait(t, env.db, deleted); !waiting {
		t.Fatalf("the delete answered %v", err)
	}
	bounded, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	promoted := env.store.ChangeMemberRole(bounded, acme.ID, olga.ID, carol.ID, orgs.RoleOwner, nil)
	left := env.store.LeaveOrganization(bounded, acme.ID, olga.ID, nil)
	if err := holder.Rollback(); err != nil {
		t.Fatal(err)
	}
	deleteErr := <-deleted
	if got := env.activeOwners(acme); got == 0 {
		t.Errorf("acme has no owner: promote = %v, leave = %v, delete = %v", promoted, left, deleteErr)
	}
}

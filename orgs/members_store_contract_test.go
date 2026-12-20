package orgs_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
	"github.com/google/uuid"
)

// The locked store methods behind the members routes (Store.ChangeMemberRole,
// RemoveMember, LeaveOrganization), on SQLite here and on PostgreSQL in the
// integration-tagged file.

func TestMembersStoreOnSQLite(t *testing.T) { runMembersStoreContract(t) }

var errMembersSentinel = errors.New("members test: refused")

func runMembersStoreContract(t *testing.T, base ...orgstest.Option) {
	t.Run("the decision gets the facts read under the lock, and a refusal writes nothing", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		alice := fixture.user("alice")
		personal := fixture.env.PersonalOrganization(alice)
		fixture.env.AddMember(personal, fixture.user("bert"), orgs.RoleAdmin)
		fixture.env.AddMember(personal, fixture.user("carl"), orgs.RoleOwner)
		bert := fixture.user("bert")
		store := fixture.env.Store
		ctx := context.Background()

		var seen orgs.MemberFacts
		capture := func(facts orgs.MemberFacts) error { seen = facts; return errMembersSentinel }

		err := store.ChangeMemberRole(ctx, personal.ID, alice.ID, bert.ID, orgs.RoleMember, capture)
		if !errors.Is(err, errMembersSentinel) {
			t.Fatalf("err = %v, want the decision's own error unchanged", err)
		}
		if seen.Organization.ID != personal.ID || !seen.Organization.IsPersonal() {
			t.Errorf("organization = %+v", seen.Organization)
		}
		if seen.Actor.UserID != alice.ID || seen.Actor.Role != orgs.RoleOwner ||
			seen.Target.UserID != bert.ID || seen.Target.Role != orgs.RoleAdmin || seen.Owners != 2 {
			t.Errorf("facts = actor %+v target %+v owners %d", seen.Actor, seen.Target, seen.Owners)
		}
		if seen.SelfAction() {
			t.Error("alice acting on bert is a self action")
		}
		if got := seen.ActorRule(); got != (orgs.RuleMember{Role: orgs.RoleOwner, PersonalOwner: true}) {
			t.Errorf("actor rule = %+v", got)
		}
		if got := seen.TargetRule(); got != (orgs.RuleMember{Role: orgs.RoleAdmin}) {
			t.Errorf("target rule = %+v", got)
		}
		fixture.wantRole(personal, bert, orgs.RoleAdmin)

		// Self actions, and ids in any case, are recognised as the same user.
		err = store.RemoveMember(ctx, personal.ID, alice.ID, strings.ToUpper(alice.ID), capture)
		if !errors.Is(err, errMembersSentinel) || !seen.SelfAction() || seen.Target.UserID != alice.ID {
			t.Errorf("upper-case self id: err %v, self %v, target %q", err, seen.SelfAction(), seen.Target.UserID)
		}
		err = store.LeaveOrganization(ctx, personal.ID, bert.ID, capture)
		if !errors.Is(err, errMembersSentinel) || !seen.SelfAction() || seen.Actor.UserID != bert.ID || seen.Target.UserID != bert.ID {
			t.Errorf("leave facts: err %v, actor %q target %q", err, seen.Actor.UserID, seen.Target.UserID)
		}
		if _, ok := fixture.role(personal, bert); !ok {
			t.Error("a refused leave removed the member")
		}
		if err := store.RemoveMember(ctx, personal.ID, alice.ID, bert.ID, capture); !errors.Is(err, errMembersSentinel) {
			t.Fatalf("err = %v", err)
		}
		if _, ok := fixture.role(personal, bert); !ok {
			t.Error("a refused removal removed the member")
		}

		// Without a decision, the write goes ahead.
		if err := store.ChangeMemberRole(ctx, personal.ID, alice.ID, bert.ID, orgs.RoleMember, nil); err != nil {
			t.Fatal(err)
		}
		fixture.wantRole(personal, bert, orgs.RoleMember)
		if err := store.ChangeMemberRole(ctx, personal.ID, alice.ID, bert.ID, orgs.RoleMember, nil); err != nil {
			t.Fatalf("the same role again: %v", err)
		}
		if err := store.RemoveMember(ctx, personal.ID, alice.ID, bert.ID, nil); err != nil {
			t.Fatal(err)
		}
		fixture.wantGone(personal, bert)
		if err := store.LeaveOrganization(ctx, personal.ID, fixture.user("carl").ID, nil); err != nil {
			t.Fatal(err)
		}
		fixture.wantGone(personal, fixture.user("carl"))
	})

	t.Run("an unreadable fact is ErrNotFound and never reaches the decision", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("mona", membersMemberRole))
		other := fixture.organization(membersAs("zed", membersOwnerRole))
		olga, mona, zed := fixture.user("olga"), fixture.user("mona"), fixture.user("zed")
		store := fixture.env.Store
		ctx := context.Background()
		decide := func(orgs.MemberFacts) error {
			t.Error("the decision ran with facts that could not be read")
			return nil
		}
		unknown := uuid.NewString()
		for name, ids := range map[string][3]string{
			"unknown organization":    {unknown, olga.ID, mona.ID},
			"organization not a uuid": {"acme", olga.ID, mona.ID},
			"unknown actor":           {organization.ID, unknown, mona.ID},
			"actor not a uuid":        {organization.ID, "olga", mona.ID},
			"actor of another":        {organization.ID, zed.ID, mona.ID},
			"unknown target":          {organization.ID, olga.ID, unknown},
			"target not a uuid":       {organization.ID, olga.ID, "x' OR '1'='1"},
			"empty target":            {organization.ID, olga.ID, ""},
			"target of another":       {organization.ID, olga.ID, zed.ID},
		} {
			if err := store.ChangeMemberRole(ctx, ids[0], ids[1], ids[2], orgs.RoleAdmin, decide); !errors.Is(err, orgs.ErrNotFound) {
				t.Errorf("ChangeMemberRole %s: %v, want ErrNotFound", name, err)
			}
			if err := store.RemoveMember(ctx, ids[0], ids[1], ids[2], decide); !errors.Is(err, orgs.ErrNotFound) {
				t.Errorf("RemoveMember %s: %v, want ErrNotFound", name, err)
			}
		}
		if err := store.LeaveOrganization(ctx, organization.ID, zed.ID, decide); !errors.Is(err, orgs.ErrNotFound) {
			t.Errorf("LeaveOrganization by a non-member: %v", err)
		}
		if err := store.LeaveOrganization(ctx, "nope", olga.ID, decide); !errors.Is(err, orgs.ErrNotFound) {
			t.Errorf("LeaveOrganization of a non-uuid organization: %v", err)
		}
		fixture.wantRole(organization, mona, orgs.RoleMember)
		fixture.wantRole(other, zed, orgs.RoleOwner)
	})

	t.Run("a role that is not a role is refused before anything is written", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("mona", membersMemberRole))
		for _, role := range []orgs.Role{"", "root", "OWNER"} {
			err := fixture.env.Store.ChangeMemberRole(context.Background(), organization.ID, fixture.user("olga").ID, fixture.user("mona").ID, role, nil)
			if err == nil || errors.Is(err, orgs.ErrNotFound) {
				t.Errorf("role %q: err = %v, want an invalid-role error", role, err)
			}
		}
		fixture.wantRole(organization, fixture.user("mona"), orgs.RoleMember)
	})

	// Each decision below takes 150ms before it answers. Without the
	// organization row lock both decisions of a pair would run inside that
	// window, both would see two owners, and both would pass: no owner left.
	// With it the second decision starts after the first has committed.
	t.Run("S3d two decisions on one organization never run at the same time", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		store := fixture.env.Store
		const delay = 150 * time.Millisecond
		slow := func(rule func(orgs.MemberFacts) error) func(orgs.MemberFacts) error {
			return func(facts orgs.MemberFacts) error {
				time.Sleep(delay)
				return rule(facts)
			}
		}
		type call func(organization orgs.Organization, olga, carl *orgstest.User) error
		run := func(t *testing.T, name string, first, second call, wantFirst, wantSecond error) {
			t.Helper()
			organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("carl", membersOwnerRole))
			olga, carl := fixture.user("olga"), fixture.user("carl")
			var errs [2]error
			var group sync.WaitGroup
			start := make(chan struct{})
			for index, current := range []call{first, second} {
				group.Add(1)
				go func() {
					defer group.Done()
					<-start
					errs[index] = current(organization, olga, carl)
				}()
			}
			close(start)
			group.Wait()
			// Which of the two goes first is up to the database; exactly one wins.
			winners := 0
			for _, err := range errs {
				if err == nil {
					winners++
				}
			}
			if winners != 1 {
				t.Errorf("%s: results %v, want exactly one winner", name, errs)
			}
			for _, err := range errs {
				if err != nil && !errors.Is(err, wantFirst) && !errors.Is(err, wantSecond) {
					t.Errorf("%s: loser's error %v, want %v or %v", name, err, wantFirst, wantSecond)
				}
			}
			if owners := fixture.owners(organization); owners != 1 {
				t.Errorf("%s: %d owners left, want exactly 1", name, owners)
			}
		}
		demote := func(actor, target func(a, b *orgstest.User) *orgstest.User) call {
			return func(organization orgs.Organization, olga, carl *orgstest.User) error {
				a, b := actor(olga, carl), target(olga, carl)
				return store.ChangeMemberRole(context.Background(), organization.ID, a.ID, b.ID, orgs.RoleAdmin,
					slow(func(facts orgs.MemberFacts) error {
						return orgs.CanChangeRole(facts.Actor.Role, facts.TargetRule(), orgs.RoleAdmin, facts.Owners)
					}))
			}
		}
		olgaUser := func(a, _ *orgstest.User) *orgstest.User { return a }
		carlUser := func(_, b *orgstest.User) *orgstest.User { return b }
		leave := func(who func(a, b *orgstest.User) *orgstest.User) call {
			return func(organization orgs.Organization, olga, carl *orgstest.User) error {
				return store.LeaveOrganization(context.Background(), organization.ID, who(olga, carl).ID,
					slow(func(facts orgs.MemberFacts) error { return orgs.CanLeave(facts.TargetRule(), facts.Owners) }))
			}
		}
		remove := func(actor, target func(a, b *orgstest.User) *orgstest.User) call {
			return func(organization orgs.Organization, olga, carl *orgstest.User) error {
				return store.RemoveMember(context.Background(), organization.ID, actor(olga, carl).ID, target(olga, carl).ID,
					slow(func(facts orgs.MemberFacts) error {
						return orgs.CanRemove(facts.Actor.Role, facts.SelfAction(), facts.TargetRule(), facts.Owners)
					}))
			}
		}
		run(t, "each owner demotes the other", demote(olgaUser, carlUser), demote(carlUser, olgaUser), orgs.ErrNotAllowed, orgs.ErrNotAllowed)
		run(t, "each owner demotes themselves", demote(olgaUser, olgaUser), demote(carlUser, carlUser), orgs.ErrLastOwner, orgs.ErrLastOwner)
		run(t, "both owners leave", leave(olgaUser), leave(carlUser), orgs.ErrLastOwner, orgs.ErrLastOwner)
		run(t, "each owner removes the other", remove(olgaUser, carlUser), remove(carlUser, olgaUser), orgs.ErrNotFound, orgs.ErrNotFound)
		run(t, "one owner demotes themselves, the other leaves", demote(olgaUser, olgaUser), leave(carlUser), orgs.ErrLastOwner, orgs.ErrLastOwner)
	})
}

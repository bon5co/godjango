package orgs_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/project"
	"github.com/uptrace/bun"
)

// The store, the personal-organization hook and the migration, run against
// SQLite here and against PostgreSQL in the integration-tagged file. Every
// rule below must hold on both dialects.

func TestOrgsOnSQLite(t *testing.T) {
	runOrgsContract(t, func(t *testing.T, apps ...project.App) *database.DB {
		return testdb.SQLite(t, apps...)
	})
}

type openDB func(t *testing.T, apps ...project.App) *database.DB

func runOrgsContract(t *testing.T, open openDB) {
	t.Run("S1 migration creates the three tables and rolls back alone", func(t *testing.T) { migrationContract(t, open) })
	t.Run("S2 a project without orgs has none of the tables", func(t *testing.T) {
		db := open(t, auth.App)
		for _, table := range []string{"orgs_organizations", "orgs_memberships", "orgs_invitations"} {
			if tableExists(t, db, table) {
				t.Errorf("%s exists without the orgs app", table)
			}
		}
	})
	t.Run("S10 personal organization hook", func(t *testing.T) { personalOrganizationContract(t, open) })
	t.Run("S10a failure leaves no user", func(t *testing.T) { personalFailureContract(t, open) })
	t.Run("S10b deleting a user cascades", func(t *testing.T) { cascadeContract(t, open) })
	t.Run("store queries and creation", func(t *testing.T) { storeContract(t, open) })
	t.Run("S5d Where scopes select update and delete", func(t *testing.T) { whereContract(t, open) })
}

func hookedStore(db *database.DB) *auth.BunStore {
	return auth.NewBunStore(db, auth.WithUserCreatedHook(orgs.PersonalOrganizationHook()))
}

func createUser(t *testing.T, store *auth.BunStore, username string) *auth.User {
	t.Helper()
	user, err := auth.NewManager(store, auth.NewPasswordHasher()).CreateUser(
		context.Background(),
		auth.CreateUserOptions{Username: username, Email: username + "@example.com"},
	)
	if err != nil {
		t.Fatalf("CreateUser(%s): %v", username, err)
	}
	return user
}

func tableExists(t *testing.T, db *database.DB, table string) bool {
	t.Helper()
	var count int
	query := "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?"
	if db.Dialect() == "postgres" {
		query = "SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = ?"
	}
	if err := db.Bun().NewRaw(query, table).Scan(context.Background(), &count); err != nil {
		t.Fatal(err)
	}
	return count > 0
}

func scalar(t *testing.T, db *database.DB, query string, args ...any) int {
	t.Helper()
	var value int
	if err := db.Bun().NewRaw(query, args...).Scan(context.Background(), &value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value
}

func migrationContract(t *testing.T, open openDB) {
	ctx := context.Background()
	tables := []string{"orgs_organizations", "orgs_memberships", "orgs_invitations"}
	authTables := []string{"auth_users", "auth_groups", "auth_permissions", "auth_sessions"}

	// Step one applies auth alone, step two applies orgs, so the rollback group
	// is exactly the orgs migration.
	db := open(t, auth.App)
	for _, table := range tables {
		if tableExists(t, db, table) {
			t.Fatalf("%s exists before the orgs migration", table)
		}
	}
	runner := testdb.Runner(t, db, auth.App, orgs.App)
	applied, err := runner.Apply(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 2 || applied[0] != "20261220120000_orgs" || applied[1] != "20261223120000_orgs_keep_an_owner" {
		t.Fatalf("applied %v, want [20261220120000_orgs 20261223120000_orgs_keep_an_owner]", applied)
	}
	for _, table := range append(append([]string{}, tables...), authTables...) {
		if !tableExists(t, db, table) {
			t.Errorf("%s is missing after migrate", table)
		}
	}
	statuses, err := runner.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var seen bool
	for _, status := range statuses {
		if status.Name == "20261220120000_orgs" {
			seen = true
			if !status.Applied {
				t.Errorf("status %+v is not applied", status)
			}
		}
	}
	if !seen {
		t.Errorf("migration status %+v does not list 20261220120000_orgs", statuses)
	}

	rolledBack, err := runner.Rollback(ctx, "rollback-last-group")
	if err != nil {
		t.Fatal(err)
	}
	if len(rolledBack) != 2 || rolledBack[0] != "20261220120000_orgs" || rolledBack[1] != "20261223120000_orgs_keep_an_owner" {
		t.Fatalf("rolled back %v", rolledBack)
	}
	for _, table := range tables {
		if tableExists(t, db, table) {
			t.Errorf("%s survived the rollback", table)
		}
	}
	for _, table := range authTables {
		if !tableExists(t, db, table) {
			t.Errorf("rollback dropped %s", table)
		}
	}
	// And it applies again cleanly.
	if _, err := runner.Apply(ctx); err != nil {
		t.Fatalf("re-apply after rollback: %v", err)
	}
}

func personalOrganizationContract(t *testing.T, open openDB) {
	// RULING(Handler 2026-12-20): every user always has a personal organization.
	ctx := context.Background()
	db := open(t, auth.App, orgs.App)
	store := orgs.NewStore(db)
	users := hookedStore(db)

	alice := createUser(t, users, "alice")
	organization, err := store.PersonalOrganization(ctx, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if organization.Name != "alice" || organization.Slug != "alice" ||
		organization.PersonalUserID == nil || *organization.PersonalUserID != alice.ID ||
		!organization.IsPersonal() || organization.ID == "" || organization.CreatedAt.IsZero() {
		t.Fatalf("personal organization = %+v", organization)
	}
	membership, err := store.Membership(ctx, organization.ID, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if membership.Role != orgs.RoleOwner || membership.CreatedAt.IsZero() {
		t.Fatalf("membership = %+v", membership)
	}
	if got := scalar(t, db, "SELECT count(*) FROM orgs_organizations"); got != 1 {
		t.Fatalf("organizations = %d, want exactly one per new user", got)
	}

	// The slug is derived per S4a, with the lowest free suffix.
	if _, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Bob", OwnerID: alice.ID}); err != nil {
		t.Fatal(err)
	}
	bob := createUser(t, users, "Bob")
	bobOrganization, err := store.PersonalOrganization(ctx, bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bobOrganization.Slug != "bob-2" || bobOrganization.Name != "Bob" {
		t.Fatalf("slug collision: %+v", bobOrganization)
	}
	dup := createUser(t, users, "BOB")
	dupOrganization, err := store.PersonalOrganization(ctx, dup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dupOrganization.Slug != "bob-3" {
		t.Fatalf("second collision slug = %q, want bob-3", dupOrganization.Slug)
	}
	cjk := createUser(t, users, "山田")
	cjkOrganization, err := store.PersonalOrganization(ctx, cjk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cjkOrganization.Slug != "org" || cjkOrganization.Name != "山田" {
		t.Fatalf("non-latin username: %+v", cjkOrganization)
	}
	cjk2 := createUser(t, users, "田中")
	cjk2Organization, err := store.PersonalOrganization(ctx, cjk2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cjk2Organization.Slug != "org-2" {
		t.Fatalf("second non-latin username slug = %q, want org-2", cjk2Organization.Slug)
	}

	// A username longer than an organization name may be keeps its first 100
	// characters as the name, and still gets a valid slug.
	long := createUser(t, users, strings.Repeat("x", 150))
	longOrganization, err := store.PersonalOrganization(ctx, long.ID)
	if err != nil {
		t.Fatal(err)
	}
	if longOrganization.Name != strings.Repeat("x", 100) || longOrganization.Slug != strings.Repeat("x", 50) {
		t.Fatalf("long username: name %d chars, slug %q", len(longOrganization.Name), longOrganization.Slug)
	}

	// Without the hook on the store, no organization is created.
	plain := createUser(t, auth.NewBunStore(db), "carol")
	if _, err := store.PersonalOrganization(ctx, plain.ID); !errors.Is(err, orgs.ErrNotFound) {
		t.Fatalf("a store without the hook created an organization: %v", err)
	}
}

func personalFailureContract(t *testing.T, open openDB) {
	ctx := context.Background()
	boom := errors.New("later hook refuses")

	// A hook after the personal one fails: the organization and membership it
	// created are rolled back with the user.
	db := open(t, auth.App, orgs.App)
	failing := auth.NewBunStore(db,
		auth.WithUserCreatedHook(orgs.PersonalOrganizationHook()),
		auth.WithUserCreatedHook(func(context.Context, bun.IDB, *auth.User) error { return boom }),
	)
	_, err := auth.NewManager(failing, auth.NewPasswordHasher()).CreateUser(ctx, auth.CreateUserOptions{Username: "dave"})
	if !errors.Is(err, boom) {
		t.Fatalf("CreateUser error = %v, want the later hook's error", err)
	}
	for _, table := range []string{"auth_users", "orgs_organizations", "orgs_memberships"} {
		if got := scalar(t, db, "SELECT count(*) FROM "+table); got != 0 {
			t.Errorf("%s has %d rows after a failed creation", table, got)
		}
	}

	// The database rejects the organization insert: the orgs migration is not
	// applied, so there is no table to insert into.
	withoutOrgs := open(t, auth.App)
	rejected := auth.NewBunStore(withoutOrgs, auth.WithUserCreatedHook(orgs.PersonalOrganizationHook()))
	if _, err := auth.NewManager(rejected, auth.NewPasswordHasher()).CreateUser(
		ctx, auth.CreateUserOptions{Username: "erin"},
	); err == nil {
		t.Fatal("CreateUser succeeded although the organization insert was rejected")
	}
	if got := scalar(t, withoutOrgs, "SELECT count(*) FROM auth_users"); got != 0 {
		t.Fatalf("users after a rejected organization insert = %d, want 0", got)
	}

	// The user table rejects a duplicate before any hook runs, and the first
	// user's organization is untouched.
	good := hookedStore(db)
	first := createUser(t, good, "frank")
	if _, err := auth.NewManager(good, auth.NewPasswordHasher()).CreateUser(
		ctx, auth.CreateUserOptions{Username: "frank"},
	); err == nil {
		t.Fatal("duplicate username accepted")
	}
	if got := scalar(t, db, "SELECT count(*) FROM orgs_organizations WHERE personal_user_id = ?", first.ID); got != 1 {
		t.Fatalf("frank's organizations = %d, want 1", got)
	}
	if got := scalar(t, db, "SELECT count(*) FROM orgs_organizations"); got != 1 {
		t.Fatalf("organizations = %d, want 1", got)
	}
}

func cascadeContract(t *testing.T, open openDB) {
	ctx := context.Background()
	db := open(t, auth.App, orgs.App)
	store := orgs.NewStore(db)
	users := hookedStore(db)
	alice := createUser(t, users, "alice")
	bob := createUser(t, users, "bob")
	shared, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Shared", OwnerID: bob.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddMembership(ctx, shared.ID, alice.ID, orgs.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Bun().NewRaw("DELETE FROM auth_users WHERE id = ?", alice.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, db, "SELECT count(*) FROM orgs_organizations WHERE personal_user_id = ?", alice.ID); got != 0 {
		t.Errorf("personal organization survived its user: %d", got)
	}
	if got := scalar(t, db, "SELECT count(*) FROM orgs_memberships WHERE user_id = ?", alice.ID); got != 0 {
		t.Errorf("memberships survived their user: %d", got)
	}
	if got := scalar(t, db, "SELECT count(*) FROM orgs_organizations WHERE id = ?", shared.ID); got != 1 {
		t.Errorf("another organization was deleted with the user")
	}
	if got := scalar(t, db, "SELECT count(*) FROM orgs_memberships WHERE organization_id = ?", shared.ID); got != 1 {
		t.Errorf("shared organization memberships = %d, want bob's only", got)
	}
}

func storeContract(t *testing.T, open openDB) {
	ctx := context.Background()
	db := open(t, auth.App, orgs.App)
	store := orgs.NewStore(db)
	users := hookedStore(db)
	alice := createUser(t, users, "alice")
	bob := createUser(t, users, "bob")

	// Creation: derived slug, explicit slug, taken, invalid.
	acme, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Acme Corp", OwnerID: alice.ID})
	if err != nil {
		t.Fatal(err)
	}
	if acme.Slug != "acme-corp" || acme.Name != "Acme Corp" || acme.PersonalUserID != nil || acme.IsPersonal() {
		t.Fatalf("created %+v", acme)
	}
	membership, err := store.Membership(ctx, acme.ID, alice.ID)
	if err != nil || membership.Role != orgs.RoleOwner {
		t.Fatalf("creator membership = %+v, %v", membership, err)
	}
	second, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Acme Corp", OwnerID: bob.ID})
	if err != nil || second.Slug != "acme-corp-2" {
		t.Fatalf("second derived slug = %+v, %v", second, err)
	}
	explicit, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Zeta", Slug: "zed", OwnerID: alice.ID})
	if err != nil || explicit.Slug != "zed" {
		t.Fatalf("explicit slug = %+v, %v", explicit, err)
	}
	if _, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Other", Slug: "zed", OwnerID: bob.ID}); !errors.Is(err, orgs.ErrSlugTaken) {
		t.Fatalf("taken slug error = %v, want ErrSlugTaken", err)
	}
	for _, slug := range []string{"Bad", "-bad", "bad-", "has space", strings.Repeat("a", 51)} {
		if _, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Other", Slug: slug, OwnerID: bob.ID}); !errors.Is(err, orgs.ErrInvalidSlug) {
			t.Fatalf("slug %q error = %v, want ErrInvalidSlug", slug, err)
		}
	}
	if got := scalar(t, db, "SELECT count(*) FROM orgs_organizations WHERE name = 'Other'"); got != 0 {
		t.Fatalf("a refused creation left %d organizations", got)
	}
	// A refused creation must not leave an ownerless organization either.
	if got := scalar(t, db, "SELECT count(*) FROM orgs_organizations o WHERE NOT EXISTS (SELECT 1 FROM orgs_memberships m WHERE m.organization_id = o.id)"); got != 0 {
		t.Fatalf("%d organizations have no members", got)
	}
	// A creation whose owner does not exist fails whole.
	if _, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Ghost", OwnerID: "00000000-0000-0000-0000-000000000000"}); err == nil {
		t.Fatal("organization created for a missing owner")
	}
	if got := scalar(t, db, "SELECT count(*) FROM orgs_organizations WHERE name = 'Ghost'"); got != 0 {
		t.Fatalf("ghost organizations = %d", got)
	}

	// Lookups.
	found, err := store.OrganizationBySlug(ctx, "acme-corp")
	if err != nil || found.ID != acme.ID || found.Name != "Acme Corp" {
		t.Fatalf("OrganizationBySlug = %+v, %v", found, err)
	}
	if _, err := store.OrganizationBySlug(ctx, "missing"); !errors.Is(err, orgs.ErrNotFound) {
		t.Fatalf("missing slug error = %v", err)
	}
	byID, err := store.OrganizationByID(ctx, acme.ID)
	if err != nil || byID.Slug != "acme-corp" {
		t.Fatalf("OrganizationByID = %+v, %v", byID, err)
	}
	if _, err := store.Membership(ctx, acme.ID, bob.ID); !errors.Is(err, orgs.ErrNotFound) {
		t.Fatalf("non-member error = %v", err)
	}
	taken, err := store.SlugTaken(ctx, "zed")
	if err != nil || !taken {
		t.Fatalf("SlugTaken(zed) = %v, %v", taken, err)
	}
	free, err := store.SlugTaken(ctx, "nope")
	if err != nil || free {
		t.Fatalf("SlugTaken(nope) = %v, %v", free, err)
	}

	// Memberships of a user: ordered by name then slug.
	if err := store.AddMembership(ctx, second.ID, alice.ID, orgs.RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMembership(ctx, second.ID, alice.ID, orgs.RoleAdmin); err == nil {
		t.Fatal("a second membership for the same user was accepted")
	}
	if err := store.AddMembership(ctx, second.ID, bob.ID, orgs.Role("guest")); err == nil {
		t.Fatal("an invalid role was accepted")
	}
	list, err := store.UserMemberships(ctx, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range list {
		got = append(got, fmt.Sprintf("%s/%s/%s", entry.Organization.Name, entry.Organization.Slug, entry.Role))
	}
	want := []string{"Acme Corp/acme-corp/owner", "Acme Corp/acme-corp-2/member", "Zeta/zed/owner", "alice/alice/owner"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("UserMemberships = %v, want %v", got, want)
	}
	for _, entry := range list {
		if entry.JoinedAt.IsZero() || entry.Organization.ID == "" || entry.Organization.CreatedAt.IsZero() {
			t.Fatalf("incomplete entry %+v", entry)
		}
	}
	if list[3].Organization.PersonalUserID == nil || *list[3].Organization.PersonalUserID != alice.ID {
		t.Fatalf("personal organization lost its owner in the list: %+v", list[3])
	}

	// Members: ordered by role then username, with usernames and emails.
	carol := createUser(t, users, "carol")
	dave := createUser(t, users, "dave")
	for _, add := range []struct {
		user *auth.User
		role orgs.Role
	}{{dave, orgs.RoleMember}, {carol, orgs.RoleMember}, {bob, orgs.RoleAdmin}} {
		if err := store.AddMembership(ctx, acme.ID, add.user.ID, add.role); err != nil {
			t.Fatal(err)
		}
	}
	members, err := store.Members(ctx, acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, member := range members {
		got = append(got, member.Username+"/"+string(member.Role)+"/"+member.Email)
	}
	want = []string{"alice/owner/alice@example.com", "bob/admin/bob@example.com", "carol/member/carol@example.com", "dave/member/dave@example.com"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Members = %v, want %v", got, want)
	}
	for _, member := range members {
		if member.UserID == "" || member.JoinedAt.IsZero() {
			t.Fatalf("incomplete member %+v", member)
		}
	}
	owners, err := store.CountOwners(ctx, acme.ID)
	if err != nil || owners != 1 {
		t.Fatalf("CountOwners = %d, %v", owners, err)
	}
	if err := store.AddMembership(ctx, acme.ID, alice.ID, orgs.RoleOwner); err == nil {
		// alice is already an owner; the failure is the point.
		t.Fatal("duplicate owner membership accepted")
	}
	if _, err := db.Bun().NewRaw("UPDATE orgs_memberships SET role = 'owner' WHERE organization_id = ? AND user_id = ?", acme.ID, bob.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	owners, _ = store.CountOwners(ctx, acme.ID)
	if owners != 2 {
		t.Fatalf("CountOwners after promotion = %d, want 2", owners)
	}
	// The role CHECK constraint rejects anything else.
	if _, err := db.Bun().NewRaw("UPDATE orgs_memberships SET role = 'root' WHERE organization_id = ?", acme.ID).Exec(ctx); err == nil {
		t.Fatal("the database accepted role 'root'")
	}
	// Tokens are unique by hash.
	insert := "INSERT INTO orgs_invitations (id, organization_id, email, role, token_hash, created_at, expires_at) VALUES (?, ?, 'a@example.com', 'member', 'h', ?, ?)"
	now := scalarTime()
	if _, err := db.Bun().NewRaw(insert, "00000000-0000-0000-0000-000000000001", acme.ID, now, now).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Bun().NewRaw(insert, "00000000-0000-0000-0000-000000000002", acme.ID, now, now).Exec(ctx); err == nil {
		t.Fatal("two invitations with the same token hash were accepted")
	}
	// Deleting an organization removes memberships and invitations.
	if _, err := db.Bun().NewRaw("DELETE FROM orgs_organizations WHERE id = ?", acme.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"orgs_memberships", "orgs_invitations"} {
		if got := scalar(t, db, "SELECT count(*) FROM "+table+" WHERE organization_id = ?", acme.ID); got != 0 {
			t.Errorf("%s kept %d rows of a deleted organization", table, got)
		}
	}
}

type scopedBook struct {
	bun.BaseModel  `bun:"table:orgs_test_books,alias:b"`
	ID             int64  `bun:"id,pk,autoincrement"`
	OrganizationID string `bun:"organization_id,notnull"`
	Title          string `bun:"title,notnull"`
}

func whereContract(t *testing.T, open openDB) {
	ctx := context.Background()
	db := open(t, auth.App, orgs.App)
	store := orgs.NewStore(db)
	owner := createUser(t, hookedStore(db), "alice")
	first, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "First", OwnerID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Second", OwnerID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	idColumn := "id integer PRIMARY KEY AUTOINCREMENT"
	if db.Dialect() == "postgres" {
		idColumn = "id bigserial PRIMARY KEY"
	}
	if _, err := db.Bun().ExecContext(ctx, "CREATE TABLE orgs_test_books ("+idColumn+", organization_id text NOT NULL, title text NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	for _, row := range []scopedBook{
		{OrganizationID: first.ID, Title: "one"}, {OrganizationID: first.ID, Title: "two"},
		{OrganizationID: second.ID, Title: "three"},
	} {
		row := row
		if _, err := db.Bun().NewInsert().Model(&row).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}

	var books []scopedBook
	if err := db.Bun().NewSelect().Model(&books).
		ApplyQueryBuilder(orgs.Where(*first)).
		OrderExpr("title").
		Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if len(books) != 2 || books[0].Title != "one" || books[1].Title != "two" {
		t.Fatalf("scoped select = %+v", books)
	}
	books = nil
	if err := db.Bun().NewSelect().Model(&books).ApplyQueryBuilder(orgs.Where(*second)).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 || books[0].Title != "three" {
		t.Fatalf("second organization's select = %+v", books)
	}
	// The scope composes with the query's own conditions instead of replacing them.
	books = nil
	if err := db.Bun().NewSelect().Model(&books).
		Where("title = ?", "three").
		ApplyQueryBuilder(orgs.Where(*first)).
		Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if len(books) != 0 {
		t.Fatalf("a row of another organization leaked through the scope: %+v", books)
	}

	result, err := db.Bun().NewUpdate().Model((*scopedBook)(nil)).
		Set("title = ?", "renamed").
		ApplyQueryBuilder(orgs.Where(*first)).
		Exec(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if affected, _ := result.RowsAffected(); affected != 2 {
		t.Fatalf("scoped update touched %d rows, want 2", affected)
	}
	if got := scalar(t, db, "SELECT count(*) FROM orgs_test_books WHERE title = 'three' AND organization_id = ?", second.ID); got != 1 {
		t.Fatalf("the second organization's row was updated")
	}

	result, err = db.Bun().NewDelete().Model((*scopedBook)(nil)).
		ApplyQueryBuilder(orgs.Where(*first)).
		Exec(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if affected, _ := result.RowsAffected(); affected != 2 {
		t.Fatalf("scoped delete removed %d rows, want 2", affected)
	}
	if got := scalar(t, db, "SELECT count(*) FROM orgs_test_books"); got != 1 {
		t.Fatalf("rows left = %d, want the second organization's one", got)
	}
}

// scalarTime is a timestamp both dialects accept as a bound parameter.
func scalarTime() time.Time { return time.Now().UTC() }

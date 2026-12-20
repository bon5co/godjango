package orgs_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

// Invitations (S22-S26): the invitations page, creating, revoking, and the
// public accept pages, over HTTP with the full middleware chain. SQLite here,
// PostgreSQL in the integration-tagged file; every rule holds on both.

func TestInvitationsOnSQLite(t *testing.T) { runInvitationsContract(t) }

const invitationsGoneText = "This invitation is no longer valid."

var (
	invitationsStart = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	invitationsShape = regexp.MustCompile("^[A-Za-z0-9_-]{43}$")
)

// invitationsClock is a clock a test moves by hand.
type invitationsClock struct {
	mutex sync.Mutex
	now   time.Time
}

func (clock *invitationsClock) Now() time.Time {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	return clock.now
}

func (clock *invitationsClock) Advance(duration time.Duration) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.now = clock.now.Add(duration)
}

func (clock *invitationsClock) Set(now time.Time) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.now = now
}

// invitationsEchoError is a delivery failure that quotes the link it was given,
// as a careless sender's error would.
type invitationsEchoError struct{ last func() string }

func (err invitationsEchoError) Error() string { return "smtp refused " + err.last() }

// invitationsFixture is acme, its owner, an admin and a member, and a user who
// belongs to nothing.
type invitationsFixture struct {
	env                            *orgstest.Env
	clock                          *invitationsClock
	owner, admin, member, outsider *orgstest.User
	acme                           orgs.Organization
}

func invitationsSetup(t *testing.T, base []orgstest.Option, echoError bool) *invitationsFixture {
	t.Helper()
	fixture := &invitationsFixture{clock: &invitationsClock{now: invitationsStart}}
	options := append(append([]orgstest.Option{}, base...), orgstest.WithClock(fixture.clock.Now))
	if echoError {
		options = append(options, orgstest.WithInvitationError(invitationsEchoError{last: func() string {
			sent := fixture.env.Invitations()
			return sent[len(sent)-1].URL
		}}))
	}
	fixture.env = orgstest.New(t, options...)
	fixture.owner = fixture.env.NewUser("olive")
	fixture.admin = fixture.env.NewUser("adam")
	fixture.member = fixture.env.NewUser("mia")
	fixture.outsider = fixture.env.NewUser("otto")
	fixture.acme = fixture.env.CreateOrganization(fixture.owner, "Acme", "acme")
	fixture.env.AddMember(fixture.acme, fixture.admin, orgs.RoleAdmin)
	fixture.env.AddMember(fixture.acme, fixture.member, orgs.RoleMember)
	return fixture
}

const invitationsPath = "/o/acme/invitations/"

// invite posts the invitation form as client.
func (fixture *invitationsFixture) invite(client *orgstest.Client, email, role string) *orgstest.Page {
	fixture.env.T.Helper()
	return client.PostForm(invitationsPath, url.Values{"email": {email}, "role": {role}})
}

// invitationLink returns the accept link a 201 page shows.
func invitationsLink(t *testing.T, page *orgstest.Page) string {
	t.Helper()
	if page.Status != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", page.Status, page.Text())
	}
	node := page.ByTestID("invitation-link")
	if node == nil {
		t.Fatalf("no invitation-link element on %s", page.Text())
	}
	if href := node.Attr("href"); href != node.Text() {
		t.Fatalf("link href %q and text %q differ", href, node.Text())
	}
	return node.Text()
}

// invitationsTokenOf cuts the token out of /invitations/{token}/.
func invitationsTokenOf(t *testing.T, link string) string {
	t.Helper()
	token := strings.TrimSuffix(strings.TrimPrefix(link, "/invitations/"), "/")
	if !invitationsShape.MatchString(token) || link != "/invitations/"+token+"/" {
		t.Fatalf("link %q is not /invitations/<43 base64url characters>/", link)
	}
	return token
}

// invite creates an invitation as the owner and returns its token.
func (fixture *invitationsFixture) token(t *testing.T, email string, role orgs.Role) string {
	t.Helper()
	page := fixture.invite(fixture.env.LoginAs(fixture.owner), email, string(role))
	return invitationsTokenOf(t, invitationsLink(t, page))
}

// invitationsUserWithEmail creates a user whose email is not username@example.com.
func invitationsUserWithEmail(t *testing.T, env *orgstest.Env, username, email string) *orgstest.User {
	t.Helper()
	created, err := env.Users.CreateUser(context.Background(), auth.CreateUserOptions{Username: username, Email: email})
	if err != nil {
		t.Fatal(err)
	}
	return &orgstest.User{User: created}
}

func invitationsHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (fixture *invitationsFixture) rows(t *testing.T) []orgs.Invitation {
	t.Helper()
	var rows []orgs.Invitation
	err := fixture.env.DB.Bun().NewSelect().Model(&rows).
		Where("organization_id = ?", fixture.acme.ID).
		Order("created_at ASC", "id ASC").
		Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func (fixture *invitationsFixture) rowByHash(t *testing.T, token string) orgs.Invitation {
	t.Helper()
	for _, row := range fixture.rows(t) {
		if row.TokenHash == invitationsHash(token) {
			return row
		}
	}
	t.Fatalf("no invitation row for token hash %s", invitationsHash(token))
	return orgs.Invitation{}
}

func (fixture *invitationsFixture) roles(t *testing.T) map[string]orgs.Role {
	t.Helper()
	members, err := fixture.env.Store.Members(context.Background(), fixture.acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]orgs.Role{}
	for _, member := range members {
		roles[member.Username] = member.Role
	}
	return roles
}

func invitationsOptions(t *testing.T, page *orgstest.Page) (values []string, selected []string) {
	t.Helper()
	for _, option := range page.Document().FindTag("option") {
		values = append(values, option.Attr("value"))
		if _, ok := option.Attrs["selected"]; ok {
			selected = append(selected, option.Attr("value"))
		}
	}
	return values, selected
}

func invitationsEqual(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}

// invitationsLogs captures what slog writes while the test runs. The tests
// that use it do not run in parallel.
type invitationsLogs struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (logs *invitationsLogs) Write(data []byte) (int, error) {
	logs.mutex.Lock()
	defer logs.mutex.Unlock()
	return logs.buffer.Write(data)
}

func (logs *invitationsLogs) String() string {
	logs.mutex.Lock()
	defer logs.mutex.Unlock()
	return logs.buffer.String()
}

func invitationsCaptureLogs(t *testing.T) *invitationsLogs {
	t.Helper()
	logs := &invitationsLogs{}
	previous := slog.Default()
	writer, flags := log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
	return logs
}

// TestInvitationsCaptureLogsRestoresLogging: slog.SetDefault with a custom
// handler also points the standard log package at it and clears its flags, and
// SetDefault with the old logger does not undo that, so the helper must.
func TestInvitationsCaptureLogsRestoresLogging(t *testing.T) {
	writer, flags := log.Writer(), log.Flags()
	t.Run("capture", func(t *testing.T) { invitationsCaptureLogs(t) })
	if log.Writer() != writer || log.Flags() != flags {
		t.Errorf("after the capture, log writes to %v with flags %d, want %v and %d",
			log.Writer(), log.Flags(), writer, flags)
	}
}

func runInvitationsContract(t *testing.T, base ...orgstest.Option) {
	setup := func(t *testing.T) *invitationsFixture {
		t.Helper()
		return invitationsSetup(t, base, false)
	}

	t.Run("S22 who may open the invitations page", func(t *testing.T) {
		fixture := setup(t)
		env := fixture.env
		if page := env.Anonymous().Get(invitationsPath); page.Status != http.StatusUnauthorized || page.ErrorCode() != "authentication_required" {
			t.Errorf("anonymous = %d %q, want 401 authentication_required", page.Status, page.ErrorCode())
		}
		if page := env.LoginAs(fixture.outsider).Get(invitationsPath); page.Status != http.StatusNotFound || page.ErrorCode() != "not_found" {
			t.Errorf("non-member = %d %q, want 404 not_found", page.Status, page.ErrorCode())
		}
		if page := env.LoginAs(fixture.member).Get(invitationsPath); page.Status != http.StatusForbidden || page.ErrorCode() != "permission_denied" {
			t.Errorf("member = %d %q, want 403 permission_denied", page.Status, page.ErrorCode())
		}
		for name, user := range map[string]*orgstest.User{"admin": fixture.admin, "owner": fixture.owner} {
			page := env.LoginAs(user).Get(invitationsPath)
			if page.Status != http.StatusOK || page.Title() != "Invitations" || page.H1() != "Invitations" {
				t.Errorf("%s = %d title %q h1 %q", name, page.Status, page.Title(), page.H1())
			}
			if page.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("%s Cache-Control = %q, want no-store", name, page.Header.Get("Cache-Control"))
			}
			if !strings.Contains(page.Text(), "No pending invitations.") {
				t.Errorf("%s: an empty list says %q", name, page.Text())
			}
		}
		// A superuser who is not a member gets nothing here either.
		if page := env.LoginAs(env.NewSuperuser("root")).Get(invitationsPath); page.Status != http.StatusNotFound {
			t.Errorf("superuser non-member = %d, want 404", page.Status)
		}
	})

	t.Run("S22 the form and the roles it offers", func(t *testing.T) {
		fixture := setup(t)
		for name, test := range map[string]struct {
			user *orgstest.User
			want []string
		}{
			"admin": {fixture.admin, []string{"member", "admin"}},
			"owner": {fixture.owner, []string{"member", "admin", "owner"}},
		} {
			page := fixture.env.LoginAs(test.user).Get(invitationsPath)
			values, selected := invitationsOptions(t, page)
			if !invitationsEqual(values, test.want) {
				t.Errorf("%s is offered %v, want %v", name, values, test.want)
			}
			if !invitationsEqual(selected, []string{"member"}) {
				t.Errorf("%s: selected %v, want only member", name, selected)
			}
			form, ok := page.Form(invitationsPath)
			if !ok {
				t.Fatalf("%s: no form posting to %s", name, invitationsPath)
			}
			if form.Values.Get("csrf_token") == "" {
				t.Errorf("%s: the form carries no CSRF token", name)
			}
			if !invitationsEqual(form.Fields, []string{"email"}) {
				t.Errorf("%s: visible inputs %v, want [email]", name, form.Fields)
			}
			if form.Method != "post" || form.Submit != "Send invitation" {
				t.Errorf("%s: method %q submit %q", name, form.Method, form.Submit)
			}
		}
	})

	t.Run("S22 pending list: newest first, with who, when and a Revoke button", func(t *testing.T) {
		fixture := setup(t)
		admin := fixture.env.LoginAs(fixture.admin)
		owner := fixture.env.LoginAs(fixture.owner)
		fixture.invite(admin, "a@example.com", "member")
		fixture.clock.Advance(time.Minute)
		fixture.invite(admin, "b@example.com", "admin")
		fixture.clock.Advance(time.Minute)
		fixture.invite(owner, "c@example.com", "owner")

		page := owner.Get(invitationsPath)
		var order []string
		for _, row := range page.Document().FindTag("tr") {
			if id := row.Attr("data-testid"); strings.HasPrefix(id, "invitation-") {
				order = append(order, strings.TrimPrefix(id, "invitation-"))
			}
		}
		if want := []string{"c@example.com", "b@example.com", "a@example.com"}; !invitationsEqual(order, want) {
			t.Fatalf("order = %v, want newest first %v", order, want)
		}
		second := page.ByTestID("invitation-b@example.com").Text()
		for _, want := range []string{"b@example.com", "admin", "adam", "2026-12-27"} {
			if !strings.Contains(second, want) {
				t.Errorf("row %q misses %q", second, want)
			}
		}
		if back, ok := page.LinkNamed("Back to Acme"); !ok || back.Href != "/o/acme/" {
			t.Errorf("the page has no way back to the organization: %+v", page.Links())
		}
		if !strings.Contains(page.ByTestID("invitation-c@example.com").Text(), "olive") {
			t.Errorf("row c does not name its inviter: %q", page.ByTestID("invitation-c@example.com").Text())
		}
		stored := fixture.rows(t)
		for _, row := range stored {
			form, ok := page.Form("/o/acme/invitations/" + row.ID + "/revoke/")
			if !ok || form.Submit != "Revoke" || form.Values.Get("csrf_token") == "" {
				t.Errorf("invitation %s: revoke form = %+v, found %v", row.Email, form, ok)
			}
		}
	})

	t.Run("S22 expired, revoked and accepted invitations are not listed", func(t *testing.T) {
		fixture := setup(t)
		owner := fixture.env.LoginAs(fixture.owner)
		fixture.token(t, "expired@example.com", orgs.RoleMember)
		fixture.clock.Advance(6 * 24 * time.Hour)
		revoked := fixture.token(t, "revoked@example.com", orgs.RoleMember)
		accepted := fixture.token(t, "accepted@example.com", orgs.RoleMember)
		fixture.token(t, "pending@example.com", orgs.RoleMember)
		fixture.clock.Advance(24*time.Hour + time.Minute)

		for _, row := range fixture.rows(t) {
			if row.TokenHash == invitationsHash(revoked) {
				page := owner.Get(invitationsPath)
				form, _ := page.Form("/o/acme/invitations/" + row.ID + "/revoke/")
				if got := owner.Submit(form, nil); got.Status != http.StatusSeeOther {
					t.Fatalf("revoke = %d", got.Status)
				}
			}
		}
		if page := fixture.env.LoginAs(fixture.outsider).PostForm("/invitations/"+accepted+"/", nil); page.Status != http.StatusSeeOther {
			t.Fatalf("accept = %d", page.Status)
		}
		page := owner.Get(invitationsPath)
		for email, want := range map[string]bool{
			"expired@example.com": false, "revoked@example.com": false,
			"accepted@example.com": false, "pending@example.com": true,
		} {
			if got := page.ByTestID("invitation-"+email) != nil; got != want {
				t.Errorf("%s listed = %v, want %v", email, got, want)
			}
		}
	})

	t.Run("S23 validation: 422 with the messages verbatim, nothing created", func(t *testing.T) {
		fixture := setup(t)
		owner := fixture.env.LoginAs(fixture.owner)
		longest := strings.Repeat("a", 254-len("@example.com")) + "@example.com"
		tooLong := "a" + longest
		for _, test := range []struct {
			name, email, role string
			emailErrors       []string
			roleErrors        []string
		}{
			{"empty email", "", "member", []string{"This field is required."}, nil},
			{"blank email", "   ", "member", []string{"This field is required."}, nil},
			{"not an email", "not-an-email", "member", []string{"Enter a valid email address."}, nil},
			{"no domain", "ana@", "member", []string{"Enter a valid email address."}, nil},
			{"255 characters", tooLong, "member", []string{"Ensure this value has at most 254 characters."}, nil},
			{"unknown role", "ana@example.com", "boss", nil, []string{"Select a valid role."}},
			{"uppercase role", "ana@example.com", "OWNER", nil, []string{"Select a valid role."}},
			{"both wrong", "nope", "boss", []string{"Enter a valid email address."}, []string{"Select a valid role."}},
		} {
			page := fixture.invite(owner, test.email, test.role)
			if page.Status != http.StatusUnprocessableEntity {
				t.Errorf("%s: status %d, want 422", test.name, page.Status)
				continue
			}
			if got := page.FieldErrors("email"); !invitationsEqual(got, test.emailErrors) {
				t.Errorf("%s: email errors %v, want %v", test.name, got, test.emailErrors)
			}
			if got := page.FieldErrors("role"); !invitationsEqual(got, test.roleErrors) {
				t.Errorf("%s: role errors %v, want %v", test.name, got, test.roleErrors)
			}
			if page.H1() != "Invitations" || page.ByTestID("invitation-link") != nil {
				t.Errorf("%s: h1 %q, link shown %v", test.name, page.H1(), page.ByTestID("invitation-link") != nil)
			}
		}
		if rows := fixture.rows(t); len(rows) != 0 {
			t.Errorf("%d invitations were created by refused submissions", len(rows))
		}
		if sent := fixture.env.Invitations(); len(sent) != 0 {
			t.Errorf("the sender was called %d times for refused submissions", len(sent))
		}

		// The form is shown again with what was typed.
		page := fixture.invite(owner, "typo@", "admin")
		form, _ := page.Form(invitationsPath)
		if form.Values.Get("email") != "typo@" {
			t.Errorf("the email field was not kept: %v", form.Values)
		}
		if _, selected := invitationsOptions(t, page); !invitationsEqual(selected, []string{"admin"}) {
			t.Errorf("the chosen role was not kept: %v", selected)
		}

		// The 254-character limit is inclusive.
		if page := fixture.invite(owner, longest, "member"); page.Status != http.StatusCreated {
			t.Errorf("254-character email = %d, want 201", page.Status)
		}
	})

	t.Run("S23 who may hand out which role (S3b)", func(t *testing.T) {
		fixture := setup(t)
		admin := fixture.env.LoginAs(fixture.admin)
		owner := fixture.env.LoginAs(fixture.owner)
		for _, email := range []string{"ana@example.com", "not-an-email"} {
			page := fixture.invite(admin, email, "owner")
			if page.Status != http.StatusForbidden || page.ErrorCode() != "permission_denied" {
				t.Errorf("admin inviting an owner as %q = %d %q, want 403 permission_denied", email, page.Status, page.ErrorCode())
			}
		}
		if got := fixture.invite(admin, "ana@example.com", "admin"); got.Status != http.StatusCreated {
			t.Errorf("admin inviting an admin = %d", got.Status)
		}
		if got := fixture.invite(owner, "bea@example.com", "owner"); got.Status != http.StatusCreated {
			t.Errorf("owner inviting an owner = %d", got.Status)
		}
		if rows := fixture.rows(t); len(rows) != 2 {
			t.Errorf("%d invitations stored, want the 2 allowed ones", len(rows))
		}

		before := len(fixture.rows(t))
		member := fixture.invite(fixture.env.LoginAs(fixture.member), "x@example.com", "member")
		if member.Status != http.StatusForbidden || member.ErrorCode() != "permission_denied" {
			t.Errorf("member = %d %q, want 403 permission_denied", member.Status, member.ErrorCode())
		}
		outsider := fixture.invite(fixture.env.LoginAs(fixture.outsider), "x@example.com", "member")
		if outsider.Status != http.StatusNotFound || outsider.ErrorCode() != "not_found" {
			t.Errorf("non-member = %d %q, want 404 not_found", outsider.Status, outsider.ErrorCode())
		}
		anonymous := fixture.invite(fixture.env.Anonymous(), "x@example.com", "member")
		if anonymous.Status != http.StatusUnauthorized || anonymous.ErrorCode() != "authentication_required" {
			t.Errorf("anonymous = %d %q, want 401 authentication_required", anonymous.Status, anonymous.ErrorCode())
		}
		noToken := owner.PostFormWithoutToken(invitationsPath, url.Values{"email": {"x@example.com"}, "role": {"member"}})
		if noToken.Status != http.StatusForbidden || noToken.ErrorCode() != "csrf_failed" {
			t.Errorf("without a CSRF token = %d %q, want 403 csrf_failed", noToken.Status, noToken.ErrorCode())
		}
		if after := len(fixture.rows(t)); after != before {
			t.Errorf("refused requests created %d invitations", after-before)
		}
	})

	t.Run("S23 success: token, hash, expiry, sender, 201 with the link once", func(t *testing.T) {
		fixture := setup(t)
		admin := fixture.env.LoginAs(fixture.admin)
		page := fixture.invite(admin, "  Ana@Example.com ", "admin")
		link := invitationsLink(t, page)
		token := invitationsTokenOf(t, link)
		if page.H1() != "Invitations" || page.Title() != "Invitations" {
			t.Errorf("201 page is %q / %q", page.Title(), page.H1())
		}
		if page.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", page.Header.Get("Cache-Control"))
		}

		rows := fixture.rows(t)
		if len(rows) != 1 {
			t.Fatalf("%d rows, want 1", len(rows))
		}
		row := rows[0]
		if row.TokenHash != invitationsHash(token) || len(row.TokenHash) != 64 {
			t.Errorf("token_hash = %q, want the hex SHA-256 of the token", row.TokenHash)
		}
		if row.Email != "Ana@Example.com" || row.Role != orgs.RoleAdmin || row.OrganizationID != fixture.acme.ID {
			t.Errorf("row = %+v", row)
		}
		if row.InvitedByID == nil || *row.InvitedByID != fixture.admin.ID {
			t.Errorf("invited_by_id = %v, want %s", row.InvitedByID, fixture.admin.ID)
		}
		if !row.CreatedAt.Equal(invitationsStart) || !row.ExpiresAt.Equal(invitationsStart.Add(7*24*time.Hour)) {
			t.Errorf("created %v expires %v, want %v and 7 days later", row.CreatedAt, row.ExpiresAt, invitationsStart)
		}
		if row.AcceptedAt != nil || row.AcceptedByID != nil || row.RevokedAt != nil {
			t.Errorf("a new invitation is already accepted or revoked: %+v", row)
		}

		sent := fixture.env.Invitations()
		if len(sent) != 1 {
			t.Fatalf("sender called %d times, want 1", len(sent))
		}
		message := sent[0]
		if message.URL != link || message.Email != "Ana@Example.com" || message.Role != orgs.RoleAdmin ||
			message.Organization.Slug != "acme" || message.Organization.ID != fixture.acme.ID ||
			message.InvitedBy == nil || message.InvitedBy.ID != fixture.admin.ID {
			t.Errorf("message = %+v", message)
		}

		// The new invitation is in the list on that same page.
		if page.ByTestID("invitation-Ana@Example.com") == nil {
			t.Error("the 201 page does not list the new invitation")
		}
		// A later view of the page shows no link and holds no token.
		later := admin.Get(invitationsPath)
		if later.ByTestID("invitation-link") != nil || later.Contains(token) {
			t.Error("a later view of the page shows the token")
		}
		if later.ByTestID("invitation-Ana@Example.com") == nil {
			t.Error("a later view does not list the invitation")
		}
	})

	t.Run("S23 an omitted role means member, and HTMX gets the same page", func(t *testing.T) {
		fixture := setup(t)
		owner := fixture.env.LoginAs(fixture.owner)
		page := owner.PostForm(invitationsPath, url.Values{"email": {"ana@example.com"}})
		invitationsLink(t, page)
		page = owner.PostFormHTMX(invitationsPath, url.Values{"email": {"bea@example.com"}, "role": {""}})
		invitationsLink(t, page)
		if page.Header.Get("HX-Redirect") != "" {
			t.Errorf("an HTMX create redirected to %q, but it must show the link", page.Header.Get("HX-Redirect"))
		}
		for _, row := range fixture.rows(t) {
			if row.Role != orgs.RoleMember {
				t.Errorf("%s was invited as %q, want member", row.Email, row.Role)
			}
		}
	})

	t.Run("S23 a new invitation revokes the pending one for the same email, any case", func(t *testing.T) {
		fixture := setup(t)
		owner := fixture.env.LoginAs(fixture.owner)
		first := fixture.token(t, "Ana@Example.com", orgs.RoleMember)
		other := fixture.token(t, "bea@example.com", orgs.RoleMember)
		fixture.clock.Advance(time.Minute)
		second := fixture.token(t, "ana@EXAMPLE.com", orgs.RoleAdmin)

		if row := fixture.rowByHash(t, first); row.RevokedAt == nil || !row.RevokedAt.Equal(fixture.clock.Now()) {
			t.Errorf("the earlier invitation for the same email: revoked_at = %v, want now", row.RevokedAt)
		}
		if row := fixture.rowByHash(t, second); row.RevokedAt != nil {
			t.Error("the new invitation was revoked")
		}
		if row := fixture.rowByHash(t, other); row.RevokedAt != nil {
			t.Error("an invitation for a different email was revoked")
		}
		if page := owner.Get("/invitations/" + first + "/"); page.Status != http.StatusNotFound {
			t.Errorf("the old link = %d, want 404", page.Status)
		}
		if page := owner.Get("/invitations/" + second + "/"); page.Status != http.StatusOK {
			t.Errorf("the new link = %d, want 200", page.Status)
		}
		list := owner.Get(invitationsPath)
		if list.ByTestID("invitation-Ana@Example.com") != nil || list.ByTestID("invitation-ana@EXAMPLE.com") == nil {
			t.Error("the list should show the new invitation only")
		}

		// Another organization's pending invitation for the same email stays.
		beta := fixture.env.CreateOrganization(fixture.owner, "Beta", "beta")
		betaToken := invitationsTokenOf(t, invitationsLink(t, owner.PostForm("/o/beta/invitations/",
			url.Values{"email": {"ana@example.com"}, "role": {"member"}})))
		fixture.token(t, "ana@example.com", orgs.RoleMember)
		var revoked *time.Time
		err := fixture.env.DB.Bun().NewSelect().Model((*orgs.Invitation)(nil)).Column("revoked_at").
			Where("organization_id = ?", beta.ID).Where("token_hash = ?", invitationsHash(betaToken)).
			Scan(context.Background(), &revoked)
		if err != nil || revoked != nil {
			t.Errorf("an invitation of another organization was revoked: %v, err %v", revoked, err)
		}
	})

	t.Run("S23 a sender failure is logged, never fails the request, and never logs the token", func(t *testing.T) {
		logs := invitationsCaptureLogs(t)
		fixture := invitationsSetup(t, base, true)
		page := fixture.invite(fixture.env.LoginAs(fixture.owner), "ana@example.com", "member")
		link := invitationsLink(t, page)
		token := invitationsTokenOf(t, link)
		if rows := fixture.rows(t); len(rows) != 1 {
			t.Fatalf("%d rows, want 1", len(rows))
		}
		logged := logs.String()
		if !strings.Contains(logged, "invitation delivery failed") || !strings.Contains(logged, "[redacted]") {
			t.Errorf("the delivery failure was not logged: %q", logged)
		}
		if strings.Contains(logged, token) {
			t.Errorf("the log holds the raw token: %q", logged)
		}
	})

	t.Run("S23a the token is in no column and in no log of the handlers", func(t *testing.T) {
		logs := invitationsCaptureLogs(t)
		fixture := invitationsSetup(t, base, true)
		owner := fixture.env.LoginAs(fixture.owner)
		bob := fixture.env.NewUser("bob")
		bobClient := fixture.env.LoginAs(bob)

		first := fixture.token(t, "one@example.com", orgs.RoleMember)
		second := fixture.token(t, "two@example.com", orgs.RoleMember)
		tokens := []string{first, second}

		anonymous := fixture.env.Anonymous()
		anonymous.Get("/invitations/" + first + "/")
		bobClient.Get("/invitations/" + first + "/")
		bobClient.Get("/invitations/" + strings.Repeat("Z", 43) + "/")
		anonymous.PostForm("/invitations/"+first+"/", nil)
		if page := bobClient.PostForm("/invitations/"+first+"/", nil); page.Status != http.StatusSeeOther {
			t.Fatalf("accept = %d", page.Status)
		}
		bobClient.PostForm("/invitations/"+first+"/", nil)
		list := owner.Get(invitationsPath)
		for _, row := range fixture.rows(t) {
			if row.TokenHash == invitationsHash(second) {
				form, _ := list.Form("/o/acme/invitations/" + row.ID + "/revoke/")
				owner.Submit(form, nil)
			}
		}
		owner.Get(invitationsPath)

		logged := logs.String()
		for _, token := range tokens {
			if strings.Contains(logged, token) {
				t.Errorf("the log holds a raw token:\n%s", logged)
			}
			for _, row := range fixture.rows(t) {
				if strings.Contains(fmt.Sprintf("%+v", row), token) {
					t.Errorf("a stored column holds the raw token: %+v", row)
				}
			}
			if later := owner.Get(invitationsPath); later.Contains(token) {
				t.Error("a later view of the invitations page holds a token")
			}
		}
	})

	t.Run("S24 revoke", func(t *testing.T) {
		fixture := setup(t)
		owner := fixture.env.LoginAs(fixture.owner)
		admin := fixture.env.LoginAs(fixture.admin)
		token := fixture.token(t, "ana@example.com", orgs.RoleMember)
		row := fixture.rowByHash(t, token)
		revokePath := "/o/acme/invitations/" + row.ID + "/revoke/"

		for name, test := range map[string]struct {
			client *orgstest.Client
			status int
			code   string
		}{
			"anonymous":  {fixture.env.Anonymous(), http.StatusUnauthorized, "authentication_required"},
			"non-member": {fixture.env.LoginAs(fixture.outsider), http.StatusNotFound, "not_found"},
			"member":     {fixture.env.LoginAs(fixture.member), http.StatusForbidden, "permission_denied"},
		} {
			page := test.client.PostForm(revokePath, nil)
			if page.Status != test.status || page.ErrorCode() != test.code {
				t.Errorf("%s = %d %q, want %d %s", name, page.Status, page.ErrorCode(), test.status, test.code)
			}
		}
		if fixture.rowByHash(t, token).RevokedAt != nil {
			t.Fatal("a refused revoke changed the invitation")
		}

		fixture.clock.Advance(time.Hour)
		page := admin.PostForm(revokePath, nil)
		if page.Status != http.StatusSeeOther || page.Location() != invitationsPath {
			t.Fatalf("revoke = %d to %q, want 303 to %s", page.Status, page.Location(), invitationsPath)
		}
		if got := fixture.rowByHash(t, token); got.RevokedAt == nil || !got.RevokedAt.Equal(fixture.clock.Now()) || got.AcceptedAt != nil {
			t.Errorf("after revoke: %+v", got)
		}
		if page := owner.Get("/invitations/" + token + "/"); page.Status != http.StatusNotFound {
			t.Errorf("a revoked link = %d, want 404", page.Status)
		}
		if page := fixture.env.LoginAs(fixture.outsider).PostForm("/invitations/"+token+"/", nil); page.Status != http.StatusNotFound {
			t.Errorf("accepting a revoked link = %d, want 404", page.Status)
		}
		if owner.Get(invitationsPath).ByTestID("invitation-ana@example.com") != nil {
			t.Error("a revoked invitation is still listed")
		}
	})

	t.Run("S24 an invitation of another organization or one that is not pending is a 404", func(t *testing.T) {
		fixture := setup(t)
		owner := fixture.env.LoginAs(fixture.owner)
		beta := fixture.env.CreateOrganization(fixture.owner, "Beta", "beta")
		betaToken := invitationsTokenOf(t, invitationsLink(t, owner.PostForm("/o/beta/invitations/",
			url.Values{"email": {"ana@example.com"}, "role": {"member"}})))
		var betaRow orgs.Invitation
		err := fixture.env.DB.Bun().NewSelect().Model(&betaRow).Where("organization_id = ?", beta.ID).Scan(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if page := owner.PostForm("/o/acme/invitations/"+betaRow.ID+"/revoke/", nil); page.Status != http.StatusNotFound || page.ErrorCode() != "not_found" {
			t.Errorf("another organization's id = %d %q, want 404 not_found", page.Status, page.ErrorCode())
		}
		if page := owner.Get("/invitations/" + betaToken + "/"); page.Status != http.StatusOK {
			t.Errorf("the other organization's invitation was touched: %d", page.Status)
		}

		accepted := fixture.token(t, "acc@example.com", orgs.RoleMember)
		fixture.env.LoginAs(fixture.outsider).PostForm("/invitations/"+accepted+"/", nil)
		revoked := fixture.token(t, "rev@example.com", orgs.RoleMember)
		revokedRow := fixture.rowByHash(t, revoked)
		owner.PostForm("/o/acme/invitations/"+revokedRow.ID+"/revoke/", nil)
		for name, path := range map[string]string{
			"unknown uuid":    "/o/acme/invitations/6f1b2f0e-7a1c-4a52-9c63-0d5d0f0a0a0a/revoke/",
			"not a uuid":      "/o/acme/invitations/not-a-uuid/revoke/",
			"accepted":        "/o/acme/invitations/" + fixture.rowByHash(t, accepted).ID + "/revoke/",
			"already revoked": "/o/acme/invitations/" + revokedRow.ID + "/revoke/",
		} {
			if page := owner.PostForm(path, nil); page.Status != http.StatusNotFound || page.ErrorCode() != "not_found" {
				t.Errorf("%s = %d %q, want 404 not_found", name, page.Status, page.ErrorCode())
			}
		}
		if got := fixture.rowByHash(t, accepted); got.RevokedAt != nil {
			t.Error("revoking an accepted invitation stamped revoked_at")
		}
	})

	t.Run("S24 HTMX revoke redirects with HX-Redirect", func(t *testing.T) {
		fixture := setup(t)
		owner := fixture.env.LoginAs(fixture.owner)
		token := fixture.token(t, "ana@example.com", orgs.RoleMember)
		row := fixture.rowByHash(t, token)
		page := owner.PostFormHTMX("/o/acme/invitations/"+row.ID+"/revoke/", nil)
		if page.Status != http.StatusNoContent || page.Header.Get("HX-Redirect") != invitationsPath {
			t.Errorf("HTMX revoke = %d, HX-Redirect %q", page.Status, page.Header.Get("HX-Redirect"))
		}
	})

	t.Run("S25 every dead token is the same 404 page, on GET and POST", func(t *testing.T) {
		fixture := setup(t)
		owner := fixture.env.LoginAs(fixture.owner)
		bob := fixture.env.NewUser("bob")

		revoked := fixture.token(t, "rev@example.com", orgs.RoleMember)
		owner.PostForm("/o/acme/invitations/"+fixture.rowByHash(t, revoked).ID+"/revoke/", nil)
		accepted := fixture.token(t, "acc@example.com", orgs.RoleMember)
		if page := fixture.env.LoginAs(fixture.outsider).PostForm("/invitations/"+accepted+"/", nil); page.Status != http.StatusSeeOther {
			t.Fatalf("accept = %d", page.Status)
		}
		expired := fixture.token(t, "exp@example.com", orgs.RoleMember)
		fixture.clock.Advance(7*24*time.Hour + time.Second)

		dead := map[string]string{
			"unknown":        strings.Repeat("A", 43),
			"too short":      "abc",
			"too long":       strings.Repeat("A", 44),
			"bad characters": strings.Repeat("+", 43),
			"revoked":        revoked,
			"accepted":       accepted,
			"expired":        expired,
		}
		var reference string
		for name, token := range dead {
			for who, client := range map[string]*orgstest.Client{"anonymous": fixture.env.Anonymous(), "signed in": fixture.env.LoginAs(bob)} {
				page := client.Get("/invitations/" + token + "/")
				if page.Status != http.StatusNotFound || !strings.Contains(page.Text(), invitationsGoneText) {
					t.Errorf("GET %s as %s = %d %q", name, who, page.Status, page.Text())
					continue
				}
				if reference == "" {
					reference = page.Text()
				}
				if !strings.Contains(page.Text(), "Ask the person who invited you to send a new link.") {
					t.Errorf("GET %s as %s does not say what to do next: %q", name, who, page.Text())
				}
				if page.Text() != reference || page.Title() != "Invitation unavailable" || page.H1() != "Invitation unavailable" {
					t.Errorf("GET %s as %s differs from the other dead pages: %q", name, who, page.Text())
				}
				if page.Header.Get("Cache-Control") != "no-store" {
					t.Errorf("GET %s: Cache-Control = %q", name, page.Header.Get("Cache-Control"))
				}
			}
			page := fixture.env.LoginAs(bob).PostForm("/invitations/"+token+"/", nil)
			if page.Status != http.StatusNotFound || page.Text() != reference {
				t.Errorf("POST %s = %d %q, want the same 404 page", name, page.Status, page.Text())
			}
		}
		if _, member := fixture.roles(t)["bob"]; member {
			t.Error("a dead token made bob a member")
		}
	})

	t.Run("S25 an invitation expires at exactly expires_at", func(t *testing.T) {
		fixture := setup(t)
		bob := fixture.env.LoginAs(fixture.env.NewUser("bob"))
		token := fixture.token(t, "ana@example.com", orgs.RoleMember)
		expires := invitationsStart.Add(7 * 24 * time.Hour)

		fixture.clock.Set(expires.Add(-time.Second))
		if page := bob.Get("/invitations/" + token + "/"); page.Status != http.StatusOK {
			t.Errorf("one second before expiry = %d, want 200", page.Status)
		}
		fixture.clock.Set(expires)
		if page := bob.Get("/invitations/" + token + "/"); page.Status != http.StatusNotFound {
			t.Errorf("at expiry = %d, want 404", page.Status)
		}
		if page := bob.PostForm("/invitations/"+token+"/", nil); page.Status != http.StatusNotFound {
			t.Errorf("accepting at expiry = %d, want 404", page.Status)
		}
	})

	t.Run("S25 anonymous visitor: Join page with login and signup links", func(t *testing.T) {
		fixture := setup(t)
		weird := fixture.env.CreateOrganization(fixture.owner, "R&D <Lab>", "rd-lab")
		_ = weird
		token := invitationsTokenOf(t, invitationsLink(t, fixture.env.LoginAs(fixture.owner).PostForm("/o/rd-lab/invitations/",
			url.Values{"email": {"ana@example.com"}, "role": {"admin"}})))
		page := fixture.env.Anonymous().Get("/invitations/" + token + "/")
		if page.Status != http.StatusOK || page.Title() != "Join R&D <Lab>" || page.H1() != "Join R&D <Lab>" {
			t.Fatalf("anonymous = %d title %q h1 %q", page.Status, page.Title(), page.H1())
		}
		if page.Contains("<Lab>") {
			t.Error("the organization name is not escaped")
		}
		login, ok := page.LinkNamed("Sign in")
		signup, signupOK := page.LinkNamed("Sign up")
		next := "?next=/invitations/" + token + "/"
		if !ok || login.Href != "/accounts/login/"+next || !signupOK || signup.Href != "/accounts/signup/"+next {
			t.Errorf("links = %+v", page.Links())
		}
		if len(page.Forms()) != 0 {
			t.Errorf("an anonymous visitor is offered a form: %+v", page.Forms())
		}
		if page.Contains("ana@example.com") {
			t.Error("the invited email is shown to a bearer of the link")
		}
		if page.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control = %q", page.Header.Get("Cache-Control"))
		}
	})

	t.Run("S25 signed-in user: the organization, the role and Accept invitation", func(t *testing.T) {
		fixture := setup(t)
		token := fixture.token(t, "ana@example.com", orgs.RoleAdmin)
		bob := fixture.env.LoginAs(fixture.env.NewUser("bob"))
		page := bob.Get("/invitations/" + token + "/")
		if page.Status != http.StatusOK || page.Title() != "Join Acme" || page.H1() != "Join Acme" {
			t.Fatalf("signed in = %d title %q h1 %q", page.Status, page.Title(), page.H1())
		}
		if !strings.Contains(page.Text(), "Acme") || !strings.Contains(page.Text(), "admin") {
			t.Errorf("the page does not name the organization and role: %q", page.Text())
		}
		form, ok := page.Form("/invitations/" + token + "/")
		if !ok || form.Method != "post" || form.Submit != "Accept invitation" || form.Values.Get("csrf_token") == "" {
			t.Errorf("accept form = %+v, found %v", form, ok)
		}
		if _, found := page.LinkNamed("Sign in"); found {
			t.Error("a signed-in user is offered the sign-in link")
		}
		if bob.Get("/o/acme/").Status != http.StatusNotFound {
			t.Error("viewing the invitation made bob a member")
		}
	})

	t.Run("S26 accepting: membership with the invited role, once", func(t *testing.T) {
		fixture := setup(t)
		bob := fixture.env.LoginAs(fixture.env.NewUser("bob"))
		token := fixture.token(t, "someone-else@example.com", orgs.RoleAdmin)
		fixture.clock.Advance(time.Hour)

		anonymous := fixture.env.Anonymous().PostForm("/invitations/"+token+"/", nil)
		if anonymous.Status != http.StatusUnauthorized || anonymous.ErrorCode() != "authentication_required" {
			t.Errorf("anonymous = %d %q, want 401 authentication_required", anonymous.Status, anonymous.ErrorCode())
		}
		if bob.PostFormWithoutToken("/invitations/"+token+"/", nil).Status != http.StatusForbidden {
			t.Error("an accept without a CSRF token was not refused")
		}
		if fixture.rowByHash(t, token).AcceptedAt != nil {
			t.Fatal("a refused accept consumed the invitation")
		}

		form, _ := bob.Get("/invitations/" + token + "/").Form("/invitations/" + token + "/")
		page := bob.Submit(form, nil)
		if page.Status != http.StatusSeeOther || page.Location() != "/o/acme/" {
			t.Fatalf("accept = %d to %q, want 303 to /o/acme/", page.Status, page.Location())
		}
		if role := fixture.roles(t)["bob"]; role != orgs.RoleAdmin {
			t.Errorf("bob's role = %q, want admin", role)
		}
		row := fixture.rowByHash(t, token)
		if row.AcceptedAt == nil || !row.AcceptedAt.Equal(fixture.clock.Now()) || row.AcceptedByID == nil || row.RevokedAt != nil {
			t.Errorf("after accept: %+v", row)
		}
		if got := bob.Get("/o/acme/"); got.Status != http.StatusOK || !strings.Contains(got.Text(), "Your role: admin") {
			t.Errorf("the organization after accepting = %d %q", got.Status, got.Text())
		}

		again := bob.PostForm("/invitations/"+token+"/", nil)
		if again.Status != http.StatusNotFound || !strings.Contains(again.Text(), invitationsGoneText) {
			t.Errorf("the second accept = %d %q, want the 404 page", again.Status, again.Text())
		}
		if gone := bob.Get("/invitations/" + token + "/"); gone.Status != http.StatusNotFound {
			t.Errorf("the link after accepting = %d, want 404", gone.Status)
		}
		members, _ := fixture.env.Store.Members(context.Background(), fixture.acme.ID)
		if len(members) != 4 {
			t.Errorf("%d members, want 4", len(members))
		}
	})

	t.Run("S26 the email names where it was sent, not who may accept", func(t *testing.T) {
		fixture := setup(t)
		token := fixture.token(t, "otto@example.com", orgs.RoleMember)
		carol := invitationsUserWithEmail(t, fixture.env, "carol", "carol@elsewhere.example")
		if page := fixture.env.LoginAs(carol).PostForm("/invitations/"+token+"/", nil); page.Status != http.StatusSeeOther {
			t.Errorf("a user with another email accepting = %d, want 303", page.Status)
		}
		if role := fixture.roles(t)["carol"]; role != orgs.RoleMember {
			t.Errorf("carol's role = %q", role)
		}
	})

	t.Run("S26 an existing member keeps their role and the invitation is marked accepted", func(t *testing.T) {
		fixture := setup(t)
		token := fixture.token(t, "m@example.com", orgs.RoleAdmin)
		ownerToken := fixture.token(t, "o@example.com", orgs.RoleMember)
		for _, test := range []struct {
			name  string
			user  *orgstest.User
			token string
			keeps orgs.Role
		}{
			{"a member invited as admin", fixture.member, token, orgs.RoleMember},
			{"an owner invited as member", fixture.owner, ownerToken, orgs.RoleOwner},
		} {
			page := fixture.env.LoginAs(test.user).PostForm("/invitations/"+test.token+"/", nil)
			if page.Status != http.StatusSeeOther || page.Location() != "/o/acme/" {
				t.Errorf("%s = %d to %q", test.name, page.Status, page.Location())
			}
			if role := fixture.roles(t)[test.user.Username]; role != test.keeps {
				t.Errorf("%s: role = %q, want %q", test.name, role, test.keeps)
			}
			row := fixture.rowByHash(t, test.token)
			if row.AcceptedAt == nil || row.AcceptedByID == nil || *row.AcceptedByID != test.user.ID {
				t.Errorf("%s: invitation not marked accepted: %+v", test.name, row)
			}
		}
		members, _ := fixture.env.Store.Members(context.Background(), fixture.acme.ID)
		if len(members) != 3 {
			t.Errorf("%d members, want the original 3", len(members))
		}
	})

	t.Run("S26 HTMX accept redirects with HX-Redirect", func(t *testing.T) {
		fixture := setup(t)
		token := fixture.token(t, "ana@example.com", orgs.RoleMember)
		page := fixture.env.LoginAs(fixture.env.NewUser("bob")).PostFormHTMX("/invitations/"+token+"/", nil)
		if page.Status != http.StatusNoContent || page.Header.Get("HX-Redirect") != "/o/acme/" {
			t.Errorf("HTMX accept = %d, HX-Redirect %q", page.Status, page.Header.Get("HX-Redirect"))
		}
	})

	t.Run("S26 a failed accept leaves the invitation pending (one transaction)", func(t *testing.T) {
		fixture := setup(t)
		token := fixture.token(t, "ana@example.com", orgs.RoleMember)
		_, err := fixture.env.Store.AcceptInvitation(context.Background(), token, "00000000-0000-4000-8000-000000000000", fixture.clock.Now())
		if err == nil {
			t.Fatal("accepting as a user that does not exist succeeded")
		}
		if row := fixture.rowByHash(t, token); row.AcceptedAt != nil || row.AcceptedByID != nil {
			t.Errorf("a failed accept consumed the invitation: %+v", row)
		}
		if page := fixture.env.LoginAs(fixture.env.NewUser("bob")).PostForm("/invitations/"+token+"/", nil); page.Status != http.StatusSeeOther {
			t.Errorf("the invitation no longer works after a failed accept: %d", page.Status)
		}
	})

	t.Run("S26 concurrent accepts create one membership", func(t *testing.T) { invitationsConcurrentContract(t, base) })
}

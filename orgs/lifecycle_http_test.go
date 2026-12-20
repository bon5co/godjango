package orgs_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

// The organization lifecycle (S13, S14, S4b, S16, S17), served over HTTP with
// the full middleware chain on SQLite here and on PostgreSQL in the
// integration-tagged file.

func TestLifecycleOnSQLite(t *testing.T) { runLifecycleContract(t) }

func lifecycleCount(t *testing.T, env *orgstest.Env, query string, args ...any) int {
	t.Helper()
	var count int
	if err := env.DB.Bun().NewRaw(query, args...).Scan(context.Background(), &count); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return count
}

func lifecycleOrganizationExists(t *testing.T, env *orgstest.Env, slug string) bool {
	t.Helper()
	return lifecycleCount(t, env, "SELECT count(*) FROM orgs_organizations WHERE slug = ?", slug) == 1
}

func lifecycleRedirectsTo(t *testing.T, page *orgstest.Page, target string) {
	t.Helper()
	if page.Status != http.StatusSeeOther || page.Location() != target {
		t.Fatalf("%s = %d Location %q, want 303 %q", page.Path, page.Status, page.Location(), target)
	}
}

func lifecycleRefused(t *testing.T, page *orgstest.Page, status int, code string) {
	t.Helper()
	if page.Status != status || page.ErrorCode() != code {
		t.Fatalf("%s = %d %q, want %d %q", page.Path, page.Status, page.ErrorCode(), status, code)
	}
}

func lifecycleInvalid(t *testing.T, page *orgstest.Page, field, message string) {
	t.Helper()
	if page.Status != http.StatusUnprocessableEntity {
		t.Fatalf("%s = %d, want 422", page.Path, page.Status)
	}
	if field == "" {
		if !page.Contains(message) {
			t.Fatalf("%s does not show %q", page.Path, message)
		}
		return
	}
	errs := page.FieldErrors(field)
	if len(errs) != 1 || errs[0] != message {
		t.Fatalf("%s field %q errors = %q, want [%q]", page.Path, field, errs, message)
	}
}

func runLifecycleContract(t *testing.T, base ...orgstest.Option) {
	newEnv := func(t *testing.T, extra ...orgstest.Option) *orgstest.Env {
		t.Helper()
		return orgstest.New(t, append(append([]orgstest.Option{}, base...), extra...)...)
	}

	t.Run("S13 list: one link per membership with its role, ordered by name then slug", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		zeta := env.CreateOrganization(bob, "Zeta", "zeta")
		env.AddMember(zeta, alice, orgs.RoleMember)
		env.CreateOrganization(alice, "Acme", "acme-b")
		env.CreateOrganization(alice, "Acme", "acme-a")
		env.CreateOrganization(bob, "Hidden", "hidden")
		page := env.LoginAs(alice).Get("/orgs/")
		if page.Status != http.StatusOK || page.Title() != "Organizations" || page.H1() != "Organizations" {
			t.Fatalf("list = %d %q %q", page.Status, page.Title(), page.H1())
		}
		if page.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", page.Header.Get("Cache-Control"))
		}
		var hrefs, texts []string
		for _, link := range page.Links() {
			if strings.HasPrefix(link.Href, "/o/") || link.Href == "/orgs/new/" {
				hrefs = append(hrefs, link.Href)
				texts = append(texts, link.Text)
			}
		}
		// Ordered by name then slug, byte-wise: "Acme" (twice, the slug breaks
		// the tie) < "Zeta" < "alice" (the personal organization, named after
		// the username), because capitals sort before lowercase.
		wantHrefs := []string{"/o/acme-a/", "/o/acme-b/", "/o/zeta/", "/o/alice/", "/orgs/new/"}
		wantTexts := []string{"Acme", "Acme", "Zeta", "alice", "New organization"}
		if strings.Join(hrefs, ",") != strings.Join(wantHrefs, ",") || strings.Join(texts, ",") != strings.Join(wantTexts, ",") {
			t.Fatalf("links = %q %q, want %q %q", hrefs, texts, wantHrefs, wantTexts)
		}
		items := map[string]string{}
		for _, item := range page.Document().FindTag("li") {
			items[item.First("a").Attr("href")] = item.Text()
		}
		for href, want := range map[string]string{
			"/o/acme-a/": "Acme owner", "/o/acme-b/": "Acme owner", "/o/zeta/": "Zeta member", "/o/alice/": "alice owner",
		} {
			if items[href] != want {
				t.Errorf("item %s = %q, want %q", href, items[href], want)
			}
		}
		if page.Contains("Hidden") || page.Contains("/o/hidden/") {
			t.Error("the list shows an organization the user is not a member of")
		}
		// A user with only the personal organization still gets the page.
		only := env.LoginAs(bob).Get("/orgs/")
		if only.Status != http.StatusOK || !hasLink(only, "New organization") || !hasLink(only, "Hidden") {
			t.Fatalf("bob's list = %d", only.Status)
		}
		// Every link on the page leads to a page the user can open.
		for _, href := range hrefs {
			if got := env.LoginAs(alice).Get(href); got.Status != http.StatusOK {
				t.Errorf("GET %s = %d", href, got.Status)
			}
		}
		lifecycleRefused(t, env.Anonymous().Get("/orgs/"), http.StatusUnauthorized, "authentication_required")
	})

	t.Run("S14 create form", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		page := env.LoginAs(alice).Get("/orgs/new/")
		if page.Status != http.StatusOK || page.Title() != "New organization" || page.H1() != "New organization" {
			t.Fatalf("form = %d %q %q", page.Status, page.Title(), page.H1())
		}
		form, ok := page.Form("/orgs/new/")
		if !ok || form.Method != "post" || strings.Join(form.Fields, ",") != "name,slug" || form.Values.Get("csrf_token") == "" {
			t.Fatalf("form = %+v", form)
		}
		if form.Submit != "Create organization" {
			t.Errorf("submit = %q", form.Submit)
		}
		for _, text := range []string{"Name", "Slug", "derived from the name when empty"} {
			if !page.Contains(text) {
				t.Errorf("form does not show %q", text)
			}
		}
		if page.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control = %q", page.Header.Get("Cache-Control"))
		}
		lifecycleRefused(t, env.Anonymous().Get("/orgs/new/"), http.StatusUnauthorized, "authentication_required")
		lifecycleRefused(t, env.Anonymous().PostForm("/orgs/new/", url.Values{"name": {"Acme"}}), http.StatusUnauthorized, "authentication_required")
		lifecycleRefused(t, env.LoginAs(alice).PostFormWithoutToken("/orgs/new/", url.Values{"name": {"Acme"}}), http.StatusForbidden, "csrf_failed")
		if lifecycleOrganizationExists(t, env, "acme") {
			t.Fatal("a refused POST created an organization")
		}
	})

	t.Run("S14 create with and without a slug", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		browser := env.LoginAs(alice)

		lifecycleRedirectsTo(t, browser.PostForm("/orgs/new/", url.Values{"name": {"  Acme Corp  "}, "slug": {"acme"}}), "/o/acme/")
		var created orgs.Organization
		created, err := lifecycleLoad(env, "acme")
		if err != nil {
			t.Fatal(err)
		}
		if created.Name != "Acme Corp" || created.IsPersonal() {
			t.Fatalf("created = %+v, want trimmed name and no personal user", created)
		}
		membership, err := env.Store.Membership(context.Background(), created.ID, alice.ID)
		if err != nil || membership.Role != orgs.RoleOwner {
			t.Fatalf("creator membership = %+v, %v", membership, err)
		}
		if got := lifecycleCount(t, env, "SELECT count(*) FROM orgs_memberships WHERE organization_id = ?", created.ID); got != 1 {
			t.Fatalf("memberships = %d, want 1", got)
		}
		if page := browser.Get("/o/acme/"); page.Status != http.StatusOK || page.H1() != "Acme Corp" {
			t.Fatalf("new organization home = %d %q", page.Status, page.H1())
		}

		// No slug: derived from the name (S4a), then the lowest free suffix.
		lifecycleRedirectsTo(t, browser.PostForm("/orgs/new/", url.Values{"name": {"Big Co!"}, "slug": {""}}), "/o/big-co/")
		lifecycleRedirectsTo(t, browser.PostForm("/orgs/new/", url.Values{"name": {"Big Co!"}}), "/o/big-co-2/")
		lifecycleRedirectsTo(t, browser.PostForm("/orgs/new/", url.Values{"name": {"big co"}, "slug": {"   "}}), "/o/big-co-3/")
		// A name with nothing usable in it derives "org".
		lifecycleRedirectsTo(t, browser.PostForm("/orgs/new/", url.Values{"name": {"山田"}}), "/o/org/")
		// A derived slug skips a taken personal slug.
		lifecycleRedirectsTo(t, browser.PostForm("/orgs/new/", url.Values{"name": {"Alice"}}), "/o/alice-2/")

		// Slug boundaries: 1 and 50 characters are valid, with inner hyphens.
		fifty := strings.Repeat("a", 48) + "-b"
		lifecycleRedirectsTo(t, browser.PostForm("/orgs/new/", url.Values{"name": {"One"}, "slug": {"a"}}), "/o/a/")
		lifecycleRedirectsTo(t, browser.PostForm("/orgs/new/", url.Values{"name": {"Fifty"}, "slug": {fifty}}), "/o/"+fifty+"/")
		lifecycleRedirectsTo(t, browser.PostForm("/orgs/new/", url.Values{"name": {"Digits"}, "slug": {"9-to-5"}}), "/o/9-to-5/")
		// Name boundaries: 100 characters are valid, counted as characters.
		lifecycleRedirectsTo(t, browser.PostForm("/orgs/new/", url.Values{"name": {strings.Repeat("x", 100)}, "slug": {"x100"}}), "/o/x100/")
		lifecycleRedirectsTo(t, browser.PostForm("/orgs/new/", url.Values{"name": {strings.Repeat("山", 100)}, "slug": {"yama100"}}), "/o/yama100/")
		if got, err := lifecycleLoad(env, "yama100"); err != nil || got.Name != strings.Repeat("山", 100) {
			t.Fatalf("100 multibyte characters stored as %q, %v", got.Name, err)
		}

		// The creator's listing shows the new organizations.
		if page := browser.Get("/orgs/"); !hasLink(page, "Acme Corp") || !hasLink(page, "Big Co!") {
			t.Fatal("the list does not show the created organizations")
		}
	})

	t.Run("S14 and S4b validation re-renders the form with 422", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		env.CreateOrganization(bob, "Taken", "taken")
		browser := env.LoginAs(alice)
		before := lifecycleCount(t, env, "SELECT count(*) FROM orgs_organizations")

		cases := []struct {
			name   string
			values url.Values
			field  string
			want   string
		}{
			{"empty name", url.Values{"name": {""}, "slug": {"fine"}}, "name", "This field is required."},
			{"missing name", url.Values{"slug": {"fine"}}, "name", "This field is required."},
			{"blank name", url.Values{"name": {"  \t "}}, "name", "This field is required."},
			{"101 characters", url.Values{"name": {strings.Repeat("x", 101)}}, "name", "Ensure this value has at most 100 characters."},
			{"101 multibyte characters", url.Values{"name": {strings.Repeat("山", 101)}}, "name", "Ensure this value has at most 100 characters."},
			{"uppercase slug", url.Values{"name": {"A"}, "slug": {"Acme"}}, "slug", orgs.SlugInvalidMessage},
			{"leading hyphen", url.Values{"name": {"A"}, "slug": {"-acme"}}, "slug", orgs.SlugInvalidMessage},
			{"trailing hyphen", url.Values{"name": {"A"}, "slug": {"acme-"}}, "slug", orgs.SlugInvalidMessage},
			{"inner space", url.Values{"name": {"A"}, "slug": {"ac me"}}, "slug", orgs.SlugInvalidMessage},
			{"underscore", url.Values{"name": {"A"}, "slug": {"ac_me"}}, "slug", orgs.SlugInvalidMessage},
			{"non-ASCII", url.Values{"name": {"A"}, "slug": {"café"}}, "slug", orgs.SlugInvalidMessage},
			{"slash", url.Values{"name": {"A"}, "slug": {"a/b"}}, "slug", orgs.SlugInvalidMessage},
			{"51 characters", url.Values{"name": {"A"}, "slug": {strings.Repeat("a", 51)}}, "slug", orgs.SlugInvalidMessage},
			{"slug taken by an organization", url.Values{"name": {"A"}, "slug": {"taken"}}, "slug", orgs.SlugTakenMessage},
			{"slug taken by a personal organization", url.Values{"name": {"A"}, "slug": {"bob"}}, "slug", orgs.SlugTakenMessage},
		}
		for _, tc := range cases {
			page := browser.PostForm("/orgs/new/", tc.values)
			lifecycleInvalid(t, page, tc.field, tc.want)
			if page.Title() != "New organization" || page.H1() != "New organization" {
				t.Errorf("%s: re-rendered page is %q", tc.name, page.Title())
			}
			form, ok := page.Form("/orgs/new/")
			if !ok || form.Values.Get("csrf_token") == "" {
				t.Errorf("%s: re-rendered form has no CSRF token", tc.name)
			}
		}
		if got := lifecycleCount(t, env, "SELECT count(*) FROM orgs_organizations"); got != before {
			t.Fatalf("a refused POST created %d organizations", got-before)
		}

		// The typed values stay in the form, and both errors show at once.
		page := browser.PostForm("/orgs/new/", url.Values{"name": {""}, "slug": {"Bad Slug"}})
		form, _ := page.Form("/orgs/new/")
		if form.Values.Get("slug") != "Bad Slug" {
			t.Errorf("slug value = %q, want it kept", form.Values.Get("slug"))
		}
		if len(page.FieldErrors("name")) != 1 || len(page.FieldErrors("slug")) != 1 {
			t.Errorf("errors = %q %q, want one each", page.FieldErrors("name"), page.FieldErrors("slug"))
		}
		page = browser.PostForm("/orgs/new/", url.Values{"name": {"Kept Name"}, "slug": {"taken"}})
		form, _ = page.Form("/orgs/new/")
		if form.Values.Get("name") != "Kept Name" || form.Values.Get("slug") != "taken" {
			t.Errorf("values = %v, want name and slug kept", form.Values)
		}
		// The 422 form can be corrected and resubmitted as a browser would.
		lifecycleRedirectsTo(t, browser.Submit(form, url.Values{"slug": {"kept-name"}}), "/o/kept-name/")
	})

	t.Run("S14 HTMX", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		browser := env.LoginAs(alice)
		page := browser.PostFormHTMX("/orgs/new/", url.Values{"name": {"Hx"}, "slug": {"hx"}})
		if page.Status != http.StatusNoContent || page.Header.Get("HX-Redirect") != "/o/hx/" {
			t.Fatalf("htmx success = %d HX-Redirect %q", page.Status, page.Header.Get("HX-Redirect"))
		}
		page = browser.PostFormHTMX("/orgs/new/", url.Values{"name": {""}})
		if page.Status != http.StatusUnprocessableEntity || !page.Contains("This field is required.") || page.Contains("<h1>") {
			t.Fatalf("htmx failure = %d, want only the form with its error", page.Status)
		}
	})

	t.Run("S4b two creates racing for one slug leave exactly one organization", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		clients := []*orgstest.Client{env.LoginAs(alice), env.LoginAs(bob)}
		for _, client := range clients {
			client.CSRFToken()
		}
		for round := 0; round < 5; round++ {
			slug := "race-" + string(rune('a'+round))
			statuses := make([]int, len(clients))
			var group sync.WaitGroup
			start := make(chan struct{})
			for index, client := range clients {
				group.Add(1)
				go func() {
					defer group.Done()
					<-start
					statuses[index] = client.PostForm("/orgs/new/", url.Values{"name": {"Race"}, "slug": {slug}}).Status
				}()
			}
			close(start)
			group.Wait()
			redirected, refused := 0, 0
			for _, status := range statuses {
				switch status {
				case http.StatusSeeOther:
					redirected++
				case http.StatusUnprocessableEntity:
					refused++
				default:
					t.Fatalf("round %d statuses = %v", round, statuses)
				}
			}
			if redirected != 1 || refused != 1 {
				t.Fatalf("round %d statuses = %v, want one 303 and one 422", round, statuses)
			}
			if got := lifecycleCount(t, env, "SELECT count(*) FROM orgs_organizations WHERE slug = ?", slug); got != 1 {
				t.Fatalf("round %d: %d organizations with slug %s", round, got, slug)
			}
			if got := lifecycleCount(t, env,
				"SELECT count(*) FROM orgs_memberships m JOIN orgs_organizations o ON o.id = m.organization_id WHERE o.slug = ?", slug); got != 1 {
				t.Fatalf("round %d: %d memberships, want 1", round, got)
			}
		}
	})

	t.Run("S16 settings page and rename", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		carol := env.NewUser("carol")
		dave := env.NewUser("dave")
		acme := env.CreateOrganization(alice, "Acme", "acme")
		env.AddMember(acme, bob, orgs.RoleAdmin)
		env.AddMember(acme, carol, orgs.RoleMember)

		for _, member := range []*orgstest.User{alice, bob} {
			page := env.LoginAs(member).Get("/o/acme/settings/")
			if page.Status != http.StatusOK || page.Title() != "Settings" || page.H1() != "Settings" {
				t.Fatalf("%s settings = %d %q", member.Username, page.Status, page.Title())
			}
			form, ok := page.Form("/o/acme/settings/")
			if !ok || strings.Join(form.Fields, ",") != "name" || form.Values.Get("name") != "Acme" || form.Values.Get("csrf_token") == "" {
				t.Fatalf("%s rename form = %+v", member.Username, form)
			}
			if !page.Contains("Slug: acme") {
				t.Errorf("%s: the slug is not shown", member.Username)
			}
			for _, other := range page.Forms() {
				if other.Action != "/o/acme/settings/" && other.Action != "/o/acme/delete/" {
					t.Errorf("unexpected form %q", other.Action)
				}
				for _, field := range other.Fields {
					if field == "slug" {
						t.Errorf("the slug is editable in %q", other.Action)
					}
				}
			}
		}
		lifecycleRefused(t, env.LoginAs(carol).Get("/o/acme/settings/"), http.StatusForbidden, "permission_denied")
		lifecycleRefused(t, env.LoginAs(dave).Get("/o/acme/settings/"), http.StatusNotFound, "not_found")
		lifecycleRefused(t, env.Anonymous().Get("/o/acme/settings/"), http.StatusUnauthorized, "authentication_required")

		// Rename: owner and admin may, member may not.
		owner := env.LoginAs(alice)
		lifecycleRedirectsTo(t, owner.PostForm("/o/acme/settings/", url.Values{"name": {"  Acme Inc  "}}), "/o/acme/settings/")
		loaded, _ := lifecycleLoad(env, "acme")
		if loaded.Name != "Acme Inc" || loaded.Slug != "acme" {
			t.Fatalf("after owner rename = %+v", loaded)
		}
		lifecycleRedirectsTo(t, env.LoginAs(bob).PostForm("/o/acme/settings/", url.Values{"name": {"By Admin"}}), "/o/acme/settings/")
		if loaded, _ = lifecycleLoad(env, "acme"); loaded.Name != "By Admin" {
			t.Fatalf("after admin rename = %q", loaded.Name)
		}
		lifecycleRefused(t, env.LoginAs(carol).PostForm("/o/acme/settings/", url.Values{"name": {"By Member"}}), http.StatusForbidden, "permission_denied")
		lifecycleRefused(t, env.LoginAs(dave).PostForm("/o/acme/settings/", url.Values{"name": {"By Stranger"}}), http.StatusNotFound, "not_found")
		lifecycleRefused(t, env.Anonymous().PostForm("/o/acme/settings/", url.Values{"name": {"By Nobody"}}), http.StatusUnauthorized, "authentication_required")
		lifecycleRefused(t, owner.PostFormWithoutToken("/o/acme/settings/", url.Values{"name": {"No Token"}}), http.StatusForbidden, "csrf_failed")
		if loaded, _ = lifecycleLoad(env, "acme"); loaded.Name != "By Admin" {
			t.Fatalf("a refused POST renamed the organization to %q", loaded.Name)
		}
		// The new name shows on the home page and in the list; the URL stays.
		if page := owner.Get("/o/acme/"); page.H1() != "By Admin" {
			t.Fatalf("home = %q", page.H1())
		}
		// A slug field in the POST is ignored: slugs are immutable.
		lifecycleRedirectsTo(t, owner.PostForm("/o/acme/settings/", url.Values{"name": {"Acme"}, "slug": {"other"}}), "/o/acme/settings/")
		if loaded, _ = lifecycleLoad(env, "acme"); loaded.Slug != "acme" || lifecycleOrganizationExists(t, env, "other") {
			t.Fatalf("slug changed: %+v", loaded)
		}

		// Name validation is the same as creating.
		for name, tc := range map[string]struct{ value, message string }{
			"empty":    {"", "This field is required."},
			"blank":    {"   ", "This field is required."},
			"too long": {strings.Repeat("x", 101), "Ensure this value has at most 100 characters."},
		} {
			page := owner.PostForm("/o/acme/settings/", url.Values{"name": {tc.value}})
			lifecycleInvalid(t, page, "name", tc.message)
			if page.Title() != "Settings" || !page.Contains("Slug: acme") {
				t.Errorf("%s: re-rendered page lost its content", name)
			}
		}
		lifecycleRedirectsTo(t, owner.PostForm("/o/acme/settings/", url.Values{"name": {strings.Repeat("x", 100)}}), "/o/acme/settings/")
		if loaded, _ = lifecycleLoad(env, "acme"); loaded.Name != strings.Repeat("x", 100) {
			t.Fatalf("100-character name stored as %q", loaded.Name)
		}
		// The typed name stays in the form after an error.
		page := owner.PostForm("/o/acme/settings/", url.Values{"name": {strings.Repeat("y", 101)}})
		form, _ := page.Form("/o/acme/settings/")
		if form.Values.Get("name") != strings.Repeat("y", 101) {
			t.Errorf("rename form lost the typed name")
		}

		// HTMX.
		page = owner.PostFormHTMX("/o/acme/settings/", url.Values{"name": {"Hx"}})
		if page.Status != http.StatusNoContent || page.Header.Get("HX-Redirect") != "/o/acme/settings/" {
			t.Fatalf("htmx rename = %d %q", page.Status, page.Header.Get("HX-Redirect"))
		}
		page = owner.PostFormHTMX("/o/acme/settings/", url.Values{"name": {""}})
		if page.Status != http.StatusUnprocessableEntity || page.Contains("<h1>") || !page.Contains("This field is required.") {
			t.Fatalf("htmx rename error = %d", page.Status)
		}

		// A personal organization is renamed like any other (S3e leaves rename alone).
		personal := env.LoginAs(dave)
		lifecycleRedirectsTo(t, personal.PostForm("/o/dave/settings/", url.Values{"name": {"Dave's Space"}}), "/o/dave/settings/")
		if loaded, _ = lifecycleLoad(env, "dave"); loaded.Name != "Dave's Space" || !loaded.IsPersonal() {
			t.Fatalf("personal rename = %+v", loaded)
		}
	})

	t.Run("S17 the delete form appears only for an owner of a non-personal organization", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		acme := env.CreateOrganization(alice, "Acme", "acme")
		env.AddMember(acme, bob, orgs.RoleAdmin)

		page := env.LoginAs(alice).Get("/o/acme/settings/")
		form, ok := page.Form("/o/acme/delete/")
		if !ok || strings.Join(form.Fields, ",") != "confirm" || form.Submit != "Delete organization" || form.Values.Get("csrf_token") == "" {
			t.Fatalf("owner delete form = %+v, %v", form, ok)
		}
		if _, ok := env.LoginAs(bob).Get("/o/acme/settings/").Form("/o/acme/delete/"); ok {
			t.Error("an admin sees the delete form")
		}
		if _, ok := env.LoginAs(alice).Get("/o/alice/settings/").Form("/o/alice/delete/"); ok {
			t.Error("a personal organization shows the delete form")
		}
		if page := env.LoginAs(alice).Get("/o/alice/settings/"); page.Status != http.StatusOK {
			t.Errorf("personal settings = %d", page.Status)
		}
	})

	t.Run("S17 delete", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		carol := env.NewUser("carol")
		dave := env.NewUser("dave")
		acme := env.CreateOrganization(alice, "Acme", "acme")
		env.AddMember(acme, bob, orgs.RoleAdmin)
		env.AddMember(acme, carol, orgs.RoleMember)
		other := env.CreateOrganization(alice, "Other", "other")
		exec(t, env, "INSERT INTO orgs_invitations (id, organization_id, email, role, token_hash, invited_by_id, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			"11111111-1111-4111-8111-111111111111", acme.ID, "x@example.com", "member", "hash-acme", alice.ID, acme.CreatedAt, acme.CreatedAt.AddDate(0, 0, 7))
		exec(t, env, "INSERT INTO orgs_invitations (id, organization_id, email, role, token_hash, invited_by_id, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			"22222222-2222-4222-8222-222222222222", other.ID, "y@example.com", "member", "hash-other", alice.ID, acme.CreatedAt, acme.CreatedAt.AddDate(0, 0, 7))
		owner := env.LoginAs(alice)
		valid := url.Values{"confirm": {"acme"}}

		// Permission first (403), whatever the confirmation says.
		lifecycleRefused(t, env.LoginAs(bob).PostForm("/o/acme/delete/", valid), http.StatusForbidden, "permission_denied")
		lifecycleRefused(t, env.LoginAs(carol).PostForm("/o/acme/delete/", valid), http.StatusForbidden, "permission_denied")
		lifecycleRefused(t, env.LoginAs(dave).PostForm("/o/acme/delete/", valid), http.StatusNotFound, "not_found")
		lifecycleRefused(t, env.Anonymous().PostForm("/o/acme/delete/", valid), http.StatusUnauthorized, "authentication_required")
		lifecycleRefused(t, owner.PostFormWithoutToken("/o/acme/delete/", valid), http.StatusForbidden, "csrf_failed")
		if !lifecycleOrganizationExists(t, env, "acme") {
			t.Fatal("a refused delete removed the organization")
		}
		if page := owner.Get("/o/acme/delete/"); page.Status == http.StatusOK {
			t.Fatalf("GET /o/acme/delete/ = %d, delete must be POST only", page.Status)
		}

		// Confirmation must equal the slug.
		for name, values := range map[string]url.Values{
			"empty":         {"confirm": {""}},
			"missing":       {},
			"the name":      {"confirm": {"Acme"}},
			"another slug":  {"confirm": {"other"}},
			"upper case":    {"confirm": {"ACME"}},
			"with a suffix": {"confirm": {"acme "}},
		} {
			page := owner.PostForm("/o/acme/delete/", values)
			lifecycleInvalid(t, page, "confirm", "Type the organization's slug to confirm.")
			if page.Title() != "Settings" || !lifecycleOrganizationExists(t, env, "acme") {
				t.Errorf("%s: page %q, organization still there: %v", name, page.Title(), lifecycleOrganizationExists(t, env, "acme"))
			}
		}
		if lifecycleCount(t, env, "SELECT count(*) FROM orgs_memberships WHERE organization_id = ?", acme.ID) != 3 {
			t.Fatal("a refused delete removed memberships")
		}

		// Success: the last-used organization is cleared, rows cascade.
		owner.Get("/o/acme/")
		lifecycleRedirectsTo(t, owner.PostForm("/o/acme/delete/", valid), "/orgs/")
		if lifecycleOrganizationExists(t, env, "acme") {
			t.Fatal("the organization survived")
		}
		if got := lifecycleCount(t, env, "SELECT count(*) FROM orgs_memberships WHERE organization_id = ?", acme.ID); got != 0 {
			t.Errorf("%d memberships survived", got)
		}
		if got := lifecycleCount(t, env, "SELECT count(*) FROM orgs_invitations WHERE organization_id = ?", acme.ID); got != 0 {
			t.Errorf("%d invitations survived", got)
		}
		if got := lifecycleCount(t, env, "SELECT count(*) FROM orgs_invitations WHERE organization_id = ?", other.ID); got != 1 {
			t.Errorf("another organization's invitations = %d, want untouched", got)
		}
		if !lifecycleOrganizationExists(t, env, "other") || lifecycleCount(t, env, "SELECT count(*) FROM auth_users WHERE id IN (?, ?, ?)", alice.ID, bob.ID, carol.ID) != 3 {
			t.Error("the delete reached beyond the organization")
		}
		for _, member := range []*orgstest.User{alice, bob, carol} {
			lifecycleRefused(t, env.LoginAs(member).Get("/o/acme/"), http.StatusNotFound, "not_found")
		}
		if page := owner.Get("/orgs/"); hasLink(page, "Acme") {
			t.Error("the deleted organization is still listed")
		}
		// GET / no longer points at the deleted organization.
		lifecycleRedirectsTo(t, owner.Get("/"), "/o/alice/")
		// The slug can be reused afterwards.
		lifecycleRedirectsTo(t, owner.PostForm("/orgs/new/", url.Values{"name": {"Acme Again"}, "slug": {"acme"}}), "/o/acme/")

		// HTMX.
		env.CreateOrganization(alice, "Hx", "hx")
		page := owner.PostFormHTMX("/o/hx/delete/", url.Values{"confirm": {"nope"}})
		if page.Status != http.StatusUnprocessableEntity || page.Contains("<h1>") || !page.Contains("Type the organization&#39;s slug to confirm.") && !page.Contains("Type the organization's slug to confirm.") {
			t.Fatalf("htmx delete error = %d %q", page.Status, page.Body)
		}
		page = owner.PostFormHTMX("/o/hx/delete/", url.Values{"confirm": {"hx"}})
		if page.Status != http.StatusNoContent || page.Header.Get("HX-Redirect") != "/orgs/" {
			t.Fatalf("htmx delete = %d %q", page.Status, page.Header.Get("HX-Redirect"))
		}
	})

	t.Run("S17 a personal organization cannot be deleted", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		owner := env.LoginAs(alice)
		personal := env.PersonalOrganization(alice)
		for name, values := range map[string]url.Values{
			"right confirmation": {"confirm": {"alice"}},
			"no confirmation":    {},
			"wrong confirmation": {"confirm": {"bob"}},
		} {
			page := owner.PostForm("/o/alice/delete/", values)
			lifecycleInvalid(t, page, "", "A personal organization cannot be deleted.")
			if !lifecycleOrganizationExists(t, env, "alice") {
				t.Fatalf("%s: the personal organization was deleted", name)
			}
		}
		// Even a second owner (S3e leaves inviting unchanged) cannot delete it.
		env.AddMember(personal, bob, orgs.RoleOwner)
		page := env.LoginAs(bob).PostForm("/o/alice/delete/", url.Values{"confirm": {"alice"}})
		lifecycleInvalid(t, page, "", "A personal organization cannot be deleted.")
		// A member or admin of it gets the permission refusal first.
		carol := env.NewUser("carol")
		env.AddMember(personal, carol, orgs.RoleAdmin)
		lifecycleRefused(t, env.LoginAs(carol).PostForm("/o/alice/delete/", url.Values{"confirm": {"alice"}}), http.StatusForbidden, "permission_denied")
		if got := lifecycleCount(t, env, "SELECT count(*) FROM orgs_memberships WHERE organization_id = ?", personal.ID); got != 3 {
			t.Fatalf("memberships = %d, want 3", got)
		}
	})

	t.Run("S17 two deletes at once: one succeeds, the other is a 404", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		acme := env.CreateOrganization(alice, "Acme", "acme")
		env.AddMember(acme, bob, orgs.RoleOwner)
		clients := []*orgstest.Client{env.LoginAs(alice), env.LoginAs(bob)}
		for _, client := range clients {
			client.CSRFToken()
		}
		statuses := make([]int, len(clients))
		var group sync.WaitGroup
		start := make(chan struct{})
		for index, client := range clients {
			group.Add(1)
			go func() {
				defer group.Done()
				<-start
				statuses[index] = client.PostForm("/o/acme/delete/", url.Values{"confirm": {"acme"}}).Status
			}()
		}
		close(start)
		group.Wait()
		redirected, missing := 0, 0
		for _, status := range statuses {
			switch status {
			case http.StatusSeeOther:
				redirected++
			case http.StatusNotFound:
				missing++
			default:
				t.Fatalf("statuses = %v", statuses)
			}
		}
		if redirected != 1 || missing != 1 || lifecycleOrganizationExists(t, env, "acme") {
			t.Fatalf("statuses = %v, organization exists = %v", statuses, lifecycleOrganizationExists(t, env, "acme"))
		}
	})

	t.Run("a superuser who is not a member gets nothing from any lifecycle page", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		root := env.NewSuperuser("root")
		env.CreateOrganization(alice, "Acme", "acme")
		browser := env.LoginAs(root)
		lifecycleRefused(t, browser.Get("/o/acme/settings/"), http.StatusNotFound, "not_found")
		lifecycleRefused(t, browser.PostForm("/o/acme/settings/", url.Values{"name": {"Hijack"}}), http.StatusNotFound, "not_found")
		lifecycleRefused(t, browser.PostForm("/o/acme/delete/", url.Values{"confirm": {"acme"}}), http.StatusNotFound, "not_found")
		if page := browser.Get("/orgs/"); hasLink(page, "Acme") {
			t.Error("a superuser's list shows an organization they are not a member of")
		}
	})

	t.Run("store: rename and delete", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		ctx := context.Background()
		acme := env.CreateOrganization(alice, "Acme", "acme")
		if err := env.Store.RenameOrganization(ctx, acme.ID, "Renamed"); err != nil {
			t.Fatal(err)
		}
		if loaded, _ := lifecycleLoad(env, "acme"); loaded.Name != "Renamed" {
			t.Fatalf("name = %q", loaded.Name)
		}
		missing := "99999999-9999-4999-8999-999999999999"
		if err := env.Store.RenameOrganization(ctx, missing, "x"); err != orgs.ErrNotFound {
			t.Fatalf("rename missing = %v, want ErrNotFound", err)
		}
		if err := env.Store.DeleteOrganization(ctx, missing); err != orgs.ErrNotFound {
			t.Fatalf("delete missing = %v, want ErrNotFound", err)
		}
		personal := env.PersonalOrganization(alice)
		if err := env.Store.DeleteOrganization(ctx, personal.ID); err != orgs.ErrPersonalDelete {
			t.Fatalf("delete personal = %v, want ErrPersonalDelete", err)
		}
		if !lifecycleOrganizationExists(t, env, "alice") {
			t.Fatal("the personal organization was deleted")
		}
		if err := env.Store.DeleteOrganization(ctx, acme.ID); err != nil {
			t.Fatal(err)
		}
		if err := env.Store.DeleteOrganization(ctx, acme.ID); err != orgs.ErrNotFound {
			t.Fatalf("delete twice = %v, want ErrNotFound", err)
		}
	})
}

func lifecycleLoad(env *orgstest.Env, slug string) (orgs.Organization, error) {
	found, err := env.Store.OrganizationBySlug(context.Background(), slug)
	if err != nil {
		return orgs.Organization{}, err
	}
	return *found, nil
}

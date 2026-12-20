package view

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

func TestMemberTableRendersOneMarkedRowPerMemberWithItsControls(t *testing.T) {
	var out bytes.Buffer
	err := MemberTable(MemberTableData{Rows: []MemberRow{
		{
			TestID: "member-alice", Username: "alice", Email: "alice@example.com",
			Role: "owner", Joined: "2026-03-05",
		},
		{
			TestID: "member-b<ob>", Username: "b<ob>", Email: "bob&sons@example.com",
			Role: "member", Joined: "2026-12-31",
			Actions: []templ.Component{Link("/o/acme/x/", "Do it"), Link("/o/acme/y/", "Or this")},
		},
	}}).Render(context.Background(), &out)
	if err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, fragment := range []string{
		"<table class=\"gd-table gd-member-table\">",
		"<th scope=\"col\">Username</th>",
		"<th scope=\"col\">Email</th>",
		"<th scope=\"col\">Role</th>",
		"<th scope=\"col\">Joined</th>",
		"<th scope=\"col\">Actions</th>",
		"<tr data-testid=\"member-alice\">",
		"<th scope=\"row\">alice</th>",
		"<td>alice@example.com</td>",
		"<td>owner</td>",
		"<td>2026-03-05</td>",
		// Values are escaped, in attributes and in text.
		"<tr data-testid=\"member-b&lt;ob&gt;\">",
		"<th scope=\"row\">b&lt;ob&gt;</th>",
		"<td>bob&amp;sons@example.com</td>",
		"<a href=\"/o/acme/x/\">Do it</a>",
		"<a href=\"/o/acme/y/\">Or this</a>",
	} {
		if !strings.Contains(html, fragment) {
			t.Errorf("member table %q does not contain %q", html, fragment)
		}
	}
	if got := strings.Count(html, "<tr data-testid="); got != 2 {
		t.Errorf("rows = %d, want 2", got)
	}
	if strings.Index(html, "member-alice") > strings.Index(html, "member-b") {
		t.Error("rows are not in the order given")
	}
}

func TestMemberTableWithoutRowsStillRendersItsHeader(t *testing.T) {
	var out bytes.Buffer
	if err := MemberTable(MemberTableData{}).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, "<th scope=\"col\">Username</th>") || strings.Contains(html, "<tr data-testid=") {
		t.Errorf("empty member table = %q", html)
	}
}

func TestMemberRoleFormPostsOneSelectAndOneButtonWithTheToken(t *testing.T) {
	var out bytes.Buffer
	err := MemberRoleForm(MemberRoleFormData{
		Action:    "/o/acme/members/42/role/",
		CSRFToken: "token-value",
		Field:     "role",
		Label:     "Role of \"al\"",
		Options: []MemberRoleOption{
			{Value: "owner", Label: "owner"},
			{Value: "admin", Label: "admin", Selected: true},
			{Value: "member", Label: "member"},
		},
		SubmitLabel: "Change role",
	}).Render(context.Background(), &out)
	if err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, fragment := range []string{
		"method=\"post\"",
		"action=\"/o/acme/members/42/role/\"",
		"name=\"csrf_token\" value=\"token-value\"",
		"<select name=\"role\" aria-label=\"Role of &#34;al&#34;\">",
		"<option value=\"owner\">owner</option>",
		"<option value=\"admin\" selected>admin</option>",
		"<option value=\"member\">member</option>",
		"<button type=\"submit\">Change role</button>",
	} {
		if !strings.Contains(html, fragment) {
			t.Errorf("role form %q does not contain %q", html, fragment)
		}
	}
	if strings.Count(html, " selected") != 1 {
		t.Errorf("exactly one option must be selected: %q", html)
	}
	if strings.Contains(html, "hx-post") {
		t.Error("a role form must post like a plain browser form")
	}
}

package view

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func renderInvitationComponent(t *testing.T, render func(*bytes.Buffer) error) string {
	t.Helper()
	var out bytes.Buffer
	if err := render(&out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestInvitationFormPostsEmailAndRoleWithTheToken(t *testing.T) {
	html := renderInvitationComponent(t, func(out *bytes.Buffer) error {
		return InvitationForm(InvitationFormData{
			Action:    "/o/acme/invitations/",
			CSRFToken: "token-value",
			Email:     "a\"b@example.com",
			Role:      "admin",
			Roles: []InvitationRoleOption{
				{Value: "member", Label: "Member"}, {Value: "admin", Label: "Admin"},
			},
		}).Render(context.Background(), out)
	})
	for _, fragment := range []string{
		"action=\"/o/acme/invitations/\"",
		"method=\"post\"",
		"name=\"csrf_token\" value=\"token-value\"",
		"name=\"email\"",
		"type=\"email\"",
		"value=\"a&#34;b@example.com\"",
		"<select",
		"<option value=\"member\">Member</option>",
		"<option value=\"admin\" selected>Admin</option>",
		"<button type=\"submit\">Send invitation</button>",
	} {
		if !strings.Contains(html, fragment) {
			t.Errorf("form %q does not contain %q", html, fragment)
		}
	}
	for _, absent := range []string{"hx-post", "gd-field-errors", "aria-invalid"} {
		if strings.Contains(html, absent) {
			t.Errorf("an error-free plain form contains %q", absent)
		}
	}
}

func TestInvitationFormShowsFieldErrorsUnderTheirFields(t *testing.T) {
	html := renderInvitationComponent(t, func(out *bytes.Buffer) error {
		return InvitationForm(InvitationFormData{
			Action:      "/o/acme/invitations/",
			EmailErrors: []string{"Enter a valid email address."},
			RoleErrors:  []string{"Select a valid role."},
			Roles:       []InvitationRoleOption{{Value: "member", Label: "Member"}},
		}).Render(context.Background(), out)
	})
	for _, fragment := range []string{
		"<ul class=\"gd-field-errors\" id=\"email-error\"><li>Enter a valid email address.</li></ul>",
		"<ul class=\"gd-field-errors\" id=\"role-error\"><li>Select a valid role.</li></ul>",
		"aria-describedby=\"email-error\"",
		"aria-describedby=\"role-error\"",
	} {
		if !strings.Contains(html, fragment) {
			t.Errorf("form %q does not contain %q", html, fragment)
		}
	}
}

func TestInvitationTableListsEveryRowWithARevokeForm(t *testing.T) {
	html := renderInvitationComponent(t, func(out *bytes.Buffer) error {
		return InvitationTable(InvitationTableData{Rows: []InvitationRow{{
			Email: "<ana>@example.com", Role: "admin", InvitedBy: "olive", Expires: "2026-12-27",
			Revoke: ActionFormData{Action: "/o/acme/invitations/1/revoke/", CSRFToken: "t", Label: "Revoke"},
		}}}).Render(context.Background(), out)
	})
	for _, fragment := range []string{
		"<table",
		"data-testid=\"invitation-&lt;ana&gt;@example.com\"",
		"<td>&lt;ana&gt;@example.com</td>",
		"<td>admin</td>",
		"<td>olive</td>",
		"<td>2026-12-27</td>",
		"action=\"/o/acme/invitations/1/revoke/\"",
		"name=\"csrf_token\" value=\"t\"",
		"<button type=\"submit\" aria-label=\"Revoke invitation for &lt;ana&gt;@example.com\">Revoke</button>",
	} {
		if !strings.Contains(html, fragment) {
			t.Errorf("table %q does not contain %q", html, fragment)
		}
	}
}

func TestInvitationTableWithoutRowsSaysSo(t *testing.T) {
	html := renderInvitationComponent(t, func(out *bytes.Buffer) error {
		return InvitationTable(InvitationTableData{}).Render(context.Background(), out)
	})
	if !strings.Contains(html, "No pending invitations.") || strings.Contains(html, "<table") {
		t.Errorf("empty table renders %q", html)
	}
}

func TestInvitationLinkMarksTheLinkAndEscapesIt(t *testing.T) {
	html := renderInvitationComponent(t, func(out *bytes.Buffer) error {
		return InvitationLink("/invitations/abc_-DEF/").Render(context.Background(), out)
	})
	for _, fragment := range []string{
		"data-testid=\"invitation-link\"",
		"href=\"/invitations/abc_-DEF/\"",
		">/invitations/abc_-DEF/</a>",
		"Copy this link now. It is shown only once.",
	} {
		if !strings.Contains(html, fragment) {
			t.Errorf("link %q does not contain %q", html, fragment)
		}
	}
	unsafe := renderInvitationComponent(t, func(out *bytes.Buffer) error {
		return InvitationLink("javascript:alert(1)").Render(context.Background(), out)
	})
	if strings.Contains(unsafe, "href=\"javascript:") {
		t.Errorf("an unsafe URL became a live href: %q", unsafe)
	}
}

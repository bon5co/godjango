package view

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestListRendersOneItemPerComponent(t *testing.T) {
	var out bytes.Buffer
	if err := List(Link("/a/", "A"), Link("/b/?x=1&y=2", "B & C")).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, fragment := range []string{
		"<ul class=\"gd-list\">",
		"<li>",
		"<a href=\"/a/\">A</a>",
		"B &amp; C",
	} {
		if !strings.Contains(html, fragment) {
			t.Errorf("list %q does not contain %q", html, fragment)
		}
	}
	if got := strings.Count(html, "<li>"); got != 2 {
		t.Errorf("items = %d, want 2", got)
	}
}

func TestActionFormPostsOneButtonWithTheTokenAndHiddenValues(t *testing.T) {
	var out bytes.Buffer
	err := ActionForm(ActionFormData{
		Action:    "/o/acme/members/42/remove/",
		CSRFToken: "token-value",
		Label:     "Remove",
		Hidden:    []HiddenField{{Name: "role", Value: "a\"b"}},
	}).Render(context.Background(), &out)
	if err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, fragment := range []string{
		"method=\"post\"",
		"action=\"/o/acme/members/42/remove/\"",
		"name=\"csrf_token\" value=\"token-value\"",
		"name=\"role\" value=\"a&#34;b\"",
		"<button type=\"submit\">Remove</button>",
	} {
		if !strings.Contains(html, fragment) {
			t.Errorf("action form %q does not contain %q", html, fragment)
		}
	}
	if strings.Contains(html, "hx-post") {
		t.Error("an action form must post like a plain browser form")
	}
}

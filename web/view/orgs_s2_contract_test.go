package view

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestLinkWithNoteRendersTheLinkThenTheNoteAndEscapesBoth(t *testing.T) {
	var out bytes.Buffer
	if err := LinkWithNote("/o/acme/", "Acme & <Co>", "owner").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	link := strings.Index(html, "<a href=\"/o/acme/\">Acme &amp; &lt;Co&gt;</a>")
	note := strings.Index(html, "<span class=\"gd-note\">owner</span>")
	if link < 0 || note < 0 || note < link {
		t.Fatalf("LinkWithNote = %q, want the escaped link followed by the note", html)
	}
}

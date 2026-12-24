package orgstest_test

import (
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

// keepFormsPage has one form per rule of what a browser submits. The expected
// values are those of a browser's FormData for this very markup.
const keepFormsPage = "testdata/forms.html"

func TestFormsHoldWhatABrowserSends(t *testing.T) {
	markup, err := os.ReadFile(keepFormsPage)
	if err != nil {
		t.Fatal(err)
	}
	page := &orgstest.Page{T: t, Body: string(markup)}
	want := map[string]struct {
		values url.Values
		fields string
	}{
		"/select": {url.Values{
			"marked": {"b"}, "unmarked": {"a"}, "text": {"Two words"}, "empty": {""},
			"twice": {"c"}, "skips": {"b"}, "grouped": {"c"},
			"many": {"a", "c"},
		}, ""},
		"/textarea": {url.Values{
			"note": {"first <b> & \"quoted\"\r\n\r\n  indented\r\n"}, "blank": {""},
		}, ""},
		"/checks": {url.Values{
			"ticked": {"on"}, "valued": {"yes"}, "many": {"1", "3"}, "colour": {"blue"}, "size": {""},
			"both": {"0", "1"},
		}, "ticked,clear,valued,unvalued,many,many,many,colour,colour,colour,size,shape,shape,both"},
		"/disabled": {url.Values{
			"kept": {"k"}, "inlegend": {"l"},
		}, "off,box,inside,inlegend,second,kept"},
		"/buttons": {url.Values{"action": {"save"}, "query": {"q"}, "upload": {""}}, "reset,press,query,go,upload"},
	}
	for action, test := range want {
		form, ok := page.Form(action)
		if !ok {
			t.Fatalf("no form %s", action)
		}
		if !reflect.DeepEqual(form.Values, test.values) {
			t.Errorf("%s sends %q, want %q", action, form.Values.Encode(), test.values.Encode())
		}
		if got := strings.Join(form.Fields, ","); got != test.fields {
			t.Errorf("%s fields = %q, want %q", action, got, test.fields)
		}
	}
}

func TestParserKeepsTextElementsAsText(t *testing.T) {
	page := &orgstest.Page{T: t, Body: "<html><head><TITLE>A &amp; B</title></head><body>" +
		"<textarea>\nİ <p>not</p> &lt;x&gt;</TextArea><p>after</p></body></html>"}
	if page.Title() != "A & B" {
		t.Errorf("title = %q", page.Title())
	}
	if len(page.Document().FindTag("p")) != 1 {
		t.Errorf("elements inside a textarea: %d", len(page.Document().FindTag("p")))
	}
	if got := page.Document().First("textarea").Text(); got != "İ <p>not</p> <x>" {
		t.Errorf("textarea = %q", got)
	}
}

package orgs

import (
	"context"
	"strings"
	"testing"
)

func TestValidSlug(t *testing.T) {
	long50 := strings.Repeat("a", 50)
	for _, test := range []struct {
		slug string
		want bool
	}{
		{"a", true},
		{"0", true},
		{"acme", true},
		{"acme-corp", true},
		{"a-b-c", true},
		{"a--b", true},
		{"9lives", true},
		{long50, true},
		{"a" + strings.Repeat("-", 48) + "b", true},
		{"", false},
		{"-", false},
		{"-acme", false},
		{"acme-", false},
		{"Acme", false},
		{"acme corp", false},
		{"acme_corp", false},
		{"acme.corp", false},
		{"acme/corp", false},
		{"é", false},
		{"山田", false},
		{long50 + "a", false},
		{"acme\n", false},
		{"a\nb", false},
	} {
		if got := ValidSlug(test.slug); got != test.want {
			t.Errorf("ValidSlug(%q) = %v, want %v", test.slug, got, test.want)
		}
	}
}

func TestSlugFromName(t *testing.T) {
	for _, test := range []struct {
		name string
		in   string
		want string
	}{
		{"spec example one", "Acme Corp", "acme-corp"},
		{"spec example two, username", "alice", "alice"},
		{"spec example three, nothing usable", "山田", "org"},
		{"empty", "", "org"},
		{"only punctuation", " --- !!! ", "org"},
		{"runs collapse to one hyphen", "a  --  b", "a-b"},
		{"leading and trailing separators trimmed", "  --Acme!!  ", "acme"},
		{"digits kept", "Team 42", "team-42"},
		{"underscore is a separator", "snake_case_name", "snake-case-name"},
		{"NFKC folds fullwidth letters", "Ａｃｍｅ　Ｃｏｒｐ", "acme-corp"},
		{"NFKC folds ligatures", "ﬁnance", "finance"},
		{"NFKC folds superscripts", "x² team", "x2-team"},
		{"accents are not stripped, they separate", "café", "caf"},
		{"mixed scripts keep the ascii", "山田 Taro", "taro"},
		{"exactly 50 characters is kept", strings.Repeat("a", 50), strings.Repeat("a", 50)},
		{"longer than 50 is cut to 50", strings.Repeat("a", 60), strings.Repeat("a", 50)},
		{
			"cut that lands on a hyphen is trimmed again",
			strings.Repeat("a", 49) + "-bbb",
			strings.Repeat("a", 49),
		},
		{
			"cut that lands after the hyphen keeps the letter",
			strings.Repeat("a", 48) + "-bbb",
			strings.Repeat("a", 48) + "-b",
		},
		{"email style username", "alice@example.com", "alice-example-com"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := SlugFromName(test.in)
			if got != test.want {
				t.Fatalf("SlugFromName(%q) = %q, want %q", test.in, got, test.want)
			}
			if !ValidSlug(got) {
				t.Fatalf("SlugFromName(%q) = %q is not a valid slug", test.in, got)
			}
		})
	}
}

func TestUniqueSlug(t *testing.T) {
	takenSet := func(slugs ...string) func(context.Context, string) (bool, error) {
		set := make(map[string]bool, len(slugs))
		for _, slug := range slugs {
			set[slug] = true
		}
		return func(_ context.Context, slug string) (bool, error) { return set[slug], nil }
	}
	long50 := strings.Repeat("a", 50)
	for _, test := range []struct {
		name  string
		base  string
		taken []string
		want  string
	}{
		{"free slug is returned as is", "acme", nil, "acme"},
		{"spec example: alice taken becomes alice-2", "alice", []string{"alice"}, "alice-2"},
		{"lowest free suffix, not the next after the highest", "alice", []string{"alice", "alice-3"}, "alice-2"},
		{"skips taken suffixes", "alice", []string{"alice", "alice-2", "alice-3"}, "alice-4"},
		{"suffix goes past single digits", "a", append([]string{"a"}, numbered("a", 2, 10)...), "a-11"},
		{
			"a 50 character base is cut to leave room for the suffix",
			long50, []string{long50},
			strings.Repeat("a", 48) + "-2",
		},
		{
			"the cut grows with the suffix digits",
			long50, append([]string{long50}, numbered(strings.Repeat("a", 48), 2, 9)...),
			strings.Repeat("a", 47) + "-10",
		},
		{
			"a shorter base is not cut when the suffix fits",
			strings.Repeat("a", 47), []string{strings.Repeat("a", 47)},
			strings.Repeat("a", 47) + "-2",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := UniqueSlug(context.Background(), test.base, takenSet(test.taken...))
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("UniqueSlug(%q) = %q, want %q", test.base, got, test.want)
			}
			if !ValidSlug(got) {
				t.Fatalf("%q is not a valid slug", got)
			}
		})
	}
}

func numbered(base string, from, to int) []string {
	var slugs []string
	for suffix := from; suffix <= to; suffix++ {
		slugs = append(slugs, base+"-"+itoa(suffix))
	}
	return slugs
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for ; value > 0; value /= 10 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
	}
	return string(digits)
}

func TestCleanName(t *testing.T) {
	for _, test := range []struct {
		name       string
		in         string
		wantName   string
		wantErrors []string
	}{
		{"plain", "Acme Corp", "Acme Corp", nil},
		{"trimmed", "  Acme  ", "Acme", nil},
		{"empty", "", "", []string{"This field is required."}},
		{"whitespace only", " \t\n ", "", []string{"This field is required."}},
		{"NUL inside", "A\x00B", "A\x00B", []string{"Null characters are not allowed."}},
		{"NUL only", "\x00", "\x00", []string{"Null characters are not allowed."}},
		{"exactly 100 characters", strings.Repeat("a", 100), strings.Repeat("a", 100), nil},
		{"101 characters", strings.Repeat("a", 101), strings.Repeat("a", 101), []string{"Ensure this value has at most 100 characters."}},
		{"100 multibyte characters", strings.Repeat("山", 100), strings.Repeat("山", 100), nil},
		{"101 multibyte characters", strings.Repeat("山", 101), strings.Repeat("山", 101), []string{"Ensure this value has at most 100 characters."}},
		{"padding does not count towards the limit", " " + strings.Repeat("a", 100) + " ", strings.Repeat("a", 100), nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			name, problems := CleanName(test.in)
			if name != test.wantName {
				t.Errorf("name = %q, want %q", name, test.wantName)
			}
			if strings.Join(problems, "|") != strings.Join(test.wantErrors, "|") {
				t.Errorf("errors = %v, want %v", problems, test.wantErrors)
			}
		})
	}
}

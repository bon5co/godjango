package management_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/bon5co/godjango/management"
)

// turnReturns runs startapp authors on a project with this apps.go and gives
// the entries of each return statement of the result, in the order they stand.
func turnReturns(t *testing.T, apps string) [][]string {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		".godjango": "module=bookshelf\nframework=github.com/bon5co/godjango@v1.0.0\n",
		"go.mod":    "module bookshelf\n\ngo 1.26.12\n",
		"internal/project/apps.go": `package project

import (
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/books"
	"bookshelf/apps/aardvarks"
)

` + apps,
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := (management.Scaffolder{}).StartApp(root, "authors"); err != nil {
		t.Fatal(err)
	}
	edited, err := os.ReadFile(filepath.Join(root, "internal", "project", "apps.go"))
	if err != nil {
		t.Fatal(err)
	}
	var returns [][]string
	for _, line := range regexp.MustCompile(`(?m)^\s*return .*$`).FindAllString(string(edited), -1) {
		returns = append(returns, regexp.MustCompile(`aardvarks|authors|books|auth\.`).FindAllString(line, -1))
	}
	return returns
}

func TestStartAppOrdersEveryListOfAFunctionThatDoesNotEndInReturn(t *testing.T) {
	for name, test := range map[string]struct {
		apps string
		want [][]string
	}{
		"a switch: before the first that sorts after, else at the end": {
			apps: `func Apps() []gdproject.App {
	switch mode {
	case 1:
		return []gdproject.App{auth.App, aardvarks.New(), books.New()}
	case 2:
		return []gdproject.App{auth.App, aardvarks.New()}
	default:
		return []gdproject.App{}
	}
}
`,
			want: [][]string{{"auth.", "aardvarks", "authors", "books"}, {"auth.", "aardvarks", "authors"}, {"authors"}},
		},
		"if and else: what is not a list gets it at the end": {
			apps: `func Apps() []gdproject.App {
	base := []gdproject.App{auth.App}
	if short {
		return base
	} else if long {
		return append(base, books.New())
	} else {
		return []gdproject.App{books.New(), aardvarks.New()}
	}
}
`,
			want: [][]string{{"authors"}, {"books", "authors"}, {"authors", "books", "aardvarks"}},
		},
		"a function that ends in a return keeps its other returns": {
			apps: `func Apps() []gdproject.App {
	if short {
		return []gdproject.App{auth.App, books.New()}
	}
	return []gdproject.App{auth.App, books.New()}
}
`,
			want: [][]string{{"auth.", "books"}, {"auth.", "authors", "books"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := turnReturns(t, test.apps)
			if !slices.EqualFunc(got, test.want, slices.Equal[[]string]) {
				t.Errorf("the returns name %v, want %v", got, test.want)
			}
		})
	}
}

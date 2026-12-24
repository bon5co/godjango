package management

import (
	"reflect"
	"strings"
	"testing"
)

// Flags alone test ./..., a package is used as given, and the value of a flag is
// not a package.
func TestCLIUnitTestPackagesAndFlags(t *testing.T) {
	switches := []string{"-v", "-race", "-short", "-json", "-cover", "-failfast", "-benchmem", "-c",
		"-n", "-x", "-a", "-work", "-trimpath", "-msan", "-asan", "-fullpath", "-linkshared", "-modcacherw"}
	// After a switch the next argument is a package.
	for _, name := range switches {
		for _, form := range []string{name, "-" + name} {
			args := []string{form, "example.com/bookshelf/books"}
			want := append([]string{"test"}, args...)
			if got := UnitTestArguments(args); !reflect.DeepEqual(got, want) {
				t.Errorf("UnitTestArguments(%q) = %q, want %q", args, got, want)
			}
		}
	}
	for _, test := range []struct{ args, want string }{
		// The next argument belongs to any other flag.
		{"-run TestBook", "test ./... -run TestBook"},
		{"--run TestBook", "test ./... --run TestBook"},
		{"-coverpkg ./... -count 1", "test ./... -coverpkg ./... -count 1"},
		{"-run", "test ./... -run"},
		// Written with "=" a flag stands alone.
		{"-run=TestBook ./books", "test -run=TestBook ./books"},
		{"-count=1", "test ./... -count=1"},
		{"-buildvcs=false ./books", "test -buildvcs=false ./books"},
		{"--tags=integration", "test ./... --tags=integration"},
		// A package anywhere among the flags is enough.
		{"./books -v", "test ./books -v"},
		{"-v -run TestBook ./books ./music", "test -v -run TestBook ./books ./music"},
		// go test wants -C first.
		{"-C apps -v", "test -C apps ./... -v"},
		{"-C=apps -v", "test -C=apps ./... -v"},
		{"-C apps ./books", "test -C apps ./books"},
		{"-C", "test ./... -C"},
		// Nothing after -args is looked at, or changed.
		{"-args ./books", "test ./... -args ./books"},
		{"--args -- ./books", "test ./... --args -- ./books"},
		{"-v -args -run x", "test ./... -v -args -run x"},
		{"./books -args -v", "test ./books -args -v"},
		// Only the first "--" is GoDjango's.
		{"-- -run TestBook", "test ./... -run TestBook"},
		{"-v -- --", "test ./... -v --"},
	} {
		want := strings.Fields(test.want)
		if got := UnitTestArguments(strings.Fields(test.args)); !reflect.DeepEqual(got, want) {
			t.Errorf("UnitTestArguments(%q) = %q, want %q", test.args, got, want)
		}
	}
}

// Windows runs only a file whose name ends in .exe.
func TestCLITemporaryProgramName(t *testing.T) {
	for goos, want := range map[string]string{
		"windows": "godjango-manage-*.exe",
		"linux":   "godjango-manage-*",
		"darwin":  "godjango-manage-*",
	} {
		if got := programPattern(goos); got != want {
			t.Errorf("programPattern(%q) = %q, want %q", goos, got, want)
		}
	}
}

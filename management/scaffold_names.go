package management

import (
	"fmt"
	"go/token"
	"strings"
)

// standardLibraryElements are the first path elements of the standard library. A
// project's name is its module path, so one of these would put the project's
// packages among Go's own.
var standardLibraryElements = strings.Fields(`
	archive arena bufio builtin bytes cmd cmp compress container context crypto
	database debug embed encoding errors expvar flag fmt go hash html image index
	internal io iter log maps math mime net os path plugin reflect regexp runtime
	simd slices sort strconv strings structs sync syscall testing text time
	unicode unique unsafe uuid vendor weak
`)

// unusableProjectNames are the other names no project can have.
var unusableProjectNames = map[string]string{
	"main":     "Go reads main as the name of a program",
	"testdata": "Go tools skip what is named testdata",
	"vendor":   "Go reads vendor as a directory of copied dependencies",
}

// unusableAppNames are the names no app can have, apart from Go keywords.
var unusableAppNames = map[string]string{
	"main":          "a main package cannot be imported",
	"init":          "init is the function Go runs when a program starts",
	"internal":      "nothing outside apps/ can import apps/internal",
	"vendor":        "Go reads vendor as a directory of copied dependencies",
	"testdata":      "go build ./... skips a directory named testdata",
	"documentation": "Go ignores the files of a package named documentation",
	"auth":          "the framework's auth app has this name",
	"orgs":          "the framework's organization app has this name",
}

// refusedName is the error of a command that was given a name it cannot use.
func refusedName(format string, arguments ...any) error {
	return &ExitError{Code: ExitUsage, Err: fmt.Errorf(format, arguments...)}
}

func checkProjectName(name string) error {
	if !scaffoldIdentifier.MatchString(name) {
		return refusedName("godjango startproject: invalid project name %q", name)
	}
	reason := unusableProjectNames[name]
	if token.IsKeyword(name) {
		reason = "it is a Go keyword"
	}
	for _, element := range standardLibraryElements {
		if reason == "" && name == element {
			reason = "it belongs to Go's standard library"
		}
	}
	if reason != "" {
		return refusedName("godjango startproject: %q cannot name a project: %s", name, reason)
	}
	return nil
}

func checkAppName(name string) error {
	if !scaffoldIdentifier.MatchString(name) {
		return refusedName("godjango startapp: invalid app name %q", name)
	}
	reason := unusableAppNames[name]
	if token.IsKeyword(name) {
		reason = "it is a Go keyword"
	}
	if reason != "" {
		return refusedName("godjango startapp: %q cannot name an app: %s", name, reason)
	}
	return nil
}

package management

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	gdproject "github.com/bon5co/godjango/project"
)

// A project may register an app where the registry files do not show it, by a
// helper in another file. The name is taken all the same.
func TestStartAppRefusesANameTheProjectRegisters(t *testing.T) {
	configured, err := gdproject.New(commandSettings{}, commandApp("billing"), commandApp("search"))
	if err != nil {
		t.Fatal(err)
	}
	root := genSkeleton(t, genEmptyApps, genEmptyCommands)
	genWrite(t, root, "internal/project/shared.go", "package project\n\nfunc shared() {}\n")
	run := func(name string) (int, string) {
		var output bytes.Buffer
		status := ExecuteProject(context.Background(), []string{"startapp", name},
			ProjectOptions{Project: configured, WorkingDirectory: root},
			Streams{In: &bytes.Buffer{}, Out: &output, Err: &output})
		return status, output.String()
	}
	before := genSnapshot(t, root)
	for _, name := range []string{"billing", "search"} {
		status, printed := run(name)
		if status != ExitUsage || !strings.Contains(printed, "already registers an app named \""+name+"\"") {
			t.Errorf("startapp %s: status %d, %q", name, status, printed)
		}
	}
	if after := genSnapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("a refused startapp changed the project: %v", after)
	}
	if status, printed := run("library"); status != ExitOK {
		t.Errorf("startapp library: status %d, %q", status, printed)
	}
}

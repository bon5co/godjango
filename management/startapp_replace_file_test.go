//go:build unix

package management_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/bon5co/godjango/management"
)

const turnApps = `package project

import (
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"
)

func Apps() []gdproject.App {
	return []gdproject.App{
		auth.App,
	}
}
`

func turnRead(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func turnNames(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// turnLink moves a registry of the project out of it and leaves a relative link
// in its place.
func turnLink(t *testing.T, root, name string) (link, target string) {
	t.Helper()
	link = filepath.Join(root, "internal", "project", name)
	target = filepath.Join(root, "shared", name)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(link, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", "shared", name), link); err != nil {
		t.Fatal(err)
	}
	return link, target
}

func turnStillALink(t *testing.T, link string) {
	t.Helper()
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("%s is no longer a link: %v, %v", link, info, err)
	}
}

func TestStartAppWritesThroughALinkAndKeepsTheMode(t *testing.T) {
	root := turnProject(t, turnApps, turnCommands)
	appsLink, apps := turnLink(t, root, "apps.go")
	commandsLink, commands := turnLink(t, root, "commands.go")
	// Modes no umask gives a new file.
	for path, mode := range map[string]os.FileMode{apps: 0o600, commands: 0o664} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := (management.Scaffolder{}).StartApp(root, "books"); err != nil {
		t.Fatal(err)
	}
	turnStillALink(t, appsLink)
	turnStillALink(t, commandsLink)
	for path, want := range map[string]struct {
		mode  os.FileMode
		added string
	}{apps: {0o600, "books.New()"}, commands: {0o664, "books.Commands("}} {
		if !strings.Contains(turnRead(t, path), want.added) {
			t.Errorf("%s does not hold %s", path, want.added)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want.mode {
			t.Errorf("%s has the mode %v, want %v", path, info.Mode().Perm(), want.mode)
		}
	}
	for _, directory := range []string{filepath.Dir(apps), filepath.Dir(appsLink)} {
		if names := turnNames(t, directory); !slices.Equal(names, []string{"apps.go", "commands.go"}) {
			t.Errorf("%s holds %v", directory, names)
		}
	}
}

// turnFailsAndLeaves runs startapp, which has to fail, and requires that the
// registries hold what they held and that nothing is left over.
func turnFailsAndLeaves(t *testing.T, root string, start func() error) {
	t.Helper()
	project := filepath.Join(root, "internal", "project")
	names := turnNames(t, project)
	held := map[string]string{}
	for _, name := range names {
		held[name] = turnRead(t, filepath.Join(project, name))
	}
	err := start()
	if err == nil {
		t.Fatal("StartApp succeeded")
	}
	if !strings.Contains(err.Error(), "internal/project/commands.go") {
		t.Errorf("the error does not name the file: %v", err)
	}
	if after := turnNames(t, project); !slices.Equal(after, names) {
		t.Errorf("internal/project holds %v, held %v (%v)", after, names, err)
	}
	for _, name := range names {
		if got := turnRead(t, filepath.Join(project, name)); got != held[name] {
			t.Errorf("%s was changed:\n%s", name, got)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "apps", "books")); !os.IsNotExist(err) {
		t.Errorf("apps/books is left: %v", err)
	}
}

func TestStartAppPutsTheFirstRegistryBackWhenTheSecondIsProtected(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a file whatever its mode says")
	}
	root := turnProject(t, turnApps, turnCommands)
	commands := filepath.Join(root, "internal", "project", "commands.go")
	if err := os.Chmod(commands, 0o444); err != nil {
		t.Fatal(err)
	}
	link, target := turnLink(t, root, "apps.go")
	turnFailsAndLeaves(t, root, func() error { return management.Scaffolder{}.StartApp(root, "books") })
	turnStillALink(t, link)
	if names := turnNames(t, filepath.Dir(target)); !slices.Equal(names, []string{"apps.go"}) {
		t.Errorf("shared holds %v", names)
	}
}

// turnFullDiskRoot names the project that the test process started by
// turnStartAppOnAFullDisk works on.
const turnFullDiskRoot = "GODJANGO_TEST_FULL_DISK_ROOT"

// turnStartAppOnAFullDisk calls StartApp for books while no file can grow past
// 16 KiB, as on a full disk, and returns its error. The limit is that of a whole
// process and go test writes files of its own in this one, so the call is made
// in a second one.
func turnStartAppOnAFullDisk(t *testing.T, root string) error {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^TestTurnFullDiskHelper$")
	command.Env = append(os.Environ(), turnFullDiskRoot+"="+root)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("the process with the limit: %v\n%s", err, output)
	}
	if message, failed := strings.CutPrefix(string(output), "failed: "); failed {
		return errors.New(message)
	}
	return nil
}

// TestTurnFullDiskHelper is not a test: turnStartAppOnAFullDisk runs it.
func TestTurnFullDiskHelper(t *testing.T) {
	root := os.Getenv(turnFullDiskRoot)
	if root == "" {
		t.Skip("run by turnStartAppOnAFullDisk")
	}
	signal.Ignore(syscall.SIGXFSZ)
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	limit.Cur = 16 << 10
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	if err := (management.Scaffolder{}).StartApp(root, "books"); err != nil {
		fmt.Printf("failed: %v", err)
	}
	os.Exit(0)
}

func TestStartAppPutsTheFirstRegistryBackWhenTheSecondWriteFails(t *testing.T) {
	long := strings.Replace(turnCommands, "func Commands()",
		strings.Repeat("// Notes on how this list is kept, written by hand.\n", 1000)+"func Commands()", 1)
	for name, prepare := range map[string]func(root string){
		"a registry that was there": func(string) {},
		"a registry startapp wrote": func(root string) {
			if err := os.Remove(filepath.Join(root, "internal", "project", "apps.go")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := turnProject(t, turnApps, long)
			prepare(root)
			turnFailsAndLeaves(t, root, func() error {
				return turnStartAppOnAFullDisk(t, root)
			})
		})
	}
}

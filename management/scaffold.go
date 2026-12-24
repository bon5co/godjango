package management

import (
	"context"
	"errors"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var scaffoldIdentifier = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// generatedGoVersion is the go line of a new project: the oldest Go it builds
// with.
const generatedGoVersion = "1.26.12"

type Scaffolder struct {
	FrameworkVersion string
	Database         string
	// FrameworkReplace is intended for framework development and tests. Normal
	// generated projects pin FrameworkVersion without a replace directive.
	FrameworkReplace string
	// Orgs generates a project with organizations: the marker records
	// orgs=true, the app and command registries list the orgs app and its
	// commands, and the generated site wires the personal-organization hook, the
	// organization routes and the invitation sender.
	// RULING(Handler 2026-12-20): godjango startproject chooses whether a project has organizations.
	Orgs bool
}

// StartProject creates a project in a new directory below parent and returns
// that directory. When it fails after creating the directory it removes it, so
// that the same call can be made again.
func (scaffolder Scaffolder) StartProject(ctx context.Context, parent, name string) (root string, resultErr error) {
	if scaffolder.Database != "" && scaffolder.Database != "postgres" && scaffolder.Database != "sqlite" {
		return "", fmt.Errorf("godjango startproject: unsupported database %q", scaffolder.Database)
	}
	if err := checkProjectName(name); err != nil {
		return "", err
	}
	if scaffolder.FrameworkVersion == "" ||
		scaffolder.FrameworkVersion == "(devel)" ||
		scaffolder.FrameworkVersion == "latest" {
		return "", errors.New("godjango startproject: a pinned framework version is required")
	}
	parent, err := filepath.Abs(parent)
	if err != nil {
		return "", err
	}
	directory := filepath.Join(parent, name)
	if err := os.Mkdir(directory, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("godjango startproject: refusing to overwrite %s", directory)
		}
		return "", err
	}
	// Only a directory this call created is removed.
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, os.RemoveAll(directory))
		}
	}()

	if err := scaffolder.writeProject(directory, name); err != nil {
		return "", err
	}
	if err := runGoModTidy(ctx, directory); err != nil {
		return "", err
	}
	return directory, nil
}

// writeProject writes the files of a new project into its empty directory.
func (scaffolder Scaffolder) writeProject(root, name string) error {
	goMod := fmt.Sprintf(
		"module %s\n\ngo %s\n\nrequire github.com/bon5co/godjango %s\n",
		name,
		generatedGoVersion,
		scaffolder.FrameworkVersion,
	)
	if scaffolder.FrameworkReplace != "" {
		replacement, err := filepath.Abs(scaffolder.FrameworkReplace)
		if err != nil {
			return err
		}
		goMod += "\nreplace github.com/bon5co/godjango => " + filepath.ToSlash(replacement) + "\n"
	}
	files := map[string]string{
		ProjectMarker: fmt.Sprintf(
			"module=%s\nframework=github.com/bon5co/godjango@%s\n",
			name,
			scaffolder.FrameworkVersion,
		) + orgsMarkerLine(scaffolder.Orgs),
		"go.mod":                       goMod,
		"cmd/manage/main.go":           generatedManageSource,
		"cmd/server/main.go":           generatedServerSource,
		"internal/project/apps.go":     generatedAppsSource,
		"internal/project/commands.go": generatedCommandsSource,
		"internal/project/services.go": generatedServicesSource,
		"internal/project/settings.go": generatedSettingsSource,
		"internal/project/site.go":     generatedSiteSource,
	}
	// With organizations "/" is theirs.
	if !scaffolder.Orgs {
		files["internal/project/home.go"] = generatedHomeSource
	}
	if err := os.MkdirAll(filepath.Join(root, "apps"), 0o755); err != nil {
		return err
	}
	for fileName, content := range files {
		content = applyOrgsTemplate(content, scaffolder.Orgs)
		if scaffolder.Database == "sqlite" {
			content = strings.ReplaceAll(content, "database.DefaultConfig(", "database.DefaultSQLiteConfig(")
			content = strings.ReplaceAll(content, "management.RunDatabaseShell(ctx,", `management.RunDatabaseShellForDriver(ctx, "sqlite",`)
			content = strings.ReplaceAll(content,
				`env.Required("DATABASE_URL", &settings.DatabaseURL)`,
				`env.Optional("DATABASE_URL", &settings.DatabaseURL, env.Secret("sqlite:./db.sqlite"))`)
		}
		content = strings.ReplaceAll(content, "PROJECT_MODULE", name)
		if strings.HasSuffix(fileName, ".go") {
			formatted, err := format.Source([]byte(content))
			if err != nil {
				return fmt.Errorf("format generated %s: %w", fileName, err)
			}
			content = string(formatted)
		}
		if err := writeNew(filepath.Join(root, filepath.FromSlash(fileName)), content); err != nil {
			return err
		}
	}
	return nil
}

// StartApp creates apps/NAME and adds the app to the registries of the project,
// internal/project/apps.go and commands.go, which keep what they hold. When it
// fails it leaves the project as it was.
func (scaffolder Scaffolder) StartApp(root, name string) error {
	if err := checkAppName(name); err != nil {
		return err
	}
	projectRoot, err := DiscoverProject(root)
	if err != nil {
		return err
	}
	module, err := moduleName(projectRoot)
	if err != nil {
		return err
	}
	// Both registries are read and edited before anything is written, so a
	// project startapp cannot edit is not touched.
	declared, err := packageNames(filepath.Join(projectRoot, "internal", "project"))
	if err != nil {
		return err
	}
	var registries []*registry
	for _, kind := range []registryKind{appsRegistry, commandsRegistry} {
		parsed, err := readRegistry(projectRoot, module, name, kind)
		if err != nil {
			return err
		}
		registries = append(registries, parsed)
	}
	if registeredApp(module, name, registries[0], registries[1]) {
		return refusedName("godjango startapp: the project already registers an app named %q", name)
	}
	appRoot := filepath.Join(projectRoot, "apps", name)
	if _, err := os.Lstat(appRoot); err == nil {
		return fmt.Errorf("godjango startapp: app %q already exists", name)
	}
	edited := make([][]byte, len(registries))
	for index, kind := range []registryKind{appsRegistry, commandsRegistry} {
		registries[index].register(kind, module, name, declared)
		edited[index], err = registries[index].edited()
		if err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(appRoot), 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(appRoot, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("godjango startapp: app %q already exists", name)
		}
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(appRoot)
		}
	}()

	for _, directory := range []string{"migrations", "templates"} {
		if err := os.Mkdir(filepath.Join(appRoot, directory), 0o755); err != nil {
			return err
		}
	}
	appSource := fmt.Sprintf(`package %s

import (
	"embed"
	"io/fs"
)

type App struct{}

func New() *App { return &App{} }

func (*App) Name() string { return %q }

//go:embed migrations
var migrationFiles embed.FS

func (*App) MigrationFS() fs.FS {
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err)
	}
	return files
}
`, name, name)
	files := map[string]string{
		"app.go":    appSource,
		"models.go": "package " + name + "\n",
		"routes.go": `package ` + name + `

import "github.com/go-chi/chi/v5"

func (*App) Routes(router chi.Router) {
	RegisterRoutes(router)
}

func RegisterRoutes(chi.Router) {}
`,
		"commands.go": `package ` + name + `

import "github.com/bon5co/godjango/management"

// Commands returns this app's management commands. The project's services are
// passed in so a command can open the database the same way the built-in
// commands do, instead of re-reading settings and building its own pool.
func Commands(services management.ProjectServices) []management.Command {
	_ = services
	return nil
}
`,
		"migrations/README.md": "# Explicit paired SQL migrations for this app.\n",
	}
	for fileName, content := range files {
		if strings.HasSuffix(fileName, ".go") {
			formatted, formatErr := format.Source([]byte(content))
			if formatErr != nil {
				return formatErr
			}
			content = string(formatted)
		}
		if err := writeNew(filepath.Join(appRoot, filepath.FromSlash(fileName)), content); err != nil {
			return err
		}
	}

	for index, parsed := range registries {
		// A write that fails leaves its own file as it was.
		if err := replaceFile(parsed.path, edited[index]); err != nil {
			err = fmt.Errorf("godjango startapp: write %s: %w", parsed.name, err)
			// Put back what the registries written before it held.
			for _, written := range registries[:index] {
				err = errors.Join(err, written.putBack())
			}
			return err
		}
	}
	cleanup = false
	return nil
}

func moduleName(root string) (string, error) {
	content, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(content), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "module" {
			return fields[1], nil
		}
	}
	return "", errors.New("godjango: project go.mod has no module declaration")
}

// tidyWait is how long go mod tidy has to end once it is told to, and how long
// its output is waited for once it has ended.
const tidyWait = 2 * time.Second

func runGoModTidy(ctx context.Context, root string) error {
	command := exec.CommandContext(ctx, "go", "mod", "tidy")
	command.Dir = root
	command.Env = os.Environ()
	// go starts programs of its own, git for one, which hold its output open
	// and go on writing. Ending go has to end them.
	killRest := endWithItsPrograms(command)
	command.WaitDelay = tidyWait
	output, err := command.CombinedOutput()
	cancelled := ctx.Err()
	// go succeeded, and something it left behind holds its output.
	if cancelled == nil && errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	if cancelled != nil || err != nil {
		killRest()
	}
	switch {
	case err == nil:
		return nil
	case cancelled != nil:
		return fmt.Errorf("godjango startproject: go mod tidy: %w", cancelled)
	default:
		return fmt.Errorf("godjango startproject: go mod tidy: %w\n%s", err, output)
	}
}

func writeNew(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(content); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

package management

// startapp adds an app to the two registries people also edit by hand,
// internal/project/apps.go and commands.go. It reads them with go/ast to find
// the place and inserts text there, so every other line stays as it was until
// gofmt has its say.

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// registry is one of the two files startapp edits, parsed.
type registry struct {
	// name is the file as messages call it: internal/project/apps.go.
	name     string
	path     string
	source   []byte
	fileSet  *token.FileSet
	file     *ast.File
	function *ast.FuncDecl
	// imports maps the name a file-level import is used under to its path.
	imports map[string]string
	edits   []textEdit
	// missing is set when the project has no such file yet.
	missing bool
}

// textEdit replaces source[offset:end] with text. An insertion has end equal to
// offset.
type textEdit struct {
	offset, end int
	text        string
}

// registryKind is what differs between the two registries.
type registryKind struct {
	file     string
	function string
	template string
	// entry is what the new app adds to the list, with the name it is imported
	// under.
	entry func(name, services string) string
	// spread is set when the entry is a list of its own, which cannot be one
	// element of a list literal or one argument next to others.
	spread bool
}

var appsRegistry = registryKind{
	file:     "apps.go",
	function: "Apps",
	template: generatedAppsSource,
	entry:    func(name, _ string) string { return name + ".New()" },
}

var commandsRegistry = registryKind{
	file:     "commands.go",
	function: "Commands",
	template: generatedCommandsSource,
	entry:    func(name, services string) string { return name + ".Commands(" + services + ")..." },
	spread:   true,
}

// readRegistry is one registry of the project. A registry that is not there is
// written from the template of a new project, listing the apps below apps/.
func readRegistry(root, module, app string, kind registryKind) (*registry, error) {
	source, err := os.ReadFile(filepath.Join(root, "internal", "project", kind.file))
	if err == nil {
		return parseRegistry(root, module, app, kind, source)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("godjango startapp: %w", err)
	}
	// A second function of the same name would stop the project building.
	declaredIn, err := declaringFile(filepath.Join(root, "internal", "project"), kind.function)
	if err != nil {
		return nil, err
	}
	if declaredIn != "" {
		return nil, fmt.Errorf(
			"godjango startapp: internal/project/%s is missing and %s is declared in internal/project/%s; "+
				"nothing was changed. The line to add by hand is %s",
			kind.file, kind.function, declaredIn, kind.byHand(module, app),
		)
	}
	existing, err := appDirectories(root)
	if err != nil {
		return nil, fmt.Errorf("godjango startapp: %w", err)
	}
	source = []byte(applyOrgsTemplate(kind.template, projectUsesOrgs(root)))
	declared, err := packageNames(filepath.Join(root, "internal", "project"))
	if err != nil {
		return nil, err
	}
	for _, other := range existing {
		if other == app {
			continue
		}
		listed, err := parseRegistry(root, module, other, kind, source)
		if err != nil {
			return nil, err
		}
		listed.register(kind, module, other, declared)
		if source, err = listed.edited(); err != nil {
			return nil, err
		}
	}
	written, err := parseRegistry(root, module, app, kind, source)
	if err != nil {
		return nil, err
	}
	written.missing = true
	return written, nil
}

// putBack gives a registry that was written what it held before.
func (file *registry) putBack() error {
	if !file.missing {
		return replaceFile(file.path, file.source)
	}
	if err := os.Remove(file.path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// appDirectories are the apps below apps/.
func appDirectories(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, "apps"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var apps []string
	for _, entry := range entries {
		if entry.IsDir() && scaffoldIdentifier.MatchString(entry.Name()) {
			if _, err := os.Stat(filepath.Join(root, "apps", entry.Name(), "app.go")); err == nil {
				apps = append(apps, entry.Name())
			}
		}
	}
	return apps, nil
}

// byHand is the line to write when startapp cannot.
func (kind registryKind) byHand(module, app string) string {
	line := app + ".New(), in what Apps() returns"
	if kind.spread {
		line = "registered = append(registered, " + app + ".Commands(Services())...) in Commands()"
	}
	return fmt.Sprintf("%s, with the import %q", line, module+"/apps/"+app)
}

// parseRegistry parses the source of one registry and finds its function. app
// is the one that is being added, for the message.
func parseRegistry(root, module, app string, kind registryKind, source []byte) (*registry, error) {
	found := &registry{
		name:    "internal/project/" + kind.file,
		path:    filepath.Join(root, "internal", "project", kind.file),
		source:  source,
		fileSet: token.NewFileSet(),
		imports: map[string]string{},
	}
	refuse := func(reason string) error {
		return fmt.Errorf(
			"godjango startapp: %s %s; nothing was changed. The line to add by hand is %s",
			found.name, reason, kind.byHand(module, app),
		)
	}
	var err error
	found.file, err = parser.ParseFile(found.fileSet, found.path, source, parser.ParseComments)
	if err != nil {
		return nil, refuse("cannot be parsed (" + err.Error() + ")")
	}
	for _, declaration := range found.file.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if ok && function.Recv == nil && function.Name.Name == kind.function && function.Body != nil &&
			function.Type.Results != nil && len(function.Type.Results.List) == 1 &&
			len(function.Type.Results.List[0].Names) <= 1 {
			found.function = function
		}
	}
	if found.function == nil {
		return nil, refuse("has no function " + kind.function + " that returns the list")
	}
	if len(found.returns()) == 0 {
		return nil, refuse("has a function " + kind.function + " that returns nothing to add to")
	}
	for _, spec := range found.file.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, refuse("has an import that cannot be read")
		}
		name := packageNameOf(imported)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name != "_" && name != "." {
			found.imports[name] = imported
		}
	}
	return found, nil
}

var majorVersionElement = regexp.MustCompile(`^v[0-9]+$`)

// packageNameOf guesses the name of the package at an import path: its last
// element, without a version.
func packageNameOf(imported string) string {
	name := path.Base(imported)
	if majorVersionElement.MatchString(name) && path.Dir(imported) != "." {
		name = path.Base(path.Dir(imported))
	}
	if dot := strings.LastIndex(name, "."); dot > 0 && majorVersionElement.MatchString(name[dot+1:]) {
		name = name[:dot]
	}
	return name
}

// registeredApp reports whether the registries already register an app under
// this name: an app of the project below apps/, or one from elsewhere that the
// list in apps.go names.
func registeredApp(module, app string, apps, commands *registry) bool {
	for _, file := range []*registry{apps, commands} {
		for _, imported := range file.imports {
			if strings.HasPrefix(imported, module+"/apps/") && path.Base(imported) == app {
				return true
			}
		}
	}
	registered := false
	names := func(expression ast.Expr) {
		selector, ok := expression.(*ast.SelectorExpr)
		if !ok {
			return
		}
		qualifier, ok := selector.X.(*ast.Ident)
		if !ok {
			return
		}
		imported, ok := apps.imports[qualifier.Name]
		// []project.App is the type of the list, not an app in it. The apps of
		// the project go by their path, whatever they are imported as.
		if ok && imported != "github.com/bon5co/godjango/project" && !strings.HasPrefix(imported, module+"/apps/") &&
			(qualifier.Name == app || packageNameOf(imported) == app) {
			registered = true
		}
	}
	ast.Inspect(apps.file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.SelectorExpr:
			// auth.App, billing.App
			if node.Sel.Name == "App" {
				names(node)
			}
		}
		return true
	})
	// billing.New(), billing.NewWith(config) as entries of the list
	for _, entry := range apps.entries() {
		if call, ok := entry.expression.(*ast.CallExpr); ok {
			if selector, ok := call.Fun.(*ast.SelectorExpr); ok && strings.HasPrefix(selector.Sel.Name, "New") {
				names(selector)
			}
		}
	}
	return registered
}

// packageNames are the names declared at package level in the directory, which
// no import of a file in it may use.
func packageNames(directory string) (map[string]bool, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("godjango startapp: %w", err)
	}
	names := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(directory, entry.Name()), nil, parser.SkipObjectResolution)
		if file == nil {
			return nil, fmt.Errorf("godjango startapp: %w", err)
		}
		for _, name := range declaredNames(file) {
			names[name] = true
		}
	}
	return names, nil
}

// declaredNames are the names a file declares at package level.
func declaredNames(file *ast.File) []string {
	var names []string
	for _, declaration := range file.Decls {
		switch declaration := declaration.(type) {
		case *ast.FuncDecl:
			if declaration.Recv == nil {
				names = append(names, declaration.Name.Name)
			}
		case *ast.GenDecl:
			for _, spec := range declaration.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					names = append(names, spec.Name.Name)
				case *ast.ValueSpec:
					for _, name := range spec.Names {
						names = append(names, name.Name)
					}
				}
			}
		}
	}
	return names
}

// declaringFile is the file of the package in directory that declares name, or
// "". A file this system leaves out of a build, and a test package of its own,
// declare nothing of the package.
func declaringFile(directory, name string) (string, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", fmt.Errorf("godjango startapp: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		built, err := build.Default.MatchFile(directory, entry.Name())
		if err != nil {
			return "", fmt.Errorf("godjango startapp: %w", err)
		}
		if !built {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(directory, entry.Name()), nil, parser.SkipObjectResolution)
		if file == nil {
			return "", fmt.Errorf("godjango startapp: %w", err)
		}
		external := strings.HasSuffix(entry.Name(), "_test.go") && strings.HasSuffix(file.Name.Name, "_test")
		if !external && slices.Contains(declaredNames(file), name) {
			return entry.Name(), nil
		}
	}
	return "", nil
}

// identifiers are the names a file uses, without the names behind a dot.
func identifiers(file *ast.File) map[string]bool {
	used := map[string]bool{}
	var visit func(ast.Node) bool
	visit = func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.SelectorExpr:
			ast.Inspect(node.X, visit)
			return false
		case *ast.Ident:
			used[node.Name] = true
		}
		return true
	}
	for _, declaration := range file.Decls {
		ast.Inspect(declaration, visit)
	}
	return used
}

// importName is what the file imports the app as: its own name, or NAMEapp
// when the file or its package already means something else by that.
func importName(app string, file *registry, declared map[string]bool, reserved ...string) string {
	used := identifiers(file.file)
	for name := range file.imports {
		used[name] = true
	}
	for name := range declared {
		used[name] = true
	}
	for _, name := range types.Universe.Names() {
		used[name] = true
	}
	for _, name := range reserved {
		used[name] = true
	}
	name := app
	for attempt := 1; used[name]; attempt++ {
		name = app + "app"
		if attempt > 1 {
			name += strconv.Itoa(attempt)
		}
	}
	return name
}

func (file *registry) offset(position token.Pos) int {
	return file.fileSet.Position(position).Offset
}

func (file *registry) text(node ast.Node) string {
	return string(file.source[file.offset(node.Pos()):file.offset(node.End())])
}

func (file *registry) insert(offset int, text string) {
	file.edits = append(file.edits, textEdit{offset: offset, end: offset, text: text})
}

func (file *registry) replace(node ast.Node, text string) {
	file.edits = append(file.edits, textEdit{offset: file.offset(node.Pos()), end: file.offset(node.End()), text: text})
}

// lineStart is the offset of the first byte of the line that holds offset.
func (file *registry) lineStart(offset int) int {
	return bytes.LastIndexByte(file.source[:offset], '\n') + 1
}

// startsLine reports whether only white space precedes offset on its line.
func (file *registry) startsLine(offset int) bool {
	return len(bytes.TrimSpace(file.source[file.lineStart(offset):offset])) == 0
}

// above moves a position that starts its line over the comment lines right
// above it, which belong to what follows them.
func (file *registry) above(offset int) int {
	start := file.lineStart(offset)
	for index := len(file.file.Comments) - 1; index >= 0; index-- {
		group := file.file.Comments[index]
		end := file.offset(group.End())
		if end > start || !file.startsLine(file.offset(group.Pos())) {
			continue
		}
		if len(bytes.TrimSpace(file.source[end:start])) != 0 || bytes.Count(file.source[end:start], []byte("\n")) > 1 {
			continue
		}
		start = file.lineStart(file.offset(group.Pos()))
	}
	return start
}

// insertElementBefore adds an element in front of one of a list.
func (file *registry) insertElementBefore(element ast.Expr, text string) {
	offset := file.offset(element.Pos())
	if file.startsLine(offset) {
		file.insert(file.above(offset), text+",\n")
		return
	}
	file.insert(offset, text+", ")
}

// appendElement adds an element behind the last one of a list that closes at
// closing.
func (file *registry) appendElement(elements []ast.Expr, closing token.Pos, text string) {
	end := file.offset(closing)
	switch {
	case file.startsLine(end):
		// A list that closes on its own line has a comma behind its last
		// element already.
		file.insert(file.lineStart(end), text+",\n")
	case len(elements) == 0:
		file.insert(end, text)
	default:
		file.insert(file.offset(elements[len(elements)-1].End()), ", "+text)
	}
}

// insertStatementBefore adds a line in front of a statement.
func (file *registry) insertStatementBefore(statement ast.Stmt, text string) {
	offset := file.offset(statement.Pos())
	if file.startsLine(offset) {
		file.insert(file.above(offset), text+"\n")
		return
	}
	file.insert(offset, "\n"+text+"\n")
}

// listEntry is one place in the function where the registry names something.
type listEntry struct {
	expression ast.Expr
	// literal is the list literal that holds the entry, or call the append that
	// takes it.
	literal *ast.CompositeLit
	call    *ast.CallExpr
}

// isList reports whether a composite literal is a list, not a struct or a map.
func (file *registry) isList(literal *ast.CompositeLit) bool {
	switch kind := literal.Type.(type) {
	case nil:
		return false
	case *ast.ArrayType:
		return true
	default:
		return file.text(kind) == file.text(file.function.Type.Results.List[0].Type)
	}
}

func isAppend(call *ast.CallExpr) bool {
	name, ok := call.Fun.(*ast.Ident)
	return ok && name.Name == "append" && len(call.Args) > 0
}

// entries are the elements of the lists the function builds, in the order of the
// source. A package variable of this file that the function uses counts with
// its value.
func (file *registry) entries() []listEntry {
	var entries []listEntry
	var visit func(ast.Node) bool
	var collect func(ast.Expr)
	collect = func(expression ast.Expr) {
		switch expression := expression.(type) {
		case *ast.CompositeLit:
			if file.isList(expression) {
				for _, element := range expression.Elts {
					entries = append(entries, listEntry{expression: element, literal: expression})
				}
				return
			}
		case *ast.CallExpr:
			if isAppend(expression) {
				collect(expression.Args[0])
				for _, argument := range expression.Args[1:] {
					if expression.Ellipsis.IsValid() {
						switch argument := argument.(type) {
						case *ast.CompositeLit:
							collect(argument)
							continue
						case *ast.CallExpr:
							if isAppend(argument) {
								collect(argument)
								continue
							}
						}
					}
					entries = append(entries, listEntry{expression: argument, call: expression})
				}
				return
			}
		}
		ast.Inspect(expression, visit)
	}
	visit = func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CompositeLit:
			if file.isList(node) {
				collect(node)
				return false
			}
		case *ast.CallExpr:
			if isAppend(node) {
				collect(node)
				return false
			}
		}
		return true
	}
	ast.Inspect(file.function.Body, visit)
	used := map[string]bool{}
	ast.Inspect(file.function.Body, func(node ast.Node) bool {
		if name, ok := node.(*ast.Ident); ok {
			used[name.Name] = true
		}
		return true
	})
	for _, declaration := range file.file.Decls {
		variables, ok := declaration.(*ast.GenDecl)
		if !ok || variables.Tok != token.VAR {
			continue
		}
		for _, spec := range variables.Specs {
			value := spec.(*ast.ValueSpec)
			for index, name := range value.Names {
				if used[name.Name] && index < len(value.Values) {
					collect(value.Values[index])
				}
			}
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].expression.Pos() < entries[j].expression.Pos()
	})
	return entries
}

// projectApp is the name of the first app of the project that an entry or a
// statement refers to, or "".
func (file *registry) projectApp(module string, entry ast.Node) string {
	found := ""
	ast.Inspect(entry, func(node ast.Node) bool {
		if found != "" {
			return false
		}
		if selector, ok := node.(*ast.SelectorExpr); ok {
			if qualifier, ok := selector.X.(*ast.Ident); ok {
				if imported := file.imports[qualifier.Name]; strings.HasPrefix(imported, module+"/apps/") {
					found = path.Base(imported)
					return false
				}
			}
		}
		return true
	})
	return found
}

// returns are the return statements startapp adds to: the last statement of the
// function when it is one, else every return of the function.
func (file *registry) returns() []*ast.ReturnStmt {
	statements := file.function.Body.List
	if len(statements) > 0 {
		if last, ok := statements[len(statements)-1].(*ast.ReturnStmt); ok {
			return []*ast.ReturnStmt{last}
		}
	}
	var found []*ast.ReturnStmt
	ast.Inspect(file.function.Body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			found = append(found, node)
		}
		return true
	})
	return found
}

// appendStatement returns the variable of a statement "v = append(v, ...)".
func appendStatement(statement ast.Stmt) (string, *ast.CallExpr) {
	assignment, ok := statement.(*ast.AssignStmt)
	if !ok || assignment.Tok != token.ASSIGN || len(assignment.Lhs) != 1 || len(assignment.Rhs) != 1 {
		return "", nil
	}
	target, ok := assignment.Lhs[0].(*ast.Ident)
	if !ok {
		return "", nil
	}
	call, ok := assignment.Rhs[0].(*ast.CallExpr)
	if !ok || !isAppend(call) || len(call.Args) != 2 {
		return "", nil
	}
	if first, ok := call.Args[0].(*ast.Ident); !ok || first.Name != target.Name {
		return "", nil
	}
	return target.Name, call
}

// flows are the names whose values reach the last return of the function: an
// entry put into anything else would not be registered.
func (file *registry) flows() (map[string]bool, *ast.ReturnStmt) {
	statements := file.function.Body.List
	if len(statements) == 0 {
		return nil, nil
	}
	last, ok := statements[len(statements)-1].(*ast.ReturnStmt)
	if !ok {
		return nil, nil
	}
	names := map[string]bool{}
	read := func(node ast.Node) {
		ast.Inspect(node, func(node ast.Node) bool {
			if name, ok := node.(*ast.Ident); ok {
				names[name.Name] = true
			}
			return true
		})
	}
	read(last)
	if results := file.function.Type.Results.List[0].Names; len(last.Results) == 0 && len(results) == 1 {
		names[results[0].Name] = true
	}
	for index := len(statements) - 2; index >= 0; index-- {
		for _, assigned := range assignments(statements[index]) {
			if names[assigned.name] {
				read(assigned.value)
			}
		}
	}
	return names, last
}

type assigned struct {
	name  string
	value ast.Expr
}

// assignments are the variables a statement sets, with their values.
func assignments(statement ast.Stmt) []assigned {
	var found []assigned
	switch statement := statement.(type) {
	case *ast.AssignStmt:
		for index, target := range statement.Lhs {
			if name, ok := target.(*ast.Ident); ok && index < len(statement.Rhs) {
				found = append(found, assigned{name.Name, statement.Rhs[index]})
			}
		}
	case *ast.DeclStmt:
		if declaration, ok := statement.Decl.(*ast.GenDecl); ok {
			for _, spec := range declaration.Specs {
				if value, ok := spec.(*ast.ValueSpec); ok {
					for index, name := range value.Names {
						if index < len(value.Values) {
							found = append(found, assigned{name.Name, value.Values[index]})
						}
					}
				}
			}
		}
	}
	return found
}

// reaches reports whether an entry is part of what the function returns on every
// call: not one inside an if, a loop or a switch.
func (file *registry) reaches(entry ast.Expr, flows map[string]bool, last *ast.ReturnStmt) bool {
	within := func(node ast.Node) bool { return node.Pos() <= entry.Pos() && entry.End() <= node.End() }
	for _, statement := range file.function.Body.List {
		if !within(statement) {
			continue
		}
		if statement == ast.Stmt(last) {
			return true
		}
		for _, assigned := range assignments(statement) {
			if within(assigned.value) {
				return flows[assigned.name]
			}
		}
		return false
	}
	// An entry outside the function is in a package variable it uses.
	for _, declaration := range file.file.Decls {
		if variables, ok := declaration.(*ast.GenDecl); ok {
			for _, spec := range variables.Specs {
				if value, ok := spec.(*ast.ValueSpec); ok && within(value) {
					for _, name := range value.Names {
						if flows[name.Name] {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// placeBefore puts the new entry in front of the first app of the project whose
// name sorts after it, and reports whether there is one to put it in front of.
func (file *registry) placeBefore(kind registryKind, module, app, entry string) bool {
	flows, last := file.flows()
	if last == nil {
		return false
	}
	for _, existing := range file.entries() {
		if file.projectApp(module, existing.expression) <= app || !file.reaches(existing.expression, flows, last) {
			continue
		}
		// A statement of its own reads best where each app has one.
		for _, statement := range file.function.Body.List {
			if target, call := appendStatement(statement); call != nil && call == existing.call {
				file.insertStatementBefore(statement, target+" = append("+target+", "+entry+")")
				return true
			}
		}
		switch {
		case existing.call != nil && existing.call.Ellipsis.IsValid():
			// append(base, later...) takes no second list, so the base does.
			base := existing.call.Args[0]
			file.insert(file.offset(base.Pos()), "append(")
			file.insert(file.offset(base.End()), ", "+entry+")")
		case kind.spread:
			// A list cannot be one element of another: the new app goes to the
			// end instead.
			return false
		default:
			file.insertElementBefore(existing.expression, entry)
		}
		return true
	}
	return false
}

// placeInReturn puts the new entry into the list literal a return statement
// returns, in front of the first app of the project whose name sorts after it,
// and reports whether the statement returns a list with such an app. A list of
// commands takes none of an app's as an element.
func (file *registry) placeInReturn(kind registryKind, module, app, entry string, statement *ast.ReturnStmt) bool {
	if kind.spread || len(statement.Results) != 1 {
		return false
	}
	literal, ok := statement.Results[0].(*ast.CompositeLit)
	if !ok || !file.isList(literal) {
		return false
	}
	for _, element := range literal.Elts {
		if file.projectApp(module, element) > app {
			file.insertElementBefore(element, entry)
			return true
		}
	}
	return false
}

// local reports whether a name is a variable the function declares.
func (file *registry) local(name string) bool {
	if results := file.function.Type.Results.List[0].Names; len(results) == 1 && results[0].Name == name {
		return true
	}
	found := false
	ast.Inspect(file.function.Body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.AssignStmt:
			if node.Tok == token.DEFINE {
				for _, target := range node.Lhs {
					if declared, ok := target.(*ast.Ident); ok && declared.Name == name {
						found = true
					}
				}
			}
		case *ast.ValueSpec:
			for _, declared := range node.Names {
				if declared.Name == name {
					found = true
				}
			}
		}
		return true
	})
	return found
}

// placeAtEnd adds the new entry to what a return statement returns.
func (file *registry) placeAtEnd(kind registryKind, statement *ast.ReturnStmt, entry string) {
	list := file.text(file.function.Type.Results.List[0].Type)
	if len(statement.Results) == 0 {
		// A return without values returns the named result.
		result := file.function.Type.Results.List[0].Names[0].Name
		if result == "_" {
			// Nothing was put into it: the new app is all there is to return.
			value := list + "{" + entry + "}"
			if kind.spread {
				value = strings.TrimSuffix(entry, "...")
			}
			file.insert(file.offset(statement.End()), " "+value)
			return
		}
		file.insertStatementBefore(statement, result+" = append("+result+", "+entry+")")
		return
	}
	returned := statement.Results[0]
	switch value := returned.(type) {
	case *ast.Ident:
		if value.Name == "nil" {
			if kind.spread {
				file.replace(value, strings.TrimSuffix(entry, "..."))
			} else {
				file.replace(value, list+"{"+entry+"}")
			}
			return
		}
		if kind.spread && file.local(value.Name) {
			file.insertStatementBefore(statement, value.Name+" = append("+value.Name+", "+entry+")")
			return
		}
	case *ast.CompositeLit:
		if !kind.spread && file.isList(value) {
			file.appendElement(value.Elts, value.Rbrace, entry)
			return
		}
	case *ast.CallExpr:
		if !kind.spread && isAppend(value) && !value.Ellipsis.IsValid() {
			file.appendElement(value.Args, value.Rparen, entry)
			return
		}
	}
	file.insert(file.offset(returned.Pos()), "append(")
	file.insert(file.offset(returned.End()), ", "+entry+")")
}

// servicesName is what the new line in Commands() passes to the app: the
// variable services where the function has it, which it is given when the name
// is free.
func (file *registry) servicesName(module string, declared map[string]bool) string {
	body := file.function.Body
	for _, statement := range body.List {
		if _, ok := statement.(*ast.ReturnStmt); ok || file.projectApp(module, statement) != "" {
			// The new line may land here, before a later declaration.
			break
		}
		for _, assigned := range assignments(statement) {
			if assigned.name == "services" && file.text(assigned.value) == "Services()" {
				return "services"
			}
		}
	}
	taken := declared["services"] || file.imports["services"] != ""
	ast.Inspect(file.function, func(node ast.Node) bool {
		if name, ok := node.(*ast.Ident); ok && name.Name == "services" {
			taken = true
		}
		return true
	})
	if taken || len(body.List) == 0 {
		return "Services()"
	}
	first := file.offset(body.List[0].Pos())
	if file.startsLine(first) {
		file.insert(file.above(first), "services := Services()\n")
	} else {
		file.insert(first, "\nservices := Services()\n")
	}
	return "services"
}

// addImport adds the import of the app: among those of the project's other
// apps, in order, else as a group of its own behind the imports. Placed so,
// gofmt has nothing to reorder around the comments that are there.
func (file *registry) addImport(module, name, imported string) {
	line := strconv.Quote(imported)
	if name != path.Base(imported) {
		line = name + " " + line
	}
	var previous *ast.ImportSpec
	for _, spec := range file.file.Imports {
		other, err := strconv.Unquote(spec.Path.Value)
		if err != nil || !strings.HasPrefix(other, module+"/apps/") || !file.startsLine(file.offset(spec.Pos())) {
			continue
		}
		if other > imported {
			file.insert(file.above(file.offset(spec.Pos())), "\t"+line+"\n")
			return
		}
		previous = spec
	}
	if previous != nil {
		end := file.offset(previous.End())
		if newline := bytes.IndexByte(file.source[end:], '\n'); newline >= 0 {
			file.insert(end+newline+1, "\t"+line+"\n")
			return
		}
	}
	var block *ast.GenDecl
	var last *ast.GenDecl
	for _, declaration := range file.file.Decls {
		imports, ok := declaration.(*ast.GenDecl)
		if !ok || imports.Tok != token.IMPORT {
			continue
		}
		last = imports
		if imports.Lparen.IsValid() {
			block = imports
		}
	}
	switch {
	case block != nil:
		closing := file.offset(block.Rparen)
		if file.startsLine(closing) {
			file.insert(file.lineStart(closing), "\n\t"+line+"\n")
			return
		}
		file.insert(closing, "\n\n\t"+line+"\n")
	case last != nil:
		file.insert(file.offset(last.End()), "\nimport "+line)
	default:
		file.insert(file.offset(file.file.Name.End()), "\n\nimport "+line)
	}
}

// edited is the file with the edits made and gofmt applied.
func (file *registry) edited() ([]byte, error) {
	sort.SliceStable(file.edits, func(i, j int) bool { return file.edits[i].offset < file.edits[j].offset })
	var result bytes.Buffer
	copied := 0
	for _, edit := range file.edits {
		result.Write(file.source[copied:edit.offset])
		result.WriteString(edit.text)
		copied = edit.end
	}
	result.Write(file.source[copied:])
	formatted, err := format.Source(result.Bytes())
	if err != nil {
		return nil, fmt.Errorf("godjango startapp: edit %s: %w", file.name, err)
	}
	return formatted, nil
}

// register adds the entry for the app to one registry.
func (file *registry) register(kind registryKind, module, app string, declared map[string]bool) {
	var name, services string
	if kind.spread {
		// The function declares these names, or may after this edit.
		name = importName(app, file, declared, "services", "registered")
	} else {
		name = importName(app, file, declared)
	}
	file.addImport(module, name, module+"/apps/"+app)
	if kind.spread {
		// Before the entry: of two insertions at one place the first one made
		// comes first in the file.
		services = file.servicesName(module, declared)
	}
	entry := kind.entry(name, services)
	if file.placeBefore(kind, module, app, entry) {
		return
	}
	// A function that does not end in a return has no one list to order: each
	// list it returns is ordered by itself.
	_, last := file.flows()
	for _, statement := range file.returns() {
		if last == nil && file.placeInReturn(kind, module, app, entry, statement) {
			continue
		}
		file.placeAtEnd(kind, statement, entry)
	}
}

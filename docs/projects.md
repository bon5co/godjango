# Project settings and apps

A GoDjangGo project is compiled from project-owned settings and an explicit,
ordered list of applications:

```go
configured, err := project.New(
	settings,
	books.App{},
	accounts.App{},
)
if err != nil {
	return err
}
if err := configured.Check(ctx); err != nil {
	return err
}
```

Settings implement one validation method:

```go
type Settings struct {
	Environment string
	SecretKey   env.Secret
}

func (settings Settings) Validate() error {
	if settings.SecretKey.Reveal() == "" {
		return errors.New("secret key is required")
	}
	return nil
}
```

Validation happens before registry construction. Generated entry points load
the environment, construct settings, build the project, and run checks before
opening a database, starting background work, or listening for HTTP traffic.

Each app implements a stable lowercase identity:

```go
type App struct{}

func (App) Name() string { return "books" }
```

Registration order is preserved. Duplicate or unstable names fail
construction. There is no package scanning, Go plugin loading, or hidden
`init()` registration.

Optional capabilities use narrow interfaces owned by their subsystem.
`project.CheckProvider` is the first example. An app whose checks depend on the
project's settings implements `project.SettingsCheckProvider`
(`SettingsChecks(Settings) []Check`) instead of or as well as `Checks()`;
`Project.Check` passes it the settings the project was built with. The
organizations app uses it to validate the roles a project declares. Other
packages have their own interfaces for apps, such as `migrations.Provider`,
`web.RouteProvider`, `web.RuntimeRouteProvider` and `orgs.RouteProvider`; the
core registry does not predeclare generic placeholders for them.


## The settings file

`internal/project/settings.go` is where a generated project's assembly lives —
the analogue of Django's `settings.py`, and the one file to read to learn how
an application is put together. It holds the middleware chain and its order,
the stateless path prefixes, the session and CSRF cookie configuration, and
the maximum request body.

`internal/project/site.go` beside it describes the server to the framework as a
`web.Site`: these settings, the password reset sender, the project's own routes
and whether sign-up is offered. See
[starting the server](http-runtime.md#starting-the-server).

A project without organizations also has `internal/project/home.go`: `GET /`
shows the project's name, says whether somebody is signed in, and offers a link
to the login page or a sign-out form. It is not registered when an app answers
`GET /` itself.

All of it is source rather than environment, because none of it varies between
one deployment and the next. A session lifetime is the same in development and
in production; so is the middleware order; so is the set of routes served
without authentication. Putting those in the environment buys nothing and
costs the review, the diff and the test that a committed line gets for free.

`RuntimeSettings`, at the bottom of the same file, is the complete list of what
genuinely does differ per deployment: `DATABASE_URL`, `SESSION_SECRET`,
`DEBUG`, `PORT` and `TRUST_PROXY_HEADERS`. They are read from the environment
and from a `.env` file in the directory of the project's `.godjango` file at or
above the working directory, else in the working directory, so a compiled
server starts without the source tree. A new setting that does not change
between deployments belongs above that struct as a literal, not beside it as
another variable.

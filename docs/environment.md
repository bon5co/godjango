# Environment declarations

Declare every application environment variable at the entry-point boundary.
Required values have no fallback. Optional values always state their default:

```go
type Settings struct {
	DatabaseURL url.URL
	Address     string
	Debug       bool
	SecretKey   env.Secret
}

var settings Settings
schema := env.New(
	env.Required("DATABASE_URL", &settings.DatabaseURL),
	env.Optional("ADDRESS", &settings.Address, ":8000"),
	env.Optional("DEBUG", &settings.Debug, false),
	env.Required("SECRET_KEY", &settings.SecretKey),
)

if err := schema.Load(); err != nil {
	return err
}
```

`Load` validates the complete schema and assigns nothing when any declaration
fails. Call it before opening a database, starting background work, or listening
for HTTP traffic. Errors report every missing or malformed variable without
printing values.

A required variable that is set to nothing, or to white space only, fails like a
missing one, with `NAME is required: it is set but empty`. This holds for every
type, so a server with `SESSION_SECRET=` does not start.

Supported destination types are strings, booleans, signed integers,
`time.Duration`, `url.URL`, `[]string` (comma-separated), and `env.Secret`. A secret prints as `[REDACTED]`;
call `Reveal` only at the integration boundary that consumes it.

## `.env` behavior

`Load` reads `.env` from the current working directory by default. Process
environment values take precedence. This supports local development without
allowing a checked-out file to override deployment configuration.

A dollar sign is an ordinary character, unquoted, in double quotes and in single
quotes: no value is built from another one. A backslash before a dollar sign is
dropped in unquoted and double-quoted values and kept in single quotes.

Production entry points may disable file loading explicitly:

```go
err := schema.Load(env.WithoutDotEnv())
```

Tests and isolated launchers should pass `WithEnvironment` instead of mutating
the process environment. `WithWorkingDirectory` selects an isolated `.env`
location.

Never commit a `.env` file containing secrets.

Generated HTTP projects declare `DATABASE_URL` and `SESSION_SECRET` as
required. `DEBUG` defaults to `false`, `PORT` to `0`, which means not set, and
`TRUST_PROXY_HEADERS` defaults to `false` — set it where a platform proxy
terminates TLS in front of a port only that proxy can reach, and see the reverse
proxy section of `docs/http-runtime.md` for what each mistake costs. The full
schema is validated before `cmd/server` opens the database or a network
listener.
Database-only management commands intentionally load only `DATABASE_URL`;
source scaffolding and unit tests load neither.

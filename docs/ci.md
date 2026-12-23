# Continuous integration

CI uses the same entry point locally and on GitHub:

```bash
scripts/ci.sh format
scripts/ci.sh dependencies
scripts/ci.sh licenses
scripts/ci.sh build
scripts/ci.sh vet
scripts/ci.sh race
scripts/ci.sh generated
scripts/ci.sh sqlite-integration

GODJANGO_TEST_DATABASE_URL=postgres://... scripts/ci.sh integration
GODJANGO_TEST_DATABASE_URL=postgres://... DISPLAY=:99 scripts/ci.sh e2e
```

The PostgreSQL and browser gates fail immediately with actionable messages when
their required database or headed display is missing. CI uses PostgreSQL
18.4-alpine3.23 by immutable digest and Chrome for Testing 151.0.7922.71.
Chrome's sandbox remains enabled locally. The disposable GitHub-hosted Ubuntu
runner alone passes `--no-sandbox` because its AppArmor policy blocks Chrome's
user-namespace sandbox; the suite loads only its loopback generated app.

All actions are pinned to full commit SHAs. Go module and build caches key from
`go.sum` and `e2e/go.sum`. Failure artifacts retain gate logs for 14 days; browser failures also
retain every screenshot already written under `test-results/auth-e2e/`.

The browser suite lives in its own module, `e2e/go.mod`, so chromedp stays out
of the framework's `go.mod`. The dependency, build and vet gates check both
modules.

The license gate scans the framework module and the `e2e` module with go-licenses
v1.6.0. First-party packages are excluded because this check governs
third-party compatibility. Accepted third-party licenses are MIT, Apache-2.0,
BSD-2-Clause, and BSD-3-Clause; embedded HTMX and Alpine notices remain in
`THIRD_PARTY_NOTICES.md`.

Repository administrators must require these checks on `main`:

- Static
- Race
- Generated project
- PostgreSQL integration
- Browser E2E

Draft pull requests may remain intentionally red during TDD, but must be marked
ready and pass every required check before merge.

## Tests of known bugs

A bug that is known and not fixed yet already has its test, in a file named
`knownbug_*_test.go`. The test asserts the intended behaviour and carries the
number of the issue in its name. Its first line, `knownbug.Expect(t, issue,
failure)`, runs it in a child process and expects it to fail with the message
the issue describes; the suite then reports it as skipped, with that number.

When the bug is fixed the test passes, and CI is red until the line is removed.
Do that in the pull request that closes the issue, and rename the file. To see
the failure itself:

```bash
GODJANGO_KNOWN_BUG_TEST=TestIssue47Name go test -run '^TestIssue47Name$' ./management
```

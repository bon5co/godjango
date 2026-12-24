#!/usr/bin/env bash
set -euo pipefail

gate="${1:-}"

require_database() {
  if [[ -z "${GODJANGO_TEST_DATABASE_URL:-}" ]]; then
    echo "GODJANGO_TEST_DATABASE_URL is required for the $gate gate" >&2
    exit 2
  fi
}

case "$gate" in
  format)
    # A loop, not mapfile: the bash that macOS ships is 3.2.
    go_files=()
    while IFS= read -r file; do
      go_files+=("$file")
    done < <(git ls-files '*.go')
    unformatted="$(gofmt -l "${go_files[@]}")"
    if [[ -n "$unformatted" ]]; then
      echo "gofmt required:" >&2
      echo "$unformatted" >&2
      exit 1
    fi
    go run github.com/a-h/templ/cmd/templ@v0.3.1020 generate
    git diff --exit-code -- web/view
    ;;
  dependencies)
    go mod tidy -diff
    go mod verify
    # The browser suite is its own module so chromedp never enters the
    # framework's go.mod.
    (cd e2e && go mod tidy -diff && go mod verify)
    ;;
  licenses)
    # go-licenses does not classify mathutil's BSD-3-Clause text, even though
    # its module contains a LICENSE. Check the exact notice separately.
    go mod download modernc.org/mathutil
    mathutil_dir="$(go list -m -f '{{.Dir}}' modernc.org/mathutil)"
    cmp scripts/licenses/mathutil.LICENSE "$mathutil_dir/LICENSE"
    go run github.com/google/go-licenses@v1.6.0 \
      check ./... \
      --ignore github.com/bon5co/godjango \
      --ignore modernc.org/mathutil \
      --allowed_licenses=MIT,Apache-2.0,BSD-2-Clause,BSD-3-Clause
    (cd e2e && GOFLAGS="-tags=e2e" go run github.com/google/go-licenses@v1.6.0 \
      check ./... \
      --ignore github.com/bon5co/godjango \
      --ignore modernc.org/mathutil \
      --allowed_licenses=MIT,Apache-2.0,BSD-2-Clause,BSD-3-Clause)
    ;;
  build)
    go build ./...
    (cd e2e && go test -tags=e2e ./... -run '^$')
    ;;
  vet)
    go vet ./...
    (cd e2e && go vet -tags=e2e ./...)
    ;;
  vulnerabilities)
    # Fails on a vulnerability that the code reaches, not on one that only
    # sits in a required module.
    go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
    # The browser suite is test files only, behind the e2e build tag.
    (cd e2e && go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 -test -tags=e2e ./...)
    ;;
  race)
    go test -race ./...
    ;;
  generated)
    go test -count=1 ./management \
      -run 'TestStartProject|TestStartApp|TestGeneratedProject'
    ;;
  integration)
    require_database
    go test -tags=integration -count=1 ./...
    ;;
  sqlite-integration)
    go test -tags=sqlite_integration -count=1 ./database ./migrations ./auth ./management
    ;;
  e2e)
    require_database
    if [[ -z "${WAYLAND_DISPLAY:-}" && -z "${DISPLAY:-}" ]]; then
      echo "a headed WAYLAND_DISPLAY or DISPLAY is required for the e2e gate" >&2
      exit 2
    fi
    cd e2e
    go test -tags=e2e -count=1 -v ./...
    ;;
  *)
    echo "usage: scripts/ci.sh {format|dependencies|licenses|vulnerabilities|build|vet|race|generated|integration|sqlite-integration|e2e}" >&2
    exit 2
    ;;
esac

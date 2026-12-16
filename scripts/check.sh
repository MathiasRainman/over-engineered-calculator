#!/bin/sh
# The full gate: the same script runs in pre-push and in CI.
# Plain POSIX sh: no pipefail, so every pipeline whose failure matters is
# split into steps through temporary files.
set -eu

cd "$(dirname "$0")/.."

need() {
	# need <command> <how to install it>
	if ! command -v "$1" >/dev/null 2>&1; then
		printf 'check: %s not found; %s\n' "$1" "$2" >&2
		exit 1
	fi
}

need git "install git (generated-code drift check and file listing need it)"
need go "install Go (version in go.mod)"
need gofmt "install Go (gofmt ships with it)"
need awk "install awk (any POSIX awk)"
need sha256sum "install coreutils (sha256sum)"
need xargs "install findutils (xargs)"
need grep "install grep"
need cmp "install diffutils (cmp; scripts/wasm.sh uses it)"
need node "install Node.js (CI uses 26); it runs the page JavaScript tests, nothing else"
# Only rustup reads magnitude/rust-toolchain.toml. Put its proxies first on
# PATH, so that a cargo from the system's package manager cannot ignore the
# pinned version or be missing the wasm target.
rustup_bin="${CARGO_HOME:-$HOME/.cargo}/bin"
if [ -x "$rustup_bin/rustup" ]; then
	PATH="$rustup_bin:$PATH"
	export PATH
fi
need cargo "install Rust via rustup (https://rustup.rs); magnitude/rust-toolchain.toml pins the version"

if ! git rev-parse --git-dir >/dev/null 2>&1; then
	echo "check: not inside a git work tree; the drift check needs git" >&2
	exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

tool() {
	go tool -modfile=tools/go.mod "$@"
}

step() {
	printf '==> %s\n' "$1"
}

# generated_files lists the Go files that carry a "Code generated" header,
# tracked or untracked-but-not-ignored, so it works before the first commit
# and never touches build outputs. It fails when git fails or nothing is found.
generated_files() {
	git ls-files -z --cached --others --exclude-standard -- '*.go' >"$tmp/all" || return 1
	# grep exits 1 when a batch has no match (xargs then exits 123); an empty
	# result is caught by snapshot, so the exit status is not used here.
	xargs -0 -r grep -l -e '^// Code generated .* DO NOT EDIT\.$' <"$tmp/all" >"$tmp/gen" || true
	sort "$tmp/gen"
}

# snapshot prints "hash  path" for every generated file.
snapshot() {
	generated_files >"$tmp/list" || return 1
	if [ ! -s "$tmp/list" ]; then
		echo "check: found no generated Go files; the drift check would be vacuous" >&2
		return 1
	fi
	xargs sha256sum <"$tmp/list"
}

# section prints the "## Invariants" section of a markdown file.
section() { awk '/^## /{p=($0=="## Invariants")} p' "$1"; }

# require_body fails unless the section has at least one line after its heading.
require_body() {
	s=$(section "$1")
	if [ -z "$s" ] || [ "$(printf '%s\n' "$s" | sed '1d' | grep -c .)" -eq 0 ]; then
		printf 'check: %s has no non-empty "## Invariants" section\n' "$1" >&2
		exit 1
	fi
}

step "Rust has the wasm32-unknown-unknown target"
wasm_lib=$(cd magnitude && rustc --print target-libdir --target wasm32-unknown-unknown 2>/dev/null || true)
if [ -z "$wasm_lib" ] || [ ! -d "$wasm_lib" ]; then
	printf 'check: %s has no wasm32-unknown-unknown target; install Rust via rustup, which reads magnitude/rust-toolchain.toml\n' "$(command -v rustc)" >&2
	exit 1
fi

# The game service embeds magnitude as wasm (ADR 0008); go vet and the tests
# need the copy. It is not tracked, so the gate builds it here.
step "build magnitude.wasm for the game service"
scripts/wasm.sh

step "gofmt"
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
	printf 'not gofmt-formatted:\n%s\n' "$unformatted" >&2
	exit 1
fi

step "go vet"
go vet ./...

step "golangci-lint"
tool golangci-lint run

step "openapi lint"
(cd tools && go run ./speclint ../api/openapi.yaml ../api/calculateapi/openapi.yaml ../api/historyapi/openapi.yaml ../api/gameapi/openapi.yaml ../api/configapi/openapi.yaml ../api/deadletterapi/openapi.yaml)

step "dashboards and alert rules parse and use registered metrics"
# The services list their own series; obscheck reads every dashboard and rule
# file in deploy/observability against that list (ADR 0012).
go run ./internal/platform/telemetry/series >"$tmp/series"
# The platform reports a few series of its own, such as container restarts.
grep -v '^#' deploy/observability/platform-series >>"$tmp/series"
(cd tools && go run ./obscheck "$tmp/series" ../deploy/observability/dashboards ../deploy/observability/alerts)

step "go test -race"
# CI is set by GitHub Actions. Tests that need Postgres skip without Docker;
# the count is reported at the end and is a failure when CI is set.
if ! command -v docker >/dev/null 2>&1 || ! docker info >/dev/null 2>&1; then
	echo "check: Docker is not available; Postgres-backed tests will be skipped" >&2
fi
rc=0
go test -count=1 -race -v ./... >"$tmp/test.log" 2>&1 || rc=$?
if [ "$rc" -ne 0 ]; then
	cat "$tmp/test.log" >&2
	echo "check: go test failed (exit $rc)" >&2
	exit 1
fi
grep -E '^(ok|\?|FAIL)[[:space:]]' "$tmp/test.log" || true
# ADR 0012: one trace through the services, and the trace id in the logs.
# Each must have run (a skip is counted and fails in CI, below).
for name in TestOneTraceFollowsACalculation TestTraceFieldsInsideSpan; do
	if ! grep -q -E "^[[:space:]]*--- (PASS|SKIP): $name " "$tmp/test.log"; then
		printf 'check: %s did not run\n' "$name" >&2
		exit 1
	fi
done
skipped=$(grep -c -E '^[[:space:]]*--- SKIP:' "$tmp/test.log" || true)
grep -E '^[[:space:]]*--- SKIP:' "$tmp/test.log" >"$tmp/skips" || true

# The page scripts run unchanged in node:vm against a small stand-in for the
# browser (internal/web/jstest/page.mjs). Node is a test tool only.
step "page JavaScript tests (node --test)"
node --test internal/web/jstest/*.test.mjs

step "govulncheck"
tool govulncheck ./...

step "generate and check for drift"
before=$(snapshot)
scripts/generate.sh
after=$(snapshot)
if [ "$before" != "$after" ]; then
	echo "scripts/generate.sh changed generated files; commit the generated output" >&2
	exit 1
fi

step "invariants copy in AGENTS.md matches the handbook"
require_body AGENTS.md
require_body docs/handbook/rules.md
if [ "$(section AGENTS.md)" != "$(section docs/handbook/rules.md)" ]; then
	echo "the Invariants sections of AGENTS.md and docs/handbook/rules.md differ" >&2
	exit 1
fi

step "Postgres image in compose.yaml matches pgtest"
compose_pg=$(grep -o 'postgres:[^[:space:]]*@sha256:[0-9a-f]*' compose.yaml || true)
test_pg=$(grep -o 'postgres:[^"]*@sha256:[0-9a-f]*' internal/platform/pgtest/pgtest.go || true)
if [ -z "$compose_pg" ] || [ "$compose_pg" != "$test_pg" ]; then
	printf 'check: Postgres image differs: compose.yaml "%s", pgtest.go "%s"\n' "$compose_pg" "$test_pg" >&2
	exit 1
fi

step "Pub/Sub emulator image in compose.yaml matches emulator_test.go"
compose_ps=$(grep -o 'cloud-cli:[^[:space:]]*@sha256:[0-9a-f]*' compose.yaml || true)
test_ps=$(grep -o 'cloud-cli:[^"]*@sha256:[0-9a-f]*' internal/platform/pubsub/emulator_test.go || true)
if [ -z "$compose_ps" ] || [ "$compose_ps" != "$test_ps" ]; then
	printf 'check: Pub/Sub emulator image differs: compose.yaml "%s", emulator_test.go "%s"\n' "$compose_ps" "$test_ps" >&2
	exit 1
fi

step "actionlint"
tool actionlint

if [ -f magnitude/Cargo.toml ]; then
	step "cargo fmt"
	(cd magnitude && cargo fmt --check)

	step "cargo clippy"
	(cd magnitude && cargo clippy --all-targets -- -D warnings)

	step "cargo test"
	(cd magnitude && cargo test)
fi

step "skipped Go tests: $skipped"
if [ "$skipped" -ne 0 ]; then
	cat "$tmp/skips" >&2
	if [ -n "${CI:-}" ]; then
		echo "check: $skipped Go test(s) skipped while CI is set; a skipped test is a failure in CI" >&2
		exit 1
	fi
fi

step "all checks passed"

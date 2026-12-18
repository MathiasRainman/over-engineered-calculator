#!/bin/sh
# Smoke test against a running gateway: exercises every route with curl and
# exits non-zero on the first mismatch. It clears the demo user's history, with
# a token from scripts/token.sh (so Keycloak must be up too). History is
# eventually consistent, so reads that depend on a just-made calculation are
# polled for a few seconds (WAIT_SECONDS, default 15) before they fail. It
# also plays the demo user's game a little (presses, a refused purchase, a
# calculation bonus); that game is kept, as a player's would be.
#
# It also changes two runtime settings on the config service (CONFIG_URL, not
# behind the gateway) as the demo user, who has the role config-writer, one
# at a time: calculate.max_length and game.mantissa_places. It waits until
# the service applies each and puts the old value back, also on failure:
# when the key held no stored value before, it is unset again (null), so it
# goes on following the catalogue's default.
#
# Last, it publishes a message no consumer can decode straight to the
# emulator, through `docker compose exec` (the emulator has no published
# port; COMPOSE_PROJECT_NAME and COMPOSE_FILE pick the stack), and waits until
# both history and game have dead-lettered it after five deliveries and the
# deadletter service (DEADLETTER_URL) lists it, for up to
# DEAD_LETTER_WAIT_SECONDS (default 180): the backoff alone takes about 90 s.
# It then replays one, which dead-letters again a minute later as a new row.
#
#   docker compose up --build -d && scripts/smoke.sh
#   BASE_URL=http://127.0.0.1:9090 CONFIG_URL=http://127.0.0.1:9091 DEADLETTER_URL=http://127.0.0.1:9092 scripts/smoke.sh
set -eu

BASE_URL=${BASE_URL:-http://127.0.0.1:8080}
CONFIG_URL=${CONFIG_URL:-http://127.0.0.1:8081}
DEADLETTER_URL=${DEADLETTER_URL:-http://127.0.0.1:8082}
WAIT_SECONDS=${WAIT_SECONDS:-15}
DEAD_LETTER_WAIT_SECONDS=${DEAD_LETTER_WAIT_SECONDS:-180}

for cmd in curl jq docker base64; do
	command -v "$cmd" >/dev/null 2>&1 || { echo "smoke: $cmd is required" >&2; exit 2; }
done

tmp=$(mktemp)
# restore, when set, is a JSON settings change that undoes the smoke's own,
# made with the token in writer.
restore= writer=
cleanup() {
	if [ -n "$restore" ]; then
		curl -sS -o /dev/null -X PATCH -H "Authorization: Bearer $writer" -H 'Content-Type: application/json' \
			--data-binary "$restore" "$CONFIG_URL/v1/settings" || echo "smoke: could not restore $restore" >&2
	fi
	rm -f "$tmp"
}
trap cleanup EXIT

fail() {
	printf 'FAIL: %s\n' "$1" >&2
	if [ -s "$tmp" ]; then
		printf 'body: %s\n' "$(cat "$tmp")" >&2
	fi
	exit 1
}

# TOKEN, when set, is sent as the bearer token.
TOKEN=
# TARGET is the service requests go to: the gateway, config for settings or
# deadletter for the dead letters.
TARGET=$BASE_URL

# request METHOD PATH [JSON]: prints the status code, leaves the body in $tmp.
request() {
	auth="Authorization:" # an empty value sends no header
	[ -z "$TOKEN" ] || auth="Authorization: Bearer $TOKEN"
	if [ $# -ge 3 ]; then
		curl -sS -o "$tmp" -w '%{http_code}' -X "$1" -H "$auth" -H 'Content-Type: application/json' --data-binary "$3" "$TARGET$2"
	else
		curl -sS -o "$tmp" -w '%{http_code}' -X "$1" -H "$auth" "$TARGET$2"
	fi
}

# expect METHOD PATH [JSON] -- STATUS JQ_FILTER: the filter must print true.
expect() {
	method=$1 path=$2
	shift 2
	if [ "$1" = "--" ]; then
		status=$(request "$method" "$path") || fail "$method $path: curl failed"
		shift
	else
		status=$(request "$method" "$path" "$1") || fail "$method $path: curl failed"
		shift 2
	fi
	want=$1 filter=$2
	[ "$status" = "$want" ] || fail "$method $path: status $status, want $want"
	if [ "$filter" != "" ]; then
		[ "$(jq -r "$filter" "$tmp" 2>/dev/null)" = "true" ] || fail "$method $path: $filter"
	fi
	printf 'ok   %s %s -> %s\n' "$method" "$path" "$status"
}

# eventually GET PATH STATUS JQ_FILTER: repeats the request every 0.5 s until the
# status and the filter match, or fails after WAIT_SECONDS.
eventually() {
	eventually_send GET "$@"
}

# eventually_send METHOD PATH [JSON] STATUS JQ_FILTER: eventually for any method.
eventually_send() {
	method=$1 path=$2
	shift 2
	body=
	if [ $# -eq 3 ]; then
		body=$1
		shift
	fi
	want=$1 filter=$2
	tries=$((WAIT_SECONDS * 2))
	while :; do
		if [ -n "$body" ]; then
			status=$(request "$method" "$path" "$body") || fail "$method $path: curl failed"
		else
			status=$(request "$method" "$path") || fail "$method $path: curl failed"
		fi
		if [ "$status" = "$want" ] && [ "$(jq -r "$filter" "$tmp" 2>/dev/null)" = "true" ]; then
			break
		fi
		tries=$((tries - 1))
		[ "$tries" -gt 0 ] || fail "$method $path: no match within ${WAIT_SECONDS}s (status $status, want $want): $filter"
		sleep 0.5
	done
	printf 'ok   %s %s -> %s (eventually)\n' "$method" "$path" "$status"
}

expect GET /healthz -- 200 '.status == "ok"'
expect GET /readyz -- 200 '.status == "ok"'
expect GET /openapi.yaml -- 200 ''
grep -q '^openapi: 3' "$tmp" || fail "GET /openapi.yaml: not the contract"
expect GET /docs/ -- 200 ''
grep -qi 'swagger' "$tmp" || fail "GET /docs/: not Swagger UI"

# The web page is HTML, outside the contract, so it is checked by hand.
got=$(curl -sS -o "$tmp" -w '%{http_code} %{content_type}' "$BASE_URL/") || fail "GET /: curl failed"
[ "$got" = "200 text/html; charset=utf-8" ] || fail "GET /: got $got, want 200 text/html; charset=utf-8"
grep -q 'hx-post="/web/calculate"' "$tmp" || fail "GET /: not the calculator page"
grep -q 'href="/auth/login"' "$tmp" || fail "GET /: no login link"
printf 'ok   GET / -> 200 html\n'
# The settings page needs a session whose user has the role config-writer;
# smoke has no browser session, so it checks that anyone else is refused.
got=$(curl -sS -o "$tmp" -w '%{http_code}' "$BASE_URL/settings") || fail "GET /settings: curl failed"
[ "$got" = 403 ] || fail "GET /settings: got $got, want 403"
grep -q 'needs the role config-writer' "$tmp" || fail "GET /settings: not the settings refusal"
printf 'ok   GET /settings -> 403 html\n'
# The dead-letters page likewise needs the role deadletter-operator.
got=$(curl -sS -o "$tmp" -w '%{http_code}' "$BASE_URL/dead-letters") || fail "GET /dead-letters: curl failed"
[ "$got" = 403 ] || fail "GET /dead-letters: got $got, want 403"
grep -q 'need the role deadletter-operator' "$tmp" || fail "GET /dead-letters: not the dead-letters refusal"
printf 'ok   GET /dead-letters -> 403 html\n'

# Anonymous: calculating works, the history needs a login, a bad token is refused.
expect POST /v1/calculations '{"expression":"1 + 1"}' -- 201 '.result == "2"'
expect POST /v1/calculations '{"expression":"7"}' -- 201 '.result == "7" and has("steps") == false'
expect GET /v1/calculations -- 401 '.status == 401'
expect DELETE /v1/calculations -- 401 '.status == 401'
expect DELETE /v1/me/data -- 401 '.status == 401'
TOKEN=not-a-token
expect GET /v1/calculations -- 401 '.status == 401'
TOKEN=$("$(dirname "$0")/token.sh") || fail "scripts/token.sh: no token for the demo user"
demo=$TOKEN

# Carry the One on the server (ADR 0008). The demo user's game persists, so
# these hold for any state: a press counts, a real calculation counts (its
# bonus within the allowance) through the topic, and the leaderboard names demo. Anonymous, it is a 401.
TOKEN=
expect GET /v1/game -- 401 '.status == 401'
TOKEN=$demo
expect GET /v1/game -- 200 '(.balance.display | type) == "string" and (.operators | length) == 11 and .refactor.threshold.exponent >= 6'
calcs=$(jq -r .calculations "$tmp")
expect POST /v1/game/presses '{"count":1}' -- 200 '.accepted <= 1 and .game.presses >= .accepted'
expect POST /v1/game/presses '{"count":0}' -- 400 '.errors[0].field == "count"'
expect POST /v1/game/purchases '{"kind":"operator","id":"abacus"}' -- 400 '.errors[0].field == "id"'
expect POST /v1/game/purchases '{"kind":"operator","id":"adr"}' -- 409 '.status == 409'
expect GET '/v1/game/leaderboard?limit=100' -- 200 '[.entries[].username] | index("demo") != null'
expect POST /v1/calculations '{"expression":"6 * 7"}' -- 201 '.result == "42"'
paid=$(jq -r .id "$tmp")
eventually /v1/game 200 ".calculations > $calcs"
# Let history store it too, so the clear below leaves nothing behind.
eventually "/v1/calculations/$paid" 200 ".id == \"$paid\""

expect DELETE /v1/calculations -- 204 ''

expect POST /v1/calculations '{"expression":"0.1 + 0.2"}' -- 201 \
	'.result == "0.3" and .exact == true and .canonical == "0.1 + 0.2" and .precision == 34 and .steps == [{"text":"0.1 + 0.2","value":"0.3","exact":true}]'
first=$(jq -r .id "$tmp")
expect POST /v1/calculations '{"expression":"sin(30)","angle_unit":"degrees"}' -- 201 \
	'.result == "0.5" and .angle_unit == "degrees"'
expect POST /v1/calculations '{"expression":"1/3","precision":5}' -- 201 \
	'.result == "0.33333" and .exact == false and .steps == [{"text":"1 / 3","value":"0.33333","exact":false}]'
last=$(jq -r .id "$tmp")

# The events reach history a moment after the 201s: wait for the third entry
# to show before reading pages from the list.
eventually "/v1/calculations/$first" 200 ".id == \"$first\" and .result == \"0.3\" and .steps[0].text == \"0.1 + 0.2\""
eventually /v1/calculations 200 \
	"(.items | length) == 3 and .items[0].id == \"$last\" and .next_cursor == null"
expect GET '/v1/calculations?limit=2' -- 200 '(.items | length) == 2 and (.next_cursor | type) == "string"'
cursor=$(jq -r .next_cursor "$tmp")
expect GET "/v1/calculations?limit=2&cursor=$cursor" -- 200 \
	"(.items | length) == 1 and .items[0].id == \"$first\" and .next_cursor == null"

expect POST /v1/calculations '{"expression":"2 * (3 +"}' -- 422 \
	'.kind == "syntax" and .position == 8 and .type == "urn:problem:calculator:expression"'
expect POST /v1/calculations '{"expression":"1/0"}' -- 422 '.kind == "division_by_zero"'
expect POST /v1/calculations '{"expression":"1","precision":0}' -- 400 '.errors[0].field == "precision"'
expect GET '/v1/calculations?cursor=nonsense' -- 400 '.errors[0].field == "cursor"'
expect GET /v1/calculations/00000000-0000-0000-0000-000000000000 -- 404 '.status == 404'
expect GET /nope -- 404 '.type == "about:blank"'
expect PUT /v1/calculations -- 405 '.status == 405'

expect GET /v1/calculations -- 200 '(.items | length) == 3'
expect DELETE /v1/calculations -- 204 ''
expect GET /v1/calculations -- 200 '(.items | length) == 0'

# Runtime settings (ADR 0010): the snapshot is open, a change needs the role
# config-writer and passes the catalogue, and a change reaches the running
# calculate through the topic config-changed without a restart.
long='{"expression":"1 + 2 + 3"}' # 9 bytes
TARGET=$CONFIG_URL
expect GET /v1/settings -- 200 '.version >= 0 and (.settings["calculate.max_length"] | test("^[0-9]+$")) and (.stored | type) == "array"'
old=$(jq -r '.settings["calculate.max_length"]' "$tmp")
was_stored=$(jq -r '.stored | index("calculate.max_length") != null' "$tmp")
writer=$TOKEN
TOKEN=
expect PATCH /v1/settings '{"settings":{"calculate.max_length":"8"}}' -- 401 '.status == 401'
TOKEN=$writer
expect PATCH /v1/settings '{"settings":{"calculate.max_length":"0"}}' -- 400 '.errors[0].field == "settings.calculate.max_length"'
if [ "$was_stored" = true ]; then
	restore="{\"settings\":{\"calculate.max_length\":\"$old\"}}"
else
	restore='{"settings":{"calculate.max_length":null}}'
fi
expect PATCH /v1/settings '{"settings":{"calculate.max_length":"8"}}' -- 200 '.settings["calculate.max_length"] == "8"'
TARGET=$BASE_URL TOKEN=
eventually_send POST /v1/calculations "$long" 422 '.kind == "limit"'
TARGET=$CONFIG_URL TOKEN=$writer
expect PATCH /v1/settings "$restore" -- 200 \
	".settings[\"calculate.max_length\"] == \"$old\" and (.stored | index(\"calculate.max_length\") | if $was_stored then . != null else . == null end)"
restore=
# Anonymous, so the history stays empty.
TARGET=$BASE_URL TOKEN=
eventually_send POST /v1/calculations "$long" 201 '.result == "6"'

# The same for the game: one decimal place in every amount it shows.
TARGET=$CONFIG_URL TOKEN=$writer
expect GET /v1/settings -- 200 '.settings["game.mantissa_places"] | test("^[0-9]+$")'
old=$(jq -r '.settings["game.mantissa_places"]' "$tmp")
was_stored=$(jq -r '.stored | index("game.mantissa_places") != null' "$tmp")
if [ "$was_stored" = true ]; then
	restore="{\"settings\":{\"game.mantissa_places\":\"$old\"}}"
else
	restore='{"settings":{"game.mantissa_places":null}}'
fi
expect PATCH /v1/settings '{"settings":{"game.mantissa_places":"1"}}' -- 200 '.settings["game.mantissa_places"] == "1"'
TARGET=$BASE_URL TOKEN=$demo
eventually /v1/game 200 '.multiplier.display | test("^[0-9]+\\.[0-9]([^0-9].*)?$")'
TARGET=$CONFIG_URL TOKEN=$writer
expect PATCH /v1/settings "$restore" -- 200 \
	".settings[\"game.mantissa_places\"] == \"$old\" and (.stored | index(\"game.mantissa_places\") | if $was_stored then . != null else . == null end)"
restore=
TARGET=$BASE_URL

# Dead letters (ADR 0011): a message that cannot be decoded is nacked by
# history and game five times each, reaches both dead-letter topics, and is
# listed, without its payload, to the demo user, who has the role
# deadletter-operator. The event id is not a UUID, so it is new on every run
# and poison on its own.
event="smoke-$(date +%s)-$$"
data=$(printf 'smoke poison' | base64)
published=$(cd "$(dirname "$0")/.." && docker compose exec -T pubsub curl -sS -X POST -H 'Content-Type: application/json' \
	--data-binary "{\"messages\":[{\"data\":\"$data\",\"attributes\":{\"event_id\":\"$event\",\"type\":\"CalculationPerformed\"}}]}" \
	http://127.0.0.1:8085/v1/projects/calculator-local/topics/calculations:publish) || fail "publish the poison message: docker compose exec failed"
printf '%s' "$published" | jq -e '.messageIds | length == 1' >/dev/null || fail "publish the poison message: $published"
printf 'ok   poison message %s published to calculations\n' "$event"
TARGET=$DEADLETTER_URL TOKEN=
expect GET /healthz -- 200 '.status == "ok"'
expect GET /readyz -- 200 '.status == "ok"'
expect GET /v1/dead-letters -- 401 '.status == 401'
TOKEN=$("$(dirname "$0")/token.sh") || fail "scripts/token.sh: no token for the demo user"
mine="[.items[] | select(.event_id == \"$event\")]"
WAIT_SECONDS=$DEAD_LETTER_WAIT_SECONDS eventually '/v1/dead-letters?limit=100' 200 \
	"($mine | map(.source_subscription) | sort) == [\"game-calculations\", \"history-calculations\"] and ($mine | all(.status == \"dead\" and .delivery_attempts == 5 and .type == \"CalculationPerformed\" and has(\"payload\") == false))"
id=$(jq -r "$mine | map(select(.source_subscription == \"history-calculations\"))[0].id" "$tmp")
game_id=$(jq -r "$mine | map(select(.source_subscription == \"game-calculations\"))[0].id" "$tmp")
expect GET '/v1/dead-letters?limit=0' -- 400 '.errors[0].field == "limit"'
expect POST "/v1/dead-letters/$id/replay" -- 202 '.status == "replayed" and .replayed_by != null and has("payload") == false'
expect POST "/v1/dead-letters/$id/replay" -- 409 '.status == 409'
expect POST /v1/dead-letters/00000000-0000-0000-0000-000000000000/replay -- 404 '.status == 404'
# Bulk replay answers per id: the history copy was replayed above, the game
# copy is replayed now, and an unknown id is not found.
expect POST /v1/dead-letters/replay "{\"ids\":[\"$id\",\"$game_id\",\"00000000-0000-0000-0000-000000000000\"]}" -- 200 \
	'.results | map(.outcome) == ["already_replayed", "replayed", "not_found"]'
expect POST /v1/dead-letters/replay '{"ids":[]}' -- 400 '.errors[0].field == "ids"'

echo "smoke: all checks passed against $BASE_URL"

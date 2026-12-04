#!/bin/sh
# Prints an access token for the demo user from the local Keycloak, through
# the public client calculator-cli. For the API by hand:
#
#   curl -H "Authorization: Bearer $(scripts/token.sh)" http://127.0.0.1:8080/v1/calculations
set -eu

KEYCLOAK_URL=${KEYCLOAK_URL:-http://localhost:8180}
TOKEN_USER=${TOKEN_USER:-demo}
TOKEN_PASSWORD=${TOKEN_PASSWORD:-demo}

command -v jq >/dev/null 2>&1 || { echo "token: jq is required" >&2; exit 2; }

curl -sS --fail-with-body "$KEYCLOAK_URL/realms/calculator/protocol/openid-connect/token" \
	-d grant_type=password -d client_id=calculator-cli -d scope=openid \
	--data-urlencode "username=$TOKEN_USER" --data-urlencode "password=$TOKEN_PASSWORD" |
	jq -er .access_token

#!/bin/bash
# The keycloak-setup service of compose.yaml, for the cluster: sets the web
# client's secret and public addresses, the demo user and its realm roles
# config-writer (ADR 0010) and deadletter-operator (ADR 0011). Running it
# again is harmless.
set -eu

kcadm=/opt/keycloak/bin/kcadm.sh
calc_url="https://$CALC_HOST"

# Keycloak may still be starting; wait up to 10 minutes.
for attempt in $(seq 1 60); do
	if $kcadm config credentials --server http://keycloak:8080 --realm master \
		--user "$KEYCLOAK_ADMIN_USERNAME" --password "$KEYCLOAK_ADMIN_PASSWORD"; then
		break
	fi
	if [ "$attempt" = 60 ]; then
		echo "keycloak did not answer" >&2
		exit 1
	fi
	sleep 10
done

client=$($kcadm get clients -r calculator -q clientId=calculator-web --fields id --format csv --noquotes)
$kcadm update "clients/$client" -r calculator \
	-s "secret=$OIDC_CLIENT_SECRET" \
	-s "redirectUris=[\"$calc_url/auth/callback\"]" \
	-s "webOrigins=[\"$calc_url\"]" \
	-s "attributes.\"post.logout.redirect.uris\"=$calc_url/"

if [ -z "$($kcadm get users -r calculator -q username=demo -q exact=true --fields id --format csv --noquotes)" ]; then
	$kcadm create users -r calculator -s username=demo -s enabled=true -s emailVerified=true \
		-s email=demo@example.com -s firstName=Demo -s lastName=User
fi
$kcadm set-password -r calculator --username demo --new-password "$DEMO_PASSWORD"

ensure_role() {
	local role=$1 description=$2
	if [ -z "$($kcadm get roles -r calculator -q search="$role" --fields name --format csv --noquotes | grep -x "$role" || true)" ]; then
		$kcadm create roles -r calculator -s name="$role" -s description="$description"
	fi
	$kcadm add-roles -r calculator --uusername demo --rolename "$role"
}
ensure_role config-writer 'May change the runtime settings in the config service'
ensure_role deadletter-operator 'May list and replay the dead letters in the deadletter service'

echo "ok: client secret and addresses, demo user and its roles config-writer and deadletter-operator"

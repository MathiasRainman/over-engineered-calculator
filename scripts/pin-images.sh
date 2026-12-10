#!/bin/sh
# Pins the six service images in deploy/k8s to digests and writes the rendered
# manifests to stdout. The deploy workflow runs it (ADR 0009). It changes
# deploy/k8s/kustomization.yaml in place, so run it on a checkout you throw
# away. It fails unless every service image in the result is named by digest.
#
#   scripts/pin-images.sh DIGESTS >rendered.yaml
#
# DIGESTS has one line per service: `gateway sha256:<64 hex digits>`.
set -eu

[ $# -eq 1 ] || { echo "usage: pin-images.sh DIGESTS" >&2; exit 2; }
digests=$1
services="gateway calculate history game config deadletter"
root=$(cd "$(dirname "$0")/.." && pwd)

for service in $services; do
	digest=$(awk -v service="$service" '$1 == service { print $2 }' "$digests")
	echo "$digest" | grep -Eq '^sha256:[0-9a-f]{64}$' || { echo "pin-images: no digest for $service in $digests" >&2; exit 1; }
	(cd "$root/deploy/k8s" && kustomize edit set image "REGISTRY/$service=REGISTRY/$service@$digest")
done

rendered=$(mktemp)
trap 'rm -f "$rendered"' EXIT
kustomize build "$root/deploy/k8s" >"$rendered"

# shellcheck source=/dev/null
. "$root/deploy/k8s/params.env"
for service in $services; do
	digest=$(awk -v service="$service" '$1 == service { print $2 }' "$digests")
	found=$(grep -E "^ +image: $REGISTRY/$service[:@]" "$rendered" | sed 's/^ *image: //' | sort -u)
	if [ "$found" != "$REGISTRY/$service@$digest" ]; then
		echo "pin-images: $service renders as '$found', not $REGISTRY/$service@$digest" >&2
		exit 1
	fi
done
cat "$rendered"

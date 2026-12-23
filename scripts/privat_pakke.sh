#!/usr/bin/env bash
# Make sure the image package exists and is closed to strangers BEFORE any code is uploaded to it.
# GitHub cannot turn a public package private again. An empty note is pushed first, and then asked
# for without a login: only a clear refusal is proof.
set -euo pipefail
image="$1"
name="${image#ghcr.io/}"
answer="${RUNNER_TEMP:-/tmp}/token.json"

printf 'FROM scratch\nCOPY <<EOF /note\nstart\nEOF\n' |
  docker buildx build --quiet --provenance=false --push --tag "$image:start" -

for attempt in 1 2 3; do
  status="$(curl -sS -o "$answer" -w '%{http_code}' \
    "https://ghcr.io/token?service=ghcr.io&scope=repository:$name:pull" || true)"
  if [ "$status" = 200 ]; then
    token="$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["token"])' "$answer")"
    status="$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $token" \
      -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json' \
      "https://ghcr.io/v2/$name/manifests/start" || true)"
    if [ "$status" = 200 ]; then
      echo "::error::Pakken $name er offentlig. Koden er ikke sendt." >&2
      exit 1
    fi
  fi
  case "$status" in
    401 | 403) echo "Pakken $name er privat."; exit 0 ;;
  esac
  sleep $((attempt * 5))
done
echo "::error::Det kunne ikke bevises, at pakken $name er privat (svar $status). Koden er ikke sendt." >&2
exit 1

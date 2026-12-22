#!/bin/sh
set -eu

tmp=$(mktemp -d)
trap 'rm -r "$tmp"' EXIT

# Stub Compose so a missing guard would let the build succeed.
for uid in 0 00; do
    if make tools-build ORPHEUS_UID="$uid" COMPOSE=true > "$tmp/log" 2>&1; then
        echo "Accepted container UID $uid"
        exit 1
    fi
    grep -q "Run make as a non-root user" "$tmp/log"
done

printf '#!/bin/sh\necho 0\n' > "$tmp/id"
chmod +x "$tmp/id"
if PATH="$tmp:$PATH" make tools-build ORPHEUS_UID=1000 COMPOSE=true > "$tmp/log" 2>&1; then
    echo "Accepted root on the host"
    exit 1
fi
grep -q "Run make as a non-root user" "$tmp/log"
PATH="$tmp:$PATH" make stop ORPHEUS_UID=0 COMPOSE=true

# Keep the fixture independent of the checkout and its .env files.
cp -R .docker .dockerignore Makefile docker-compose.yml "$tmp/"
cd "$tmp"
chmod 755 .
export COMPOSE_PROJECT_NAME="mm-check-$(basename "$tmp" | tr '[:upper:]' '[:lower:]' | tr -d .)"
export ORPHEUS_UID=33 ORPHEUS_GID=33
trap 'docker compose --profile tools down --volumes --rmi local; rm -r "$tmp"' EXIT

docker compose --profile tools config > config-33
ORPHEUS_GID=34 docker compose --profile tools config > config-34
for cache in mod-cache build-cache check-cache; do
    grep -F "name: ${COMPOSE_PROJECT_NAME}_$cache-33-33" config-33
    grep -F "name: ${COMPOSE_PROJECT_NAME}_$cache-33-34" config-34
done

# UID 33 already belongs to www-data in the Go base image.
docker compose run --build --rm --no-deps app sh -ec 'test "$(id -u)" = 33; test -w "$GOCACHE"; test -w /go/pkg/mod'
echo 'module example.com/checks' > go.mod
echo 'go 1.27.0' >> go.mod
printf 'package example\nfunc Value() interface{} { return nil }\n' > demo.go
if make gofix-check > log 2>&1; then
    echo "Expected gofix-check to fail"
    exit 1
fi
grep '^+func Value() any' log || { cat log; exit 1; }

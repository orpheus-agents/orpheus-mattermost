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
export ORPHEUS_UID=33 ORPHEUS_GID=34
export ORPHEUS_TOOLS_IMAGE="$COMPOSE_PROJECT_NAME-tools"
trap 'docker compose --profile tools down --volumes --rmi all; rm -r "$tmp"' EXIT

check_cache_names() {
    COMPOSE_PROJECT_NAME="$1" ORPHEUS_UID="$2" ORPHEUS_GID="$3" docker compose --profile tools config > config
    for cache in mod-cache build-cache check-cache; do
        grep -F "name: ${1}_$cache-$2-$3" config
    done
}
check_cache_names "$COMPOSE_PROJECT_NAME" 33 34
check_cache_names "$COMPOSE_PROJECT_NAME-other" 33 34
check_cache_names "$COMPOSE_PROJECT_NAME" 35 34
check_cache_names "$COMPOSE_PROJECT_NAME" 33 35

# UID 33 already belongs to www-data in the Go base image.
for service in app tools; do
    docker compose --profile tools run --build --rm --no-deps "$service" sh -ec '
        test "$(id -u)" = 33
        test "$(id -g)" = 34
        test -w "$GOCACHE"
        test -w /go/pkg/mod
    '
done
echo 'module example.com/checks' > go.mod
echo 'go 1.27.0' >> go.mod
printf 'package example\nfunc Value() interface{} { return nil }\n' > demo.go
if make gofix-check ORPHEUS_TOOLS_IMAGE="$ORPHEUS_TOOLS_IMAGE" > log 2>&1; then
    echo "Expected gofix-check to fail"
    exit 1
fi
grep '^+func Value() any' log || { cat log; exit 1; }

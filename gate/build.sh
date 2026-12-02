#!/usr/bin/env bash
# Builds mcp-gate: the login gate sigbit/mcp-auth-proxy (MIT), with one
# change – a login from Claude stays valid for 3 years instead of 24 hours,
# because claude.ai often doesn't renew connector logins.
#
#   gate/build.sh <output file>      (CC, GOOS, GOARCH, CGO_ENABLED from the caller)
set -euo pipefail

GATE_VERSION=v2.10.1 # v2.10.2 has a sign-in problem with claude.ai
MOD=github.com/sigbit/mcp-auth-proxy/v2
OUT=$(realpath -m "$1")
LIFESPAN='3 * 365 * 24 * time.Hour'

work=$(mktemp -d)
trap 'chmod -R u+w "$work"; rm -rf "$work"' EXIT

dir=$(cd "$work" && GOFLAGS=-mod=mod GOOS= GOARCH= CGO_ENABLED=0 go mod download -json "$MOD@$GATE_VERSION" | sed -n 's/^[[:space:]]*"Dir": "\(.*\)",*$/\1/p')
[ -f "$dir/go.mod" ] || {
	echo "couldn't download $MOD@$GATE_VERSION" >&2
	exit 1
}
cp -R "$dir" "$work/src"
chmod -R u+w "$work/src"

re='^[[:space:]]*(Access|Refresh)TokenLifespan:'
mapfile -t files < <(grep -rlE --include='*.go' "$re" "$work/src" | grep -v '_test\.go$')
[ ${#files[@]} -gt 0 ] || {
	echo "token lifespan not found in $GATE_VERSION" >&2
	exit 1
}
sed -i -E "s/^([[:space:]]*(Access|Refresh)TokenLifespan:[[:space:]]*).*$/\1${LIFESPAN},/" "${files[@]}"
for kind in Access Refresh; do
	grep -qE "^[[:space:]]*${kind}TokenLifespan:[[:space:]]*3 \* 365 \* 24 \* time\.Hour,$" "${files[@]}" || {
		echo "patch failed for ${kind}TokenLifespan" >&2
		exit 1
	}
done

(cd "$work/src" && go build -trimpath -ldflags '-s -w' -o "$OUT" .)
echo "built $OUT ($GATE_VERSION, logins valid 3 years)"

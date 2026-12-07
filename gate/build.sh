#!/usr/bin/env bash
# Builds mcp-gate: the login gate sigbit/mcp-auth-proxy (MIT), with one
# change – how long a login from Claude stays valid is read from
# MCP_GATE_LOGIN_DAYS (default 1095 days = 3 years) instead of the fixed
# 24 hours, because claude.ai often doesn't renew connector logins.
#
#   gate/build.sh <output file>      (CC, GOOS, GOARCH, CGO_ENABLED from the caller)
set -euo pipefail

GATE_VERSION=v2.10.6 # tested with claude.ai (v2.10.2 had a sign-in problem)
MOD=github.com/sigbit/mcp-auth-proxy/v2
OUT=$(realpath -m "$1")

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
[ ${#files[@]} -eq 1 ] || {
	echo "token lifespan not found in exactly one file in $GATE_VERSION" >&2
	exit 1
}
f=${files[0]}
sed -i -E "s/^([[:space:]]*(Access|Refresh)TokenLifespan:[[:space:]]*).*$/\1mcpGateLoginLifespan(),/" "$f"
for kind in Access Refresh; do
	grep -qE "^[[:space:]]*${kind}TokenLifespan:[[:space:]]*mcpGateLoginLifespan\(\),$" "$f" || {
		echo "patch failed for ${kind}TokenLifespan" >&2
		exit 1
	}
done

pkg=$(sed -n 's/^package \([a-z0-9_]*\).*/\1/p' "$f" | head -n 1)
cat >"$(dirname "$f")/mcp_gate_lifespan.go" <<EOF
package $pkg

import (
	"os"
	"strconv"
	"time"
)

// mcpGateLoginLifespan: how long a login stays valid, in days, from
// MCP_GATE_LOGIN_DAYS (1-3650). Default 1095 days (3 years).
func mcpGateLoginLifespan() time.Duration {
	days, err := strconv.Atoi(os.Getenv("MCP_GATE_LOGIN_DAYS"))
	if err != nil || days < 1 || days > 3650 {
		days = 1095
	}
	return time.Duration(days) * 24 * time.Hour
}
EOF
grep -q '"time"' "$f" || sed -i 's/^import (/import (\n\t"time"/' "$f"
printf '\nvar _ = time.Second // keeps the import if the patch removed its last use\n' >>"$f"

(cd "$work/src" && go build -trimpath -ldflags '-s -w' -o "$OUT" .)
echo "built $OUT ($GATE_VERSION, login time from MCP_GATE_LOGIN_DAYS, default 3 years)"

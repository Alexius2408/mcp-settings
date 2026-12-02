#!/usr/bin/env bash
# Downloads the Tailscale code into vendor/ and switches on HTTPS
# certificates for Android (Tailscale leaves them out on Android because the
# Tailscale app does that part; mcp-funnel runs without the app).
set -euo pipefail
cd "$(dirname "$0")"
go mod vendor
sed -i 's/ && !android//' vendor/tailscale.com/ipn/localapi/cert.go
sed -i 's/ || android//' vendor/tailscale.com/ipn/localapi/disabled_stubs.go
grep -q '^//go:build !ios && !js && !ts_omit_acme$' vendor/tailscale.com/ipn/localapi/cert.go
grep -q '^//go:build ios || js$' vendor/tailscale.com/ipn/localapi/disabled_stubs.go
echo "vendor ready (Android certificates on)"

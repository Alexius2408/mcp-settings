#!/data/data/com.termux/files/usr/bin/bash
# Removes the MCP settings app and every connector installed with it.
#
#   curl -fsSL https://raw.githubusercontent.com/Alexius2408/mcp-settings/main/uninstall.sh | bash
set -euo pipefail

YES=
for a in "$@"; do [ "$a" = --yes ] && YES=1; done

# ---- load the shared parts -------------------------------------------------
_get() { # _get path dest
	if [ -n "${AMCP_LOCAL_SRC:-}" ]; then
		cp "$AMCP_LOCAL_SRC/mcp-settings/$1" "$2"
	elif [ -n "${AMCP_GH_TOKEN:-}" ]; then
		curl -fsSL -H "Authorization: Bearer $AMCP_GH_TOKEN" -H 'Accept: application/vnd.github.raw' \
			"https://api.github.com/repos/${AMCP_OWNER:-Alexius2408}/mcp-settings/contents/$1?ref=main" -o "$2"
	else
		curl -fsSL "https://raw.githubusercontent.com/${AMCP_OWNER:-Alexius2408}/mcp-settings/main/$1" -o "$2"
	fi
}
_t=$(mktemp -d "${TMPDIR:-/data/data/com.termux/files/usr/tmp}/amcp-un.XXXXXX")
_get scripts/lib.sh "$_t/lib.sh"
_get scripts/uninstall.sh "$_t/uninstall.sh"
. "$_t/lib.sh"
. "$_t/uninstall.sh"
rm -rf "$_t"

TITLE="MCP Settings"
CONNECTORS=("phone-mcp|Phone MCP" "untis-mcp|Untis MCP" "phone-terminal-mcp|Phone Terminal MCP")

say ""
say "${B}Uninstall Android MCPs${N}"
[ -n "$SFX" ] && warn "TEST MODE: home $HOME, services end with -test"

found=()
for c in "${CONNECTORS[@]}"; do
	IFS='|' read -r repo t <<<"$c"
	if [ -f "$CONF/$repo.conf" ] || [ -d "$SVDIR/$repo$SFX" ] || [ -f "$HOME/.config/mcp-settings/installed/$repo$SFX.json" ]; then
		found+=("$c")
	fi
done

if [ -z "$YES" ]; then
	if [ ${#found[@]} -gt 0 ]; then
		say "This removes the settings app ${B}and${N} these connectors:"
		for c in "${found[@]}"; do say "  • ${c#*|}"; done
	else
		say "This removes the settings app."
	fi
	yes_no "Continue?" N || {
		say "Nothing was removed."
		exit 0
	}
fi

# ---- the connectors first ---------------------------------------------------
for c in "${found[@]}"; do
	IFS='|' read -r repo t <<<"$c"
	step "Removing $t"
	f=$(mktemp "$TMPDIR/amcp-un.XXXXXX")
	if fetch_file "$AMCP_OWNER/$repo" main uninstall.sh "$f"; then
		bash "$f" --from-settings --yes || warn "$t was not removed completely."
	else
		warn "Couldn't download the $t uninstaller."
	fi
	rm -f "$f"
done

# ---- the settings app and the shared parts ----------------------------------
step "Removing the settings app"
remove_service "mcp-settings$SFX"
for b in mcp-settings mcp-funnel mcp-gate amcp-tool; do remove_paths "$BIN/$b" "$BIN/$b.old" "$BIN/$b.new"; done
remove_paths "$HOME/.config/mcp-settings" "$HOME/.local/state/mcp-settings" "$HOME/.termux/boot/amcp-start"
ok "Settings app, login gate, Tailscale Funnel and autostart removed"

if [ -f "$CONF/rish.installed" ]; then
	remove_paths "$BIN/rish" "$BIN/rish_shizuku.dex"
	ok "Removed the Shizuku files (rish) the installer had copied"
fi

if [ -s "$CONF/packages" ]; then
	mapfile -t pk < <(sort -u "$CONF/packages")
	say ""
	say "The installer also installed these Termux packages: ${B}${pk[*]}${N}"
	if yes_no "Remove them too? (say no if you use them for something else)" N; then
		pkg uninstall -y "${pk[@]}" || warn "Some packages couldn't be removed."
	fi
fi

for app in "com.termux.boot|Termux:Boot" "com.termux.api|Termux:API"; do
	IFS='|' read -r p n <<<"$app"
	app_installed "$p" || continue
	if yes_no "Uninstall the app $n too? (say no if you use it for something else)" N; then
		am start -a android.intent.action.DELETE -d "package:$p" >/dev/null 2>&1 || true
		enter "Tap OK to uninstall $n"
	fi
done

command -v termux-wake-unlock >/dev/null 2>&1 && termux-wake-unlock || true
remove_paths "$CONF"
# leftovers of interrupted runs, and folders that are empty now
rm -rf "${TMPDIR:?}"/amcp-* 2>/dev/null || true
for d in "$BIN" "$HOME/.local/state" "$HOME/.local" "$HOME/.config" "$HOME/.cache" "$HOME/.termux/boot"; do rmdir "$d" 2>/dev/null || true; done

step "Done"
say "Everything the installer put on this phone is gone."
say "${D}Not changed: your Tailscale account (you can delete it at login.tailscale.com if you don't need it),${N}"
say "${D}Shizuku, and the battery setting \"Unrestricted\" for Termux (change it back in Settings → Apps → Termux if you want).${N}"

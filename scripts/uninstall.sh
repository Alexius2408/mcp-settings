# uninstall.sh – the remove steps every uninstaller shares (needs lib.sh).
# A connector's uninstall.sh sets NAME TITLE BINS(array) CONNECTOR_ID and
# optionally a function extra_cleanup, then calls connector_uninstall "$@".

# remove_service name → stops it, waits until runit let go, removes it and its logs
remove_service() {
	local s=$1
	[ -d "$SVDIR/$s" ] || return 0
	sv down "$SVDIR/$s" >/dev/null 2>&1 || true
	sv exit "$SVDIR/$s" >/dev/null 2>&1 || true
	local i
	for i in $(seq 1 10); do
		[ -e "$SVDIR/$s/supervise/pid" ] && [ -n "$(cat "$SVDIR/$s/supervise/pid" 2>/dev/null)" ] || break
		sleep 1
	done
	sleep 1
	rm -rf "${SVDIR:?}/$s" "$PREFIX/var/log/sv/$s"
	ok "Service $s removed"
}

remove_paths() { # remove_paths path...  (only inside $HOME)
	local p
	for p in "$@"; do
		case $p in "$HOME"/?*) ;; *) continue ;; esac
		[ -e "$p" ] || [ -L "$p" ] || continue
		chmod -R u+w "$p" 2>/dev/null || true
		rm -rf "$p"
	done
}

# unregister id name → takes the connector out of the settings app
settings_forget() {
	local id=$1 name=$2 cfg=$HOME/.config/mcp-settings
	remove_paths "$cfg/connectors/$id" "$cfg/installed/$name.json"
	if [ -f "$cfg/approved.json" ] && command -v jq >/dev/null 2>&1; then
		jq --arg id "$id" 'del(.[$id])' "$cfg/approved.json" >"$cfg/approved.json.new" && mv -f "$cfg/approved.json.new" "$cfg/approved.json"
	fi
	if [ -f "$cfg/last-inputs.json" ] && command -v jq >/dev/null 2>&1; then
		jq --arg id "$id/" 'with_entries(select(.key | startswith($id) | not))' "$cfg/last-inputs.json" >"$cfg/last-inputs.json.new" &&
			mv -f "$cfg/last-inputs.json.new" "$cfg/last-inputs.json"
	fi
}

# outside_steps title hostname → what can only be removed by hand: Claude and Tailscale
outside_steps() {
	local title=$1 host=$2
	step "Two things outside your phone"
	say "${B}1. Claude:${N} Settings → Connectors → ${B}$title${N} → ⋯ → ${B}Remove${N}."
	open_url "https://claude.ai/settings/connectors"
	enter "Remove the connector in Claude"
	if [ -n "$host" ]; then
		say "${B}2. Tailscale:${N} find ${B}$host${N} → ⋯ → ${B}Remove${N}."
		open_url "https://login.tailscale.com/admin/machines"
		enter "Remove the machine in Tailscale"
	fi
}

connector_uninstall() {
	local from_settings= yes=
	while [ $# -gt 0 ]; do
		case $1 in
		--from-settings) from_settings=1 ;;
		--yes) yes=1 ;;
		esac
		shift
	done

	say ""
	say "${B}Uninstall $TITLE${N}"
	[ -n "$SFX" ] && warn "TEST MODE: home $HOME, services end with -test"
	if [ ! -f "$(conf_file "$NAME")" ] && [ ! -d "$SVDIR/$NAME$SFX" ] && [ ! -e "$BIN/${BINS[0]}" ]; then
		ok "$TITLE is not installed – nothing to do"
		return 0
	fi
	if [ -z "$yes" ]; then
		yes_no "Remove $TITLE completely? Claude loses access to it." N || {
			say "Nothing was removed."
			return 0
		}
	fi

	local host
	host=$(conf_get "$NAME" ADDRESS)
	host=${host#https://}
	host=${host%%.*}

	step "Stopping and removing services"
	remove_service "$NAME-funnel$SFX"
	remove_service "$NAME-gate$SFX"
	remove_service "$NAME$SFX"

	if declare -F extra_cleanup >/dev/null; then extra_cleanup; fi

	step "Removing files"
	local b
	for b in "${BINS[@]}"; do remove_paths "$BIN/$b" "$BIN/$b.old" "$BIN/$b.new"; done
	remove_paths "$HOME/.config/$NAME" "$HOME/.config/$NAME-gate" \
		"$HOME/.local/state/$NAME" "$HOME/.local/state/$NAME-gate" "$HOME/.local/state/$NAME-funnel" \
		"$CONF/$NAME.conf"
	settings_forget "$CONNECTOR_ID" "$NAME$SFX"
	ok "Program, settings, logins and logs removed"

	outside_steps "$TITLE" "$host"
	ok "$TITLE is uninstalled"

	# last connector gone? then the settings app has nothing left to do
	if [ -z "$from_settings" ] && [ -x "$BIN/mcp-settings" ] && [ -z "$(ls -A "$HOME/.config/mcp-settings/installed" 2>/dev/null | grep -v '^mcp-settings')" ]; then
		say ""
		if yes_no "No connectors are left. Remove the settings app too?" Y; then
			local f
			f=$(mktemp "$TMPDIR/amcp-un.XXXXXX")
			fetch_file "$SETTINGS_REPO" main uninstall.sh "$f" && bash "$f" --yes
			rm -f "$f"
		fi
	fi
}

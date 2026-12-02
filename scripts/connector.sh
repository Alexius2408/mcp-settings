# connector.sh – the install / update steps every connector shares.
# A connector's install.sh sets these and then calls connector_main "$@":
#
#   NAME TITLE REPO_NAME BINS(array) PORT_MCP PORT_GATE PORT_TLS HOST
#   write_env       function: writes ~/.config/$NAME/env (gets $MCP_PORT $TOKEN)
#   server_cmd      function: prints the command line of the MCP server
#   after_install   optional function: extra steps (e.g. Shizuku)

load_lib() {
	local f
	f=$(mktemp "${TMPDIR:-/data/data/com.termux/files/usr/tmp}/amcp-lib.XXXXXX")
	if [ -n "${AMCP_LOCAL_SRC:-}" ]; then
		cp "$AMCP_LOCAL_SRC/mcp-settings/scripts/lib.sh" "$f"
	elif [ -n "${AMCP_GH_TOKEN:-}" ]; then
		curl -fsSL -H "Authorization: Bearer $AMCP_GH_TOKEN" -H 'Accept: application/vnd.github.raw' \
			"https://api.github.com/repos/${AMCP_OWNER:-Alexius2408}/mcp-settings/contents/scripts/lib.sh?ref=main" -o "$f"
	else
		curl -fsSL "https://raw.githubusercontent.com/${AMCP_OWNER:-Alexius2408}/mcp-settings/main/scripts/lib.sh" -o "$f"
	fi
	. "$f"
	rm -f "$f"
}

shizuku_setup() { # interactive, asked once
	[ -x "$BIN/rish" ] && return
	[ -f "$CONF/shizuku.asked" ] && return
	step "Shizuku (optional)"
	say "Some features need ${B}Shizuku${N}: $1"
	touch "$CONF/shizuku.asked"
	if app_installed moe.shizuku.privileged.api; then
		say "Shizuku is installed, but Termux can't use it yet."
		yes_no "Connect it now?" Y || return 0
		say "In Shizuku: start it (Wireless debugging) → \"Use Shizuku in terminal apps\" → \"Export files\" → Download folder."
		say "Run termux-setup-storage once if Termux can't see your files yet."
		enter "Export the files"
	else
		say "Shizuku isn't installed, so these can't run. You can install it any time later with the"
		say "button ${B}Install Shizuku${N} in the settings app."
		yes_no "Install Shizuku now?" N || return 0
		"$BIN/amcp-tool" shizuku
		enter "Do steps 1–4 above"
	fi
	"$BIN/amcp-tool" shizuku-finish || warn "Shizuku isn't working yet. Use \"Finish Shizuku setup\" in the settings app later."
}

connector_main() {
	local update= from_settings= want=
	while [ $# -gt 0 ]; do
		case $1 in
		--update) update=1 ;;
		--from-settings) from_settings=1 ;;
		--version) want=${2:-}; shift ;;
		esac
		shift
	done

	load_lib
	REPO=$AMCP_OWNER/$REPO_NAME
	local work ver env=$HOME/.config/$NAME/env
	work=$(mktemp -d "$TMPDIR/amcp-$NAME.XXXXXX")
	trap 'rm -rf "'"$work"'"' EXIT

	# the settings app (and the shared programs) come first
	if [ ! -x "$BIN/mcp-settings" ]; then
		fetch_file "$SETTINGS_REPO" main install.sh "$work/settings.sh"
		bash "$work/settings.sh" --only-self
	fi

	ver=${want:-$(latest_version "$REPO")}

	if [ -n "$update" ]; then
		step "Updating $TITLE to $ver"
		get_binaries "$REPO" "$ver" "$work/bin" "${BINS[@]}"
		swap_binaries "$work/bin" "${BINS[@]}"
		if ! restart_service "$NAME$SFX"; then
			warn "$TITLE $ver doesn't start – switching back"
			rollback_binaries "${BINS[@]}"
			restart_service "$NAME$SFX" || true
			die "Update stopped. The old version runs again."
		fi
		fetch_file "$REPO" "v$ver" connector/connector.json "$work/c.json" && render "$work/c.json" "$work/c.json" && settings_add "$work/c.json"
		register "$NAME$SFX" "$TITLE" "$REPO" "$ver"
		ok "$TITLE $ver runs"
		return
	fi

	say ""
	say "${B}$TITLE${N} $ver"
	[ -n "$SFX" ] && warn "TEST MODE: home $HOME, services end with -test"
	arch_ok
	need_packages curl jq termux-services termux-api

	get_binaries "$REPO" "$ver" "$work/bin" "${BINS[@]}"
	swap_binaries "$work/bin" "${BINS[@]}"

	step "Ports"
	local mport gport tport host addr pw
	ask_port mport "the $TITLE server" "$PORT_MCP"
	ask_port gport "the login gate" "$PORT_GATE"
	ask_port tport "the login gate (TLS, unused but needed)" "$PORT_TLS"
	conf_set "$NAME" MCP_PORT "$mport"
	conf_set "$NAME" GATE_PORT "$gport"
	conf_set "$NAME" TLS_PORT "$tport"

	TOKEN=$(env_get "$env" "${TOKEN_KEY}")
	[ -n "$TOKEN" ] || TOKEN=$(random_hex 32)
	MCP_PORT=$mport write_env_conf "$env"
	make_service "$NAME$SFX" "$(server_cmd "$mport")" "$env"
	restart_service "$NAME$SFX" || die "$TITLE doesn't start (see above)."
	ok "$TITLE server runs"

	tailscale_account
	step "Public address"
	ask_hostname host "$HOST"
	conf_set "$NAME" HOSTNAME "$host"
	addr=$(funnel_login "$NAME" "$host" "$gport")
	[ "${addr#https://}" = "${addr#https://$host.}" ] && warn "The name $host was taken, Tailscale used ${addr#https://}"
	conf_set "$NAME" ADDRESS "$addr"

	gate_password pw
	local days
	ask_login_days days
	setup_gate "$NAME" "$mport" "$gport" "$tport" "$addr" "$pw" "$TOKEN" "$days"
	pw=
	start_service "$NAME-gate$SFX" || die "The login gate doesn't start (see above)."
	setup_funnel_service "$NAME" "$host" "$gport"
	start_service "$NAME-funnel$SFX" || die "Tailscale Funnel doesn't start (see above)."
	# The funnel may end up with another name than asked (taken, or changed
	# since the last install). Use the address it really has from now on.
	local real i
	for i in $(seq 1 60); do
		real=$(cat "$HOME/.local/state/$NAME-funnel/address" 2>/dev/null || true)
		[ -n "$real" ] && [ "$HOME/.local/state/$NAME-funnel/address" -nt "$work" ] && break
		sleep 1
	done
	real=$(printf '%s' "$real" | tr -d '\r\n ')
	if [ -n "$real" ] && [ "$real" != "$addr" ]; then
		sed -i "s|^EXTERNAL_URL=.*|EXTERNAL_URL=\"$real\"|" "$HOME/.config/$NAME-gate/env"
		restart_service "$NAME-gate$SFX" || die "The login gate doesn't start with $real."
		addr=$real
		conf_set "$NAME" ADDRESS "$addr"
	fi
	ok "Online at $addr"

	fetch_file "$REPO" main connector/connector.json "$work/c.json"
	render "$work/c.json" "$work/c.json"
	settings_add "$work/c.json"
	register "$NAME$SFX" "$TITLE" "$REPO" "$ver"

	if declare -F after_install >/dev/null; then after_install; fi
	[ -n "$from_settings" ] || { autostart; battery_settings; }

	claude_steps "$TITLE" "$addr"
	ok "$TITLE is installed. Settings: http://127.0.0.1:$(conf_get mcp-settings PORT)/"
}

write_env_conf() { write_env_keys "$1"; } # connectors define write_env_keys

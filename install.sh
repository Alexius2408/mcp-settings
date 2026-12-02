#!/data/data/com.termux/files/usr/bin/bash
# Installs the MCP settings app and, if you want, the connectors.
#
#   curl -fsSL https://raw.githubusercontent.com/Alexius2408/mcp-settings/main/install.sh | bash
#
# Options (used by the other installers and by updates):
#   --only-self                  just the settings app, no menu
#   --update --name N --version V   update to version V (keeps your answers)
set -euo pipefail

REPO_NAME=mcp-settings
TITLE="MCP Settings"

ONLY_SELF= UPDATE= WANT_VERSION=
while [ $# -gt 0 ]; do
	case $1 in
	--only-self) ONLY_SELF=1 ;;
	--update) UPDATE=1 ;;
	--name) shift ;;
	--version)
		WANT_VERSION=${2:-}
		shift
		;;
	esac
	shift
done

# ---- load the shared parts -------------------------------------------------
_lib=$(mktemp "${TMPDIR:-/data/data/com.termux/files/usr/tmp}/amcp-lib.XXXXXX")
if [ -n "${AMCP_LOCAL_SRC:-}" ]; then
	cp "$AMCP_LOCAL_SRC/mcp-settings/scripts/lib.sh" "$_lib"
elif [ -n "${AMCP_GH_TOKEN:-}" ]; then
	curl -fsSL -H "Authorization: Bearer $AMCP_GH_TOKEN" -H 'Accept: application/vnd.github.raw' \
		"https://api.github.com/repos/${AMCP_OWNER:-Alexius2408}/mcp-settings/contents/scripts/lib.sh?ref=${WANT_VERSION:+v$WANT_VERSION}${WANT_VERSION:-main}" -o "$_lib"
else
	curl -fsSL "https://raw.githubusercontent.com/${AMCP_OWNER:-Alexius2408}/mcp-settings/${WANT_VERSION:+v$WANT_VERSION}${WANT_VERSION:-main}/scripts/lib.sh" -o "$_lib"
fi
# shellcheck source=scripts/lib.sh
. "$_lib"
rm -f "$_lib"

NAME=mcp-settings
REPO=$SETTINGS_REPO
SVC=mcp-settings$SFX
CONNECTORS=("phone-mcp|Phone MCP|Claude sees your phone's specs, battery, storage and apps, and can set timers, alarms, brightness …"
	"untis-mcp|Untis MCP|Claude reads your WebUntis timetable, changes, exams and homework"
	"phone-terminal-mcp|Phone Terminal MCP|Claude runs Termux commands on your phone (you allow each one)")

work=$(mktemp -d "$TMPDIR/amcp-settings.XXXXXX")
trap 'rm -rf "$work"' EXIT

# ---- update ------------------------------------------------------------------
if [ -n "$UPDATE" ]; then
	ver=${WANT_VERSION:-$(latest_version "$REPO")}
	step "Updating $TITLE to $ver"
	get_binaries "$REPO" "$ver" "$work/bin" mcp-settings mcp-funnel mcp-gate
	# funnels and gates of all connectors use these programs too
	swap_binaries "$work/bin" mcp-funnel mcp-gate mcp-settings
	fetch_file "$REPO" "v$ver" scripts/amcp-tool "$work/amcp-tool" && install -m 700 "$work/amcp-tool" "$BIN/amcp-tool"
	fetch_file "$REPO" "v$ver" connectors/system/connector.json "$work/system.json" ||
		fetch_file "$REPO" main connectors/system/connector.json "$work/system.json"
	render "$work/system.json" "$work/system.json"
	settings_add "$work/system.json" || warn "Couldn't update the System page of the settings app."
	register "$NAME$SFX" "$TITLE" "$REPO" "$ver"

	# restart the gates and funnels so they use the new programs
	for d in "$SVDIR"/*; do
		[ -f "$d/run" ] || continue
		if grep -qE "$BIN/mcp-(gate|funnel) " "$d/run" && grep -q "export HOME=$HOME\$" "$d/run"; then
			if restart_service "$(basename "$d")"; then
				ok "$(basename "$d") runs the new version"
			else
				warn "$(basename "$d") doesn't start with the new version – switching back"
				rollback_binaries mcp-funnel mcp-gate
				restart_service "$(basename "$d")" || true
				die "Update stopped. The old version runs again."
			fi
		fi
	done

	# The settings app runs this update itself, so it restarts a moment
	# later on its own and switches back if the new version doesn't start.
	log=$HOME/.local/state/mcp-settings/self-update.log
	mkdir -p "$(dirname "$log")"
	cat >"$TMPDIR/amcp-self-restart.sh" <<EOF
#!/data/data/com.termux/files/usr/bin/bash
sleep 3
. "$PREFIX/etc/profile" >/dev/null 2>&1 || true
sv restart "$SVDIR/$SVC"
sleep 8
s=\$(sv status "$SVDIR/$SVC")
secs=\$(printf "%s" "\$s" | sed -n 's/^run:.*) \([0-9]*\)s.*/\1/p')
if [ "\${secs:-0}" -ge 5 ]; then
	echo "\$(date): $TITLE $ver runs"
else
	[ -f "$BIN/mcp-settings.old" ] && mv -f "$BIN/mcp-settings.old" "$BIN/mcp-settings"
	sv restart "$SVDIR/$SVC"
	echo "\$(date): $TITLE $ver didn't start, old version restored"
fi
rm -f "\$0"
EOF
	chmod 700 "$TMPDIR/amcp-self-restart.sh"
	nohup setsid "$TMPDIR/amcp-self-restart.sh" >>"$log" 2>&1 </dev/null &
	ok "$TITLE $ver installed. The settings app restarts in a few seconds."
	exit 0
fi

# ---- install -------------------------------------------------------------------
say ""
say "${B}Android MCPs${N} – Claude connectors that run on your phone, in Termux."
[ -n "$SFX" ] && warn "TEST MODE: home folder $HOME, service names end with -test"

arch_ok

picked=()
if [ -z "$ONLY_SELF" ]; then
	step "What do you want to install?"
	i=1
	for c in "${CONNECTORS[@]}"; do
		IFS='|' read -r _ t d <<<"$c"
		say "  ${B}$i${N}  $t – $d"
		i=$((i + 1))
	done
	say ""
	ask sel "Type the numbers (e.g. 1 3), all, or none" "all"
	case $sel in
	all | ALL) sel="1 2 3" ;;
	none | NONE | 0) sel= ;;
	esac
	for n in $(printf '%s' "$sel" | tr ',' ' '); do
		[[ $n =~ ^[1-3]$ ]] || die "Unknown choice: $n"
		picked+=("${CONNECTORS[$((n - 1))]}")
	done
	if [ ${#picked[@]} -eq 0 ]; then
		say "Nothing selected – the settings app alone isn't useful."
		yes_no "Install only the settings app anyway?" N || {
			say "Nothing was installed."
			exit 0
		}
	fi
fi

if [ -x "$BIN/mcp-settings" ] && [ -f "$(conf_file "$NAME")" ]; then
	ok "$TITLE is already installed"
else
	need_packages curl jq termux-services termux-api
	termux_api_app

	ver=$(latest_version "$REPO")
	step "Installing $TITLE $ver"
	get_binaries "$REPO" "$ver" "$work/bin" mcp-settings mcp-funnel mcp-gate
	swap_binaries "$work/bin" mcp-settings mcp-funnel mcp-gate
	fetch_file "$REPO" main scripts/amcp-tool "$work/amcp-tool"
	install -m 700 "$work/amcp-tool" "$BIN/amcp-tool"

	say ""
	say "The settings app is a small website that only your phone can open."
	ask_port port "the settings app" 8765
	conf_set "$NAME" PORT "$port"
	mkdir -p "$HOME/.config/mcp-settings"
	chmod 700 "$HOME/.config/mcp-settings"
	printf '127.0.0.1:%s\n' "$port" >"$HOME/.config/mcp-settings/listen"

	step "Password for the settings app"
	if yes_no "Make a random password for you?" Y; then
		"$BIN/mcp-settings" new-password </dev/tty
		enter "Save the password in your password manager"
	else
		until "$BIN/mcp-settings" set-password </dev/tty; do
			warn "That didn't work (see the message above). Please try again."
		done
	fi

	fetch_file "$REPO" main connectors/system/connector.json "$work/system.json"
	render "$work/system.json" "$work/system.json"
	settings_add "$work/system.json"

	make_service "$SVC" "$BIN/mcp-settings serve --listen 127.0.0.1:$port"
	start_service "$SVC" || die "The settings app doesn't start (see the lines above)."
	register "$NAME$SFX" "$TITLE" "$REPO" "$ver"
	ok "Settings app runs on http://127.0.0.1:$port/"

	autostart
	battery_settings
fi

for c in "${picked[@]}"; do
	IFS='|' read -r repo t _ <<<"$c"
	step "Installing $t"
	fetch_file "$AMCP_OWNER/$repo" main install.sh "$work/$repo.sh" || die "Couldn't download the $t installer."
	bash "$work/$repo.sh" --from-settings || warn "$t was not installed completely. You can run its install command again any time."
done

port=$(conf_get "$NAME" PORT)
step "Done"
say "Settings app: ${B}http://127.0.0.1:$port/${N}  (user: settings)"
say "Open it in your browser on this phone. Updates show up as a notification."
open_url "http://127.0.0.1:$port/"

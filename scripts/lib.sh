# lib.sh – shared parts of the Android MCP installers (mcp-settings, phone-mcp,
# untis-mcp, phone-terminal-mcp). Every installer loads this file first.
#
# Nothing in here knows anything about you: all answers are asked during the
# setup and saved on your phone in ~/.config/amcp/<name>.conf.

# ---------------------------------------------------------------------------
# basics

export PREFIX=${PREFIX:-/data/data/com.termux/files/usr}
export TMPDIR=${TMPDIR:-$PREFIX/tmp}
case ":${PATH:-}:" in *":$PREFIX/bin:"*) ;; *) export PATH="$PREFIX/bin${PATH:+:$PATH}" ;; esac

AMCP_OWNER=${AMCP_OWNER:-Alexius2408}
SETTINGS_REPO=$AMCP_OWNER/mcp-settings

# Test mode (AMCP_TEST=1): everything goes into a separate home folder and
# every service name gets "-test", so it can't touch a normal install.
SFX=
if [ -n "${AMCP_TEST:-}" ]; then
	export HOME=${AMCP_TEST_HOME:-$HOME/amcp-test}
	mkdir -p "$HOME/.config/amcp"
	touch "$HOME/.config/amcp/test-mode"
fi
# (updates started by the settings app already run with the test home)
[ -f "$HOME/.config/amcp/test-mode" ] && SFX=-test

BIN=$HOME/bin
CONF=$HOME/.config/amcp
SVDIR=${SVDIR:-$PREFIX/var/service}
export SVDIR

if [ -t 1 ]; then
	B=$'\e[1m' D=$'\e[2m' G=$'\e[32m' Y=$'\e[33m' R=$'\e[31m' C=$'\e[36m' N=$'\e[0m'
else
	B= D= G= Y= R= C= N=
fi

say() { printf '%s\n' "$*"; }
step() { printf '\n%s== %s%s\n' "$B$C" "$*" "$N"; }
ok() { printf '%s✓ %s%s\n' "$G" "$*" "$N"; }
warn() { printf '%s! %s%s\n' "$Y" "$*" "$N"; }
die() {
	printf '\n%s✗ %s%s\n' "$R" "$*" "$N" >&2
	exit 1
}

interactive() { [ -z "${AMCP_NONINTERACTIVE:-}" ]; }

# All questions read from the terminal, also when the script itself comes
# through a pipe (curl ... | bash).
tty_read() { # tty_read VAR [-s]
	local __v
	if [ "${2:-}" = -s ]; then
		IFS= read -rs __v </dev/tty || __v=
		printf '\n' >&2
	else
		IFS= read -r __v </dev/tty || __v=
	fi
	printf -v "$1" '%s' "$__v"
}

# ask VAR "question" "default"
ask() {
	local __a
	printf '%s%s%s [%s]: ' "$B" "$2" "$N" "$3"
	tty_read __a
	printf -v "$1" '%s' "${__a:-$3}"
}

# yes_no "question" Y|N  → returns 0 for yes
yes_no() {
	local a def=$2 hint
	if [ "$def" = Y ]; then hint="Y/n"; else hint="y/N"; fi
	printf '%s%s%s [%s]: ' "$B" "$1" "$N" "$hint"
	tty_read a
	a=${a:-$def}
	case $a in [Yy]*) return 0 ;; *) return 1 ;; esac
}

enter() { # enter "what to do before pressing Enter"
	printf '%s→ %s%s\n  %sPress Enter when you are done.%s' "$B" "$1" "$N" "$D" "$N"
	local x
	tty_read x
}


to_clipboard() {
	command -v termux-clipboard-set >/dev/null 2>&1 &&
		printf '%s' "$1" | timeout 10 termux-clipboard-set >/dev/null 2>&1
}

# ---------------------------------------------------------------------------
# saved answers: ~/.config/amcp/<name>.conf (KEY=value lines, no secrets)

conf_file() { say "$CONF/$1.conf"; }

conf_get() { # conf_get name KEY
	local f
	f=$(conf_file "$1")
	if [ -f "$f" ]; then sed -n "s/^$2=//p" "$f" | tail -n 1; fi
}

conf_set() { # conf_set name KEY value
	local f
	f=$(conf_file "$1")
	mkdir -p "$CONF"
	chmod 700 "$CONF"
	touch "$f"
	chmod 600 "$f"
	sed -i "/^$2=/d" "$f"
	printf '%s=%s\n' "$2" "$3" >>"$f"
}

# ---------------------------------------------------------------------------
# ports

port_used() { # in use right now, or already given to another installed part
	(exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null && return 0
	grep -qsE "^[A-Z_]*PORT=$1\$" "$CONF"/*.conf && return 0
	case " ${AMCP_TAKEN:-} " in *" $1 "*) return 0 ;; esac
	return 1
}

next_free_port() {
	local p=$1
	while port_used "$p"; do p=$((p + 1)); done
	say "$p"
}

# ask_port VAR "what it is for" default
ask_port() {
	local __var=$1 what=$2 p=$3 a
	if ! interactive; then
		printf -v "$__var" '%s' "$p"
		return
	fi
	while :; do
		if port_used "$p"; then
			local sug
			sug=$(next_free_port "$p")
			warn "Port $p is already in use."
			ask a "Which port should $what use?" "$sug"
		else
			ask a "Install $what on port $p? Y or type another port" "Y"
			case $a in [Yy] | [Yy]es) a=$p ;; esac
		fi
		if ! [[ $a =~ ^[0-9]+$ ]] || [ "$a" -lt 1024 ] || [ "$a" -gt 65535 ]; then
			warn "Please type a number between 1024 and 65535."
			continue
		fi
		if [ "$a" != "$p" ] && port_used "$a"; then
			warn "Port $a is in use too."
			p=$a
			continue
		fi
		AMCP_TAKEN="${AMCP_TAKEN:-} $a"
		printf -v "$__var" '%s' "$a"
		return
	done
}

# ---------------------------------------------------------------------------
# downloads

arch_ok() {
	case $(uname -m) in
	aarch64 | arm64) return 0 ;;
	*) die "Sorry, only 64-bit ARM phones (aarch64) are supported. Yours is $(uname -m)." ;;
	esac
}

gh_auth() { [ -n "${AMCP_GH_TOKEN:-}" ] && printf '%s' "-H Authorization: Bearer $AMCP_GH_TOKEN"; }

# fetch_file repo ref path dest   (a file from the repo, e.g. install.sh)
fetch_file() {
	local repo=$1 ref=$2 path=$3 dest=$4
	if [ -n "${AMCP_LOCAL_SRC:-}" ]; then
		cp "$AMCP_LOCAL_SRC/${repo#*/}/$path" "$dest"
		return
	fi
	if [ -n "${AMCP_GH_TOKEN:-}" ]; then
		curl -fsSL -H "Authorization: Bearer $AMCP_GH_TOKEN" -H 'Accept: application/vnd.github.raw' \
			"https://api.github.com/repos/$repo/contents/$path?ref=$ref" -o "$dest"
	else
		curl -fsSL "https://raw.githubusercontent.com/$repo/$ref/$path" -o "$dest"
	fi
}

# latest_version repo → 1.2.3
latest_version() {
	local repo=$1 tag
	if [ -n "${AMCP_LOCAL_SRC:-}" ]; then
		cat "$AMCP_LOCAL_SRC/${repo#*/}/VERSION"
		return
	fi
	if [ -n "${AMCP_GH_TOKEN:-}" ]; then
		tag=$(curl -fsSL -H "Authorization: Bearer $AMCP_GH_TOKEN" "https://api.github.com/repos/$repo/releases/latest" | jq -r .tag_name)
	else
		tag=$(curl -fsSL "https://api.github.com/repos/$repo/releases/latest" | jq -r .tag_name)
	fi
	[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "Couldn't find the newest release of $repo (internet ok?)."
	say "${tag#v}"
}

# get_binaries repo version dir name...  downloads <name>-android-arm64 for
# each name plus SHA256SUMS, checks every file and puts them into dir
get_binaries() {
	local repo=$1 ver=$2 dir=$3 n
	shift 3
	mkdir -p "$dir"
	if [ -n "${AMCP_LOCAL_BIN:-}" ]; then
		for n in "$@"; do cp "$AMCP_LOCAL_BIN/$n" "$dir/$n"; done
		chmod 700 "$dir"/*
		return
	fi
	local base="https://github.com/$repo/releases/download/v$ver"
	_dl() { # _dl asset dest
		if [ -n "${AMCP_GH_TOKEN:-}" ]; then
			local id
			id=$(curl -fsSL -H "Authorization: Bearer $AMCP_GH_TOKEN" "https://api.github.com/repos/$repo/releases/tags/v$ver" |
				jq -r --arg n "$1" '.assets[] | select(.name == $n) | .id')
			[ -n "$id" ] || return 1
			curl -fsSL -H "Authorization: Bearer $AMCP_GH_TOKEN" -H 'Accept: application/octet-stream' \
				"https://api.github.com/repos/$repo/releases/assets/$id" -o "$2"
		else
			curl -fsSL "$base/$1" -o "$2"
		fi
	}
	_dl SHA256SUMS "$dir/SHA256SUMS" || die "Download failed: $repo v$ver SHA256SUMS"
	for n in "$@"; do
		_dl "$n-android-arm64" "$dir/$n" || die "Download failed: $n ($repo v$ver)"
		local want got
		want=$(awk -v f="$n-android-arm64" '$2 == f || $2 == "*"f {print $1}' "$dir/SHA256SUMS")
		got=$(sha256sum "$dir/$n" | awk '{print $1}')
		[ -n "$want" ] && [ "$want" = "$got" ] || die "Checksum of $n is wrong. Nothing was changed."
		chmod 700 "$dir/$n"
	done
	ok "Downloaded and checked: $*"
}

# swap_binaries dir name...  moves new programs to ~/bin, keeps the old ones as .old
swap_binaries() {
	local dir=$1 n
	shift
	mkdir -p "$BIN"
	for n in "$@"; do
		[ -f "$BIN/$n" ] && cp -p "$BIN/$n" "$BIN/$n.old"
		cp "$dir/$n" "$BIN/$n.new"
		chmod 700 "$BIN/$n.new"
		mv -f "$BIN/$n.new" "$BIN/$n"
	done
}

rollback_binaries() {
	local n
	for n in "$@"; do
		[ -f "$BIN/$n.old" ] && mv -f "$BIN/$n.old" "$BIN/$n"
	done
}

# ---------------------------------------------------------------------------
# packages, apps and phone settings

need_packages() {
	local missing=() p
	for p in "$@"; do
		case $p in
		termux-services) [ -f "$PREFIX/etc/profile.d/start-services.sh" ] || missing+=("$p") ;;
		termux-api) command -v termux-notification >/dev/null 2>&1 || missing+=("$p") ;;
		*) command -v "$p" >/dev/null 2>&1 || missing+=("$p") ;;
		esac
	done
	[ ${#missing[@]} -eq 0 ] && return
	step "Installing Termux packages: ${missing[*]}"
	pkg install -y "${missing[@]}" || die "pkg install failed. Try: pkg update, then run the install command again."
	# remembered so the uninstaller can offer to remove them again
	mkdir -p "$CONF"
	printf '%s\n' "${missing[@]}" >>"$CONF/packages"
	if [[ " ${missing[*]} " == *" termux-services "* ]]; then
		warn "termux-services was just installed. Close Termux completely (Exit in the notification), open it again and run the install command once more."
		exit 0
	fi
}




# ---------------------------------------------------------------------------
# services (termux-services / runit)

# make_service name "command line"  [envfile]
make_service() {
	local name=$1 cmdline=$2 envfile=${3:-} dir=$SVDIR/$1
	mkdir -p "$dir/log"
	{
		printf '#!/data/data/com.termux/files/usr/bin/sh\n'
		printf 'export HOME=%s\n' "$HOME"
		[ -n "$envfile" ] && printf 'set -a; . %s; set +a\n' "$envfile"
		printf 'exec %s 2>&1\n' "$cmdline"
	} >"$dir/run.new"
	chmod 700 "$dir/run.new"
	mv -f "$dir/run.new" "$dir/run"
	ln -sf "$PREFIX/share/termux-services/svlogger" "$dir/log/run"
	rm -f "$dir/down"
}

# running name [seconds] → waits until runit says "run" for at least 3 s
running() {
	local name=$1 t=${2:-30} i pid1 pid2
	for i in $(seq 1 "$t"); do
		sleep 1
		pid1=$(sv status "$SVDIR/$name" 2>/dev/null | sed -n 's/^run: [^(]*(pid \([0-9]*\)).*/\1/p')
		if [ -n "$pid1" ]; then
			sleep 3
			pid2=$(sv status "$SVDIR/$name" 2>/dev/null | sed -n 's/^run: [^(]*(pid \([0-9]*\)).*/\1/p')
			[ "$pid1" = "$pid2" ] && return 0
		fi
	done
	return 1
}

start_service() {
	sv up "$SVDIR/$1" >/dev/null 2>&1 || true
	running "$1" 40 || {
		tail -n 15 "$PREFIX/var/log/sv/$1/current" 2>/dev/null || true
		return 1
	}
}

restart_service() {
	sv restart "$SVDIR/$1" >/dev/null 2>&1 || sv up "$SVDIR/$1" >/dev/null 2>&1 || true
	running "$1" 40
}

random_hex() { od -An -tx1 -N"${1:-24}" /dev/urandom | tr -d ' \n'; }

write_env() { # write_env file KEY=value...
	local f=$1
	shift
	mkdir -p "$(dirname "$f")"
	chmod 700 "$(dirname "$f")"
	: >"$f.new"
	chmod 600 "$f.new"
	local kv
	for kv in "$@"; do
		printf '%s="%s"\n' "${kv%%=*}" "${kv#*=}" >>"$f.new"
	done
	mv -f "$f.new" "$f"
}

env_get() { if [ -f "$1" ]; then sed -n "s/^$2=\"\{0,1\}\([^\"]*\)\"\{0,1\}\$/\1/p" "$1" | tail -n 1; fi; }

# ---------------------------------------------------------------------------
# settings app

settings_add() { # settings_add connector.json
	"$BIN/mcp-settings" add "$1" >/dev/null
	"$BIN/mcp-settings" approve "$(jq -r .id "$1")" >/dev/null
}

# render template → file, replacing @SFX@ and any @KEY@ given as KEY=value
render() {
	local src=$1 dst=$2 kv
	shift 2
	[ "$src" -ef "$dst" ] || cp "$src" "$dst"
	sed -i "s/@SFX@/$SFX/g" "$dst"
	for kv in "$@"; do sed -i "s|@${kv%%=*}@|${kv#*=}|g" "$dst"; done
}

register() { # register name title repo version
	local f="$TMPDIR/amcp-register-$$.json"
	jq -n --arg n "$1" --arg t "$2" --arg r "$3" --arg v "$4" '{name:$n,title:$t,repo:$r,version:$v}' >"$f"
	"$BIN/mcp-settings" register "$f" >/dev/null
	rm -f "$f"
}

# ---------------------------------------------------------------------------
# Tailscale (free) puts the connector on the internet so Claude can reach it

tailscale_account() {
	[ -f "$CONF/tailscale.done" ] && return
	step "Tailscale (free) – only needed once"
	say "Claude runs in the cloud, so it needs a way to reach your phone. Tailscale Funnel gives your"
	say "connector a safe https address. Only the login page is public; everything else needs your password."
	say ""
	if yes_no "Do you already have a Tailscale account?" N; then
		ok "Then we skip making one"
		if yes_no "Did you already turn on HTTPS and Funnel in it (for example for another connector)?" N; then
			mkdir -p "$CONF"
			touch "$CONF/tailscale.done"
			ok "Tailscale is ready"
			return
		fi
	else
		say "${B}1. Make a free account${N} (Google, Microsoft, GitHub or e-mail)."
		open_url "https://login.tailscale.com/start"
		enter "Sign up or log in until you see the Tailscale admin page"
	fi
	say ""
	say "${B}2. Turn on HTTPS.${N} On the page that opens: scroll down to ${B}HTTPS Certificates${N} and tap ${B}Enable HTTPS${N}."
	say "   MagicDNS (same page, at the top) must be on too. It is on by default."
	open_url "https://login.tailscale.com/admin/dns"
	enter "Enable HTTPS (and check MagicDNS is on)"
	say ""
	say "${B}3. Allow Funnel.${N} On the page that opens (Access controls → JSON editor), look for ${B}\"funnel\"${N}."
	say "   New accounts usually have it already. If it's missing, add this inside the outer { } and tap Save:"
	local snippet='"nodeAttrs": [{"target": ["autogroup:member"], "attr": ["funnel"]}],'
	say "   ${C}$snippet${N}"
	to_clipboard "$snippet" && say "   ${D}(already copied – just paste it)${N}"
	open_url "https://login.tailscale.com/admin/acls/file"
	enter "Check or add the funnel rule"
	mkdir -p "$CONF"
	touch "$CONF/tailscale.done"
	ok "Tailscale is ready"
}

# ask_hostname VAR default  → the first part of https://<name>.<tailnet>.ts.net
ask_hostname() {
	local __var=$1 h=$2 a
	if ! interactive; then
		printf -v "$__var" '%s' "$h"
		return
	fi
	while :; do
		if grep -qsx "HOSTNAME=$h" "$CONF"/*.conf; then
			warn "The name $h is already used by another connector on this phone."
			ask a "Which name should the address use?" "$h-2"
		else
			ask a "Public URL will be https://$h.<your-tailnet>.ts.net/mcp – Y or type your own name" "Y"
			case $a in [Yy] | [Yy]es) a=$h ;; esac
		fi
		a=$(printf '%s' "$a" | tr 'A-Z' 'a-z')
		if ! [[ $a =~ ^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$ ]]; then
			warn "Use lowercase letters, digits and dashes."
			continue
		fi
		if [ "$a" != "$h" ] && grep -qsx "HOSTNAME=$a" "$CONF"/*.conf; then
			h=$a
			continue
		fi
		printf -v "$__var" '%s' "$a"
		return
	done
}

# funnel_login name hostname gateport → starts the funnel once with an auth
# key, prints the address. Afterwards the login is saved.
funnel_login() {
	local name=$1 host=$2 gport=$3 state=$HOME/.local/state/$1-funnel key log addr i pid
	mkdir -p "$state"
	chmod 700 "$state"
	if [ -f "$state/address" ] && [ -n "$(ls -A "$state" 2>/dev/null | grep -v address)" ]; then
		cat "$state/address"
		return
	fi
	{
		say ""
		say "${B}Tailscale auth key for $host${N}"
		say "On the page that opens: ${B}Generate auth key…${N} → description \"$host\" → leave the switches as they are → ${B}Generate key${N} → ${B}Copy${N}."
		open_url "https://login.tailscale.com/admin/settings/keys"
	} >&2
	while :; do
		printf '%sPaste the key here (it stays hidden):%s ' "$B" "$N" >&2
		tty_read key -s
		[[ $key =~ ^tskey- ]] && break
		warn "That doesn't look like a Tailscale key (they start with tskey-)." >&2
	done
	log=$TMPDIR/amcp-funnel-$$.log
	rm -f "$state/address"
	TS_AUTHKEY=$key TS_NO_LOGS_NO_SUPPORT=true "$BIN/mcp-funnel" --hostname "$host" --target "127.0.0.1:$gport" --state "$state" >"$log" 2>&1 &
	pid=$!
	key=
	say "Connecting to Tailscale (can take a minute)…" >&2
	for i in $(seq 1 120); do
		sleep 1
		[ -f "$state/address" ] && break
		kill -0 "$pid" 2>/dev/null || break
	done
	kill "$pid" 2>/dev/null || true
	wait "$pid" 2>/dev/null || true
	if [ ! -f "$state/address" ]; then
		tail -n 10 "$log" >&2
		rm -f "$log"
		die "Tailscale didn't connect. Check the key and that HTTPS and Funnel are on, then run the install again."
	fi
	rm -f "$log"
	addr=$(cat "$state/address")
	{
		say ""
		say "${B}One more thing in Tailscale:${N} on the page that opens, find ${B}${addr#https://}${N} → ⋯ → ${B}Disable key expiry${N}."
		say "Otherwise the connector goes offline after 180 days."
		open_url "https://login.tailscale.com/admin/machines"
		enter "Disable key expiry for ${addr#https://}"
	} >&2
	say "$addr"
}

# gate_password VAR  → asks for the password Claude logs in with
gate_password() {
	local __var=$1 a b
	say ""
	say "Claude logs in to this connector with a password. ${B}Save it in your password manager.${N}"
	if yes_no "Make a random password for you?" Y; then
		a=$(random_hex 12)
		say "  Password: ${B}$a${N}  ${D}(shown only now)${N}"
		to_clipboard "$a" && say "  ${D}(copied)${N}"
		enter "Save the password"
	else
		while :; do
			printf 'Password (at least 12 characters, hidden): '
			tty_read a -s
			printf 'Same again: '
			tty_read b -s
			[ "$a" = "$b" ] && [ ${#a} -ge 12 ] && [[ $a != *[\"\\\$\`]* ]] && break
			warn "Different, too short, or has \" \\ \$ \` in it. Try again."
		done
	fi
	printf -v "$__var" '%s' "$a"
}

# ask_login_days VAR → how many days Claude's login stays valid
ask_login_days() {
	local __var=$1 a
	if ! interactive; then
		printf -v "$__var" '%s' 1095
		return
	fi
	say ""
	say "How long should Claude stay logged in before it needs the password again?"
	say "  ${B}1${N} 1 day   ${B}2${N} 30 days   ${B}3${N} 1 year   ${B}4${N} 3 years (recommended – Claude often can't renew a login by itself)"
	say "  ${D}You can change this any time in the settings app.${N}"
	while :; do
		ask a "1-4, or a number of days (1-3650)" "4"
		case $a in
		1) a=1 ;; 2) a=30 ;; 3) a=365 ;; 4) a=1095 ;;
		*d) a=${a%d} ;;
		esac
		[[ $a =~ ^[0-9]+$ ]] && [ "$a" -ge 1 ] && [ "$a" -le 3650 ] && break
		warn "Please type 1-4 or a number of days between 1 and 3650."
	done
	printf -v "$__var" '%s' "$a"
}

# setup_gate name mcpport gateport tlsport address password token
#   writes ~/.config/<name>-gate/env and the service <name>-gate
setup_gate() {
	local name=$1 mport=$2 gport=$3 tport=$4 addr=$5 pw=$6 token=$7 days=${8:-1095}
	local env=$HOME/.config/$name-gate/env
	write_env "$env" \
		"LISTEN=127.0.0.1:$gport" "TLS_LISTEN=127.0.0.1:$tport" "NO_AUTO_TLS=true" \
		"EXTERNAL_URL=$addr" "DATA_PATH=$HOME/.local/state/$name-gate" \
		"PASSWORD=$pw" "PROXY_BEARER_TOKEN=$token" "TRUSTED_PROXIES=127.0.0.1/32" \
		"MCP_GATE_LOGIN_DAYS=$days"
	mkdir -p "$HOME/.local/state/$name-gate"
	chmod 700 "$HOME/.local/state/$name-gate"
	make_service "$name-gate$SFX" "$BIN/mcp-gate http://127.0.0.1:$mport" "$env"
}

setup_funnel_service() { # name hostname gateport
	make_service "$1-funnel$SFX" "$BIN/mcp-funnel --hostname $2 --target 127.0.0.1:$3 --state $HOME/.local/state/$1-funnel"
	sed -i '2a export TS_NO_LOGS_NO_SUPPORT=true' "$SVDIR/$1-funnel$SFX/run"
}

claude_steps() { # claude_steps title address
	local url=$2/mcp
	step "Add it to Claude"
	say "1. On claude.ai: ${B}Settings → Connectors → Add custom connector${N}"
	say "2. Name: ${B}$1${N}"
	say "3. URL:  ${B}$url${N}  ${D}(copied)${N}"
	to_clipboard "$url" || true
	say "4. Leave everything else (advanced settings, OAuth client ID/secret, headers) ${B}empty, just as it is${N}."
	say "5. Tap ${B}Connect${N}, log in with the password you just saved, then tap ${B}Authorize${N}."
	say "   ${D}A brand-new address often needs a moment: if it doesn't connect, tap Connect again –${N}"
	say "   ${D}5 to 10 times is normal. If it still doesn't work after that, something is broken:${N}"
	say "   ${D}check the Logs tab of this connector in the settings app.${N}"
	open_url "https://claude.ai/settings/connectors"
}
open_url() {
	say "  ${D}Link: $1${N}"
	if command -v termux-open-url >/dev/null 2>&1 && interactive; then
		printf '  %sPress Enter to open it.%s' "$D" "$N"
		local x
		tty_read x
		termux-open-url "$1" >/dev/null 2>&1 || true
	fi
}

# ---------------------------------------------------------------------------
# Termux add-on apps (Termux:API, Termux:Boot): found, downloaded and
# installed for you. They must come from the same place as Termux itself.

# app_installed com.example → 0 if installed. On some phones "pm" fails when
# Termux is in the foreground ("Failed transaction"); then we try again
# without a terminal, and in the end just ask.
app_installed() {
	local l i
	for i in 1 2 3; do
		l=$(pm list packages "$1" </dev/null 2>&1 || true)
		case $l in *"package:"*) break ;; esac
		case $l in *Failure* | *Exception* | *rror*) sleep 1 ;; *) break ;; esac
	done
	case $l in
	*Failure* | *Exception*)
		yes_no "Is the app $1 installed on this phone?" Y
		return
		;;
	esac
	printf '%s\n' "$l" | grep -qx "package:$1"
}

shizuku_ok() {
	[ -x "$BIN/rish" ] || return 1
	local out
	out=$(timeout 20 "$BIN/rish" -c 'id -u' 2>&1 || true)
	printf '%s\n' "$out" | grep -qE '^(2000|0)$'
}

# get_addon com.termux.api termux-api → downloads the matching APK and opens
# Android's installer (you tap Install)
get_addon() {
	local pkg=$1 repo=$2 apk=$TMPDIR/$1.apk url code
	case ${TERMUX_APK_RELEASE:-F_DROID} in
	GITHUB)
		url=$(curl -fsSL "https://api.github.com/repos/termux/$repo/releases/latest" |
			jq -r '[.assets[] | select(.name | test("github.*\\.apk$")) | .browser_download_url][0] // empty')
		;;
	GOOGLE_PLAY_STORE)
		say "Your Termux is from Google Play, so ${B}$pkg${N} has to come from there too."
		open_url "https://play.google.com/store/apps/details?id=$pkg"
		enter "Install it"
		return
		;;
	*)
		code=$(curl -fsSL "https://f-droid.org/api/v1/packages/$pkg" | jq -r '.suggestedVersionCode // empty')
		[ -n "$code" ] && url="https://f-droid.org/repo/${pkg}_$code.apk"
		;;
	esac
	if [ -z "${url:-}" ] || ! curl -fsSL "$url" -o "$apk"; then
		warn "Couldn't download $pkg. Install it yourself from the same place you got Termux from."
		enter "Install $pkg"
		return
	fi
	say "Android asks now if Termux may install apps: allow it, then tap ${B}Install${N}."
	termux-open --content-type application/vnd.android.package-archive "$apk" >/dev/null 2>&1 ||
		termux-open "$apk" >/dev/null 2>&1 || true
	local i
	for i in $(seq 1 90); do
		app_installed "$pkg" && break
		sleep 2
	done
	rm -f "$apk"
	app_installed "$pkg" && ok "$pkg installed" || warn "$pkg doesn't seem to be installed yet."
}

termux_api_app() {
	if ! app_installed com.termux.api; then
		step "Termux:API app"
		say "The connectors show notifications (like \"Allow / Cancel\") with the Termux:API app. I'll install it for you."
		get_addon com.termux.api termux-api
	fi
	if timeout 15 termux-battery-status >/dev/null 2>&1; then
		ok "Termux:API works"
	else
		warn "Termux:API doesn't answer yet. Open the Termux:API app once, then run the install again if notifications don't work."
	fi
	notifications_check
}

notifications_check() {
	[ -f "$CONF/notify.done" ] && return
	step "Notifications"
	say "I'll send a test notification now."
	termux-notification --id amcp-test --title "Android MCPs" --content "Test notification – it works!" --vibrate 200,100,200 >/dev/null 2>&1 || true
	sleep 2
	if yes_no "Did you see (or feel) it?" Y; then
		termux-notification-remove amcp-test >/dev/null 2>&1 || true
	else
		say "Then notifications for ${B}Termux:API${N} are off. On the page that opens: turn ${B}Notifications${N} on."
		am start -a android.settings.APP_NOTIFICATION_SETTINGS --es android.provider.extra.APP_PACKAGE com.termux.api >/dev/null 2>&1 || true
		enter "Turn notifications on"
	fi
	mkdir -p "$CONF"
	touch "$CONF/notify.done"
}

autostart() {
	[ -n "$SFX" ] && {
		say "${D}(test mode: autostart skipped)${N}"
		return
	}
	local f=$HOME/.termux/boot/amcp-start
	if [ ! -f "$f" ]; then
		mkdir -p "$HOME/.termux/boot"
		cat >"$f" <<'EOF'
#!/data/data/com.termux/files/usr/bin/sh
# Starts the Android MCP connectors after a restart of the phone.
termux-wake-lock
. $PREFIX/etc/profile.d/start-services.sh
EOF
		chmod 700 "$f"
	fi
	if ! app_installed com.termux.boot; then
		step "Start after a phone restart (Termux:Boot)"
		say "So everything starts again after a restart, I'll install ${B}Termux:Boot${N} for you."
		get_addon com.termux.boot termux-boot
	fi
	if [ ! -f "$CONF/boot.done" ] && app_installed com.termux.boot; then
		say "Termux:Boot only works after it was opened once. I'll open it now – just close it again."
		enter "Ready?"
		am start -n com.termux.boot/.BootActivity >/dev/null 2>&1 || monkey -p com.termux.boot 1 >/dev/null 2>&1 || true
		enter "Close Termux:Boot and come back"
		touch "$CONF/boot.done"
	fi
}

# battery: Android must not stop Termux and its add-ons in the background
battery_settings() {
	local p missing=()
	if shizuku_ok; then
		local list
		list=$("$BIN/rish" -c 'dumpsys deviceidle whitelist' 2>&1 || true)
		for p in com.termux com.termux.api com.termux.boot; do
			app_installed "$p" || continue
			printf '%s' "$list" | grep -q ",$p," || missing+=("$p")
		done
		if [ ${#missing[@]} -eq 0 ]; then
			ok "Battery: Termux and its add-ons are unrestricted"
			return
		fi
		# Shizuku can do it for you
		for p in "${missing[@]}"; do "$BIN/rish" -c "dumpsys deviceidle whitelist +$p" >/dev/null 2>&1 || true; done
		ok "Battery: set to unrestricted for ${missing[*]}"
		return
	fi
	[ -f "$CONF/battery.done" ] && return
	step "Battery settings"
	say "Android stops apps in the background to save battery. The connectors need to keep running."
	say "A small window asks now if Termux may run in the background: tap ${B}Allow${N}."
	enter "Ready?"
	am start -a android.settings.REQUEST_IGNORE_BATTERY_OPTIMIZATIONS -d package:com.termux >/dev/null 2>&1 || true
	enter "Tap Allow"
	for p in com.termux.api com.termux.boot; do
		app_installed "$p" || continue
		say "Now the same for ${B}$p${N}: on the page that opens, ${B}Battery → Unrestricted${N}."
		enter "Ready?"
		am start -a android.settings.APPLICATION_DETAILS_SETTINGS -d "package:$p" >/dev/null 2>&1 || true
		enter "Set it to Unrestricted"
	done
	command -v termux-wake-lock >/dev/null 2>&1 && termux-wake-lock || true
	mkdir -p "$CONF"
	touch "$CONF/battery.done"
}

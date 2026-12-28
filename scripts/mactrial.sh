#!/usr/bin/env bash
# The borrowed-MacBook trial (docs/superpowers/specs/2026-12-14-macos-host-design.md, "The borrowed-MacBook protocol";
# ADR 0018, decision 14): sets up the trial folder, runs protocol steps 1 to 10 and takes everything away again. Run
# it on the Mac, as the Mac's own user, from a clone of this repo (it reads deploy/app.getvesta.vesta.plist.in). Never
# run it with sudo and never run it on a Host that serves: it refuses to start with anything on port 7700.
#
#   scripts/mactrial.sh checklist                       print the uninstall checklist and its token
#   scripts/mactrial.sh setup --ack-checklist TOKEN --vesta BIN --cookbook DIR --model NAME [options]
#       options: --big-model NAME (a recipe too big for the Mac, for step 5), --macmon BIN --macmon-sha256 HEX,
#       --vesta-sha256 HEX, --card ID (default: from sysctl), --name NAME (this Host's Fleet name, default
#       trial-mac), --plist-template FILE (default deploy/app.getvesta.vesta.plist.in)
#   scripts/mactrial.sh step N                          protocol step N: 1 ground truth, 2 host check, 3 serve, 4 install
#       and up (three requests, the numbers), 5 fit, 6 lifetime, 7 launchd and yield, 8 join the Fleet (optional),
#       9 uninstall (= teardown), 10 nothing left (= leftovers)
#   scripts/mactrial.sh step 8 --home SSH-TARGET --home-name NAME --alias MODEL [--home-key-file PATH]
#       [--ts-mode app|userspace] [--tailscale PATH] [--tailscaled PATH]
#       the first run makes the ssh key and prints the line to authorise on the home Host (exit 4); the second joins
#   scripts/mactrial.sh teardown (--keep-results DIR | --discard-results) [--confirm tailscale-admin|home-ssh-key]...
#   scripts/mactrial.sh leftovers [--keep-stamp]
#   scripts/mactrial.sh env                             the exports for `eval "$(scripts/mactrial.sh env)"`
#   scripts/mactrial.sh status                          what the trial has made and what is still to revoke
#   scripts/mactrial.sh render-plist agent|dummy        the LaunchAgent plist step 7 installs
#
# Everything lives under one folder, $VESTA_TRIAL_DIR (default ~/vesta-trial), with XDG_CONFIG_HOME, XDG_STATE_HOME,
# XDG_DATA_HOME and XDG_CACHE_HOME below it, so a Mac's own ~/.config, ~/.local and ~/.ssh are never written. The two
# files outside it are the stamp /tmp/vesta-trial.stamp (the leftovers check needs it) and the LaunchAgent plists in
# ~/Library/LaunchAgents, which launchd insists on.
#
# Refuses to do anything without the uninstall checklist: `setup` needs the checklist's token (printed by `checklist`),
# writes the checklist into the folder, and every other command stops when the folder has none or an old one. Every
# thing that has to be revoked (the ssh key, the peer keys, the Tailscale node and key, the LaunchAgents) is written to
# the ledger $T/ledger when it is made, and `teardown` revokes it from there. What no script can do from the Mac, the
# deletion of the Tailscale node and key in the admin console, `teardown` leaves open until --confirm says it is done.
#
# Needs only what macOS ships: bash 3.2, BSD userland, plutil or jq for JSON. Nothing asks for sudo. Step 1's output is
# sanitized (serial number, hardware UUID, provisioning UDID, host and user names, MAC addresses) into $T/fixtures,
# and the script refuses to keep a file in which any of them survived. Results of every step are in $T/results.
#
# Environment (tests set the first three): MACTRIAL_ANY_OS=1 skips the macOS/arm64 check, MACTRIAL_STAMP is the stamp
# file, MACTRIAL_TICK is the poll interval in seconds (default 1), VESTA_TRIAL_DIR the folder, MACTRIAL_TS_AUTHKEY the
# Tailscale auth key (otherwise step 8 asks for it without echo; it is never printed, kept or put on a command line).
# shellcheck disable=SC2153 # NAME, CARD, MODEL, LISTEN ... come from the settings file (load_settings)
set -euo pipefail
umask 077

SELF=${BASH_SOURCE[0]}
SELF_DIR=$(cd "$(dirname "$SELF")" && pwd)
REPO=$(cd "$SELF_DIR/.." && pwd)
ORIG_PATH=$PATH
T=${VESTA_TRIAL_DIR:-$HOME/vesta-trial}
STAMP=${MACTRIAL_STAMP:-/tmp/vesta-trial.stamp}
TICK=${MACTRIAL_TICK:-1}
AGENT_LABEL=app.getvesta.vesta
DUMMY_LABEL=app.getvesta.trial.dummy
PORT=7700
LAUNCH_AGENTS=$HOME/Library/LaunchAgents
VERDICT_FAILS=0

die() {
	echo "mactrial: $*" >&2
	exit 1
}
warn() { echo "mactrial: warning: $*" >&2; }
say() { printf '%s\n' "$*"; }
banner() { printf '\n==> %s\n' "$*"; }

# ---- the uninstall checklist -------------------------------------------------------------------------------------

checklist_text() {
	cat <<'EOF'
UNINSTALL CHECKLIST for the Vesta trial on this Mac

The trial puts these things on the machine. `mactrial.sh teardown` takes each one away; this is what to expect.

 1. LaunchAgents app.getvesta.vesta and app.getvesta.trial.dummy in ~/Library/LaunchAgents: booted out
    (launchctl bootout) and their plists removed.
 2. vesta serve, the engine (llama-server) and macmon: stopped. Nothing listens on port 7700.
 3. Tailscale, only if step 8 is run: an ephemeral, tagged, single-use auth key made in the admin console for this
    trial. teardown runs `tailscale logout`; YOU delete the node in the admin console and revoke the key there
    (Settings > Keys) even though it is single-use. teardown does not finish until --confirm tailscale-admin.
 4. An ssh key made for the trial (in the trial folder, never in ~/.ssh), authorised on the home Host with the marker
    vesta-trial-<id> in its comment. teardown removes that line from the home Host's authorized_keys and proves the key
    no longer logs in. If the home Host cannot be reached, remove the line by hand and --confirm home-ssh-key.
 5. The peer keys `vesta host add` made on both Hosts: `vesta host rm` revokes them.
 6. The folder ~/vesta-trial (the engine archive, weights, the vesta binary, config, state, logs, the keys).
 7. Nothing else: `leftovers` (step 10) lists every file changed since the stamp /tmp/vesta-trial.stamp, any LaunchAgent
    or listener left, and any vesta, llama or macmon process. Metal's shader cache under `getconf
    DARWIN_USER_CACHE_DIR` is the one known straggler: it belongs to the system and is harmless.

Nothing here needs sudo and nothing sets iogpu.wired_limit_mb. If anything asks for a password, stop.
EOF
}

# checklist_token is a number that changes when the checklist does: the proof that the checklist was printed.
checklist_token() { checklist_text | cksum | cut -d' ' -f1; }

# ---- small helpers -----------------------------------------------------------------------------------------------

is_darwin() { [ "$(uname -s)" = Darwin ]; }
uid() { id -u; }
domain() { echo "gui/$(uid)"; }
# getvesta_plists lists the getvesta LaunchAgent plists in ~/Library/LaunchAgents.
getvesta_plists() {
	local f
	for f in "$LAUNCH_AGENTS"/*[Gg][Ee][Tt][Vv][Ee][Ss][Tt][Aa]*; do
		if [ -e "$f" ]; then printf '%s\n' "$f"; fi
	done
}

# sed_escape makes a literal safe inside an extended-regex s/// of sed.
sed_escape() { printf '%s' "$1" | sed -e 's/[][\.*^$/|&?+(){}-]/\\&/g'; }

# jget FILE PATH prints a value of a JSON file (PATH like sample.vram_used); empty when missing or null.
jget() {
	if command -v jq >/dev/null 2>&1; then
		jq -r ".$2 // empty" "$1" 2>/dev/null || true
	else
		plutil -extract "$2" raw -o - "$1" 2>/dev/null || true
	fi
}

# within A B PCT: A is within PCT percent of B.
within() { awk -v a="$1" -v b="$2" -v p="$3" 'BEGIN { if (b <= 0) exit 1; d = a - b; if (d < 0) d = -d; exit !(d * 100 <= p * b) }'; }
# pct A B: |A-B| as a whole percent of B.
pct() { awk -v a="$1" -v b="$2" 'BEGIN { if (b <= 0) { print "?"; exit } d = a - b; if (d < 0) d = -d; printf "%.1f", d * 100 / b }'; }

wait_for() {
	local n=$1
	shift
	while [ "$n" -gt 0 ]; do
		if "$@"; then return 0; fi
		sleep "$TICK"
		n=$((n - 1))
	done
	"$@"
}

# procs REGEX: "pid command" of the processes whose command line matches, except this script, its subshells (they
# have its command line, which holds this repo's path and so "vesta") and its ancestors.
procs() {
	local self anc=" $$ " p=$$ pp
	self=$(ps -o command= -p $$ 2>/dev/null || true)
	while pp=$(ps -o ppid= -p "$p" 2>/dev/null | tr -d ' ') && [ -n "$pp" ] && [ "$pp" -gt 1 ]; do
		anc="$anc$pp "
		p=$pp
	done
	ps -axo pid=,command= | awk -v re="$1" -v anc="$anc" -v self="$self" '
		{ cmd = $0; sub(/^ *[0-9]+ +/, "", cmd) }
		cmd == self || cmd ~ /awk -v re=/ { next }
		index(anc, " " $1 " ") { next }
		$0 ~ re { print }'
}

# ---- the folder, the settings, the ledger ------------------------------------------------------------------------

trial_env() {
	export XDG_CONFIG_HOME=$T/config XDG_STATE_HOME=$T/state XDG_DATA_HOME=$T/data XDG_CACHE_HOME=$T/cache
	export PATH=$T/bin:$ORIG_PATH
}

sock_path() { printf '%s' "$T/state/vesta/control.sock"; }

settings_set() { # KEY VALUE
	local f=$T/settings tmp
	tmp=$(mktemp "$T/tmp/settings.XXXXXX")
	# shellcheck disable=SC2015
	{ [ -f "$f" ] && grep -v "^$1=" "$f" || true; } >"$tmp"
	printf '%s=%q\n' "$1" "$2" >>"$tmp"
	mv "$tmp" "$f"
}

load_settings() {
	[ -f "$T/settings" ] || die "no $T/settings: run setup first"
	# shellcheck disable=SC1091
	. "$T/settings"
}

ledger_add() { # KIND VALUE [NOTE]
	printf '%s\t%s\t%s\n' "$1" "$2" "${3:-}" >>"$T/ledger"
}
ledger_has() { [ -f "$T/ledger" ] && grep -q "^$1"$'\t' "$T/ledger"; }
ledger_val() { [ -f "$T/ledger" ] && awk -F'\t' -v k="$1" '$1 == k { v = $2 } END { print v }' "$T/ledger"; }

# need_trial: the folder exists, was made by setup and holds the current checklist.
need_trial() {
	[ -d "$T" ] || die "no trial folder $T: run setup first"
	[ -f "$T/UNINSTALL.txt" ] || die "$T has no UNINSTALL.txt: refusing to run without the uninstall checklist"
	[ "$(cksum <"$T/UNINSTALL.txt" | cut -d' ' -f1)" = "$(checklist_token)" ] ||
		die "$T/UNINSTALL.txt is not this script's checklist: refusing to run (run teardown with the script that made it)"
	[ -f "$T/ledger" ] || die "$T has no ledger"
	load_settings
	trial_env
}

require_platform() {
	[ "$(id -u)" != 0 ] || die "do not run this as root: nothing in the trial needs sudo"
	if [ "${MACTRIAL_ANY_OS:-}" != 1 ]; then
		is_darwin || die "this is for a Mac (Darwin); got $(uname -s)"
		[ "$(uname -m)" = arm64 ] || die "this is for Apple Silicon (arm64); got $(uname -m)"
	fi
}

V() { "$T/bin/vesta" "$@"; }

# ---- results -----------------------------------------------------------------------------------------------------

# redact removes what identifies the machine and its user from text on stdin.
redact() {
	local user host script=""
	user=$(id -un)
	host=$(hostname -s 2>/dev/null || hostname)
	script="s|$(sed_escape "$HOME")|~|g"
	if [ "${#user}" -ge 4 ]; then script="$script;s/$(sed_escape "$user")/user/g"; fi
	if [ "${#host}" -ge 4 ]; then script="$script;s/$(sed_escape "$host")/host/g"; fi
	sed -E -e "$script"
}

# logged FILE CMD...: run CMD, keep its output redacted in FILE, return its status.
logged() {
	local f=$1 rc=0
	shift
	mkdir -p "$(dirname "$f")"
	"$@" >"$f.raw" 2>&1 || rc=$?
	redact <"$f.raw" >"$f"
	rm -f "$f.raw"
	return "$rc"
}

verdict() { # PASS|FAIL|CHECK TEXT
	mkdir -p "$T/results"
	printf '%-5s %s\n' "$1" "$2" | redact | tee -a "$T/results/verdicts.txt"
	if [ "$1" = FAIL ]; then VERDICT_FAILS=$((VERDICT_FAILS + 1)); fi
	return 0
}

finish_step() { # N
	if [ "$VERDICT_FAILS" -gt 0 ]; then
		say "step $1: $VERDICT_FAILS FAIL (each is a card to file); the rest is in $T/results"
		return 1
	fi
	say "step $1 done; results in $T/results"
}

# ---- Vesta and the engine ----------------------------------------------------------------------------------------

serve_pid() { cat "$T/state/serve.pid" 2>/dev/null || true; }
serve_alive() {
	local p
	p=$(serve_pid)
	[ -n "$p" ] && kill -0 "$p" 2>/dev/null
}
serve_ready() { V ps >/dev/null 2>&1; }
agent_loaded() { launchctl print "$(domain)/$AGENT_LABEL" >/dev/null 2>&1; }

# serve_start runs serve as a job of its own process group (set -m): a background job of a script otherwise starts with
# SIGINT ignored, and step 6 sends serve a Ctrl-C.
serve_start() {
	mkdir -p "$T/state/vesta"
	: >>"$T/state/vesta/serve.log"
	set -m
	nohup "$T/bin/vesta" serve >>"$T/state/vesta/serve.log" 2>&1 </dev/null &
	echo $! >"$T/state/serve.pid"
	set +m
}

# serve_stop stops the foreground serve (SIGTERM, then what launchd's ExitTimeOut would do: SIGKILL after 270 s).
serve_stop() {
	local p
	p=$(serve_pid)
	[ -n "$p" ] || return 0
	if kill -0 "$p" 2>/dev/null; then
		kill -TERM "$p" 2>/dev/null || true
		if ! wait_for "${SERVE_STOP_WAIT:-270}" serve_gone "$p"; then kill -KILL "$p" 2>/dev/null || true; fi
	fi
	rm -f "$T/state/serve.pid"
}
serve_gone() { ! kill -0 "$1" 2>/dev/null; }

# restart_serve: through launchd when the agent is loaded, else the foreground serve.
restart_serve() {
	if agent_loaded; then
		launchctl kickstart -k "$(domain)/$AGENT_LABEL"
	else
		serve_stop
		serve_start
	fi
	wait_for 60 serve_ready || die "vesta serve did not answer on its control socket; see $T/state/vesta/serve.log"
}

# The processes of the trial are the ones named vesta, macmon and llama-*: matched as a whole word of the command line, so
# a path that merely contains "vesta" (this repo's clone) does not count.
PROC_RE='(^|[ /])(vesta|macmon|llama[A-Za-z0-9_.-]*)( |$)'
engine_procs() { procs '(^|[ /])llama-server( |$)'; }
no_engine() { [ -z "$(engine_procs)" ]; }

write_hostjson() {
	local listen="" yieldj="" sep="" a
	for a in $LISTEN; do
		listen="$listen$sep\"$a\""
		sep=", "
	done
	sep=""
	for a in ${YIELD:-}; do
		yieldj="$yieldj$sep\"$a\""
		sep=", "
	done
	mkdir -p "$T/config/vesta"
	{
		printf '{\n  "name": "%s",\n  "cards": ["%s"],\n  "cookbook": "%s",\n  "listen": [%s]' "$NAME" "$CARD" "$T/cookbook" "$listen"
		if [ -n "$yieldj" ]; then printf ',\n  "yield": [%s]' "$yieldj"; fi
		printf '\n}\n'
	} >"$T/config/vesta/host.json"
}

# ---- setup -------------------------------------------------------------------------------------------------------

sha256_of() {
	if command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | cut -d' ' -f1; else sha256sum "$1" | cut -d' ' -f1; fi
}

derive_card() { # chip brand, memory bytes
	local chip
	chip=$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]' | tr -s ' ' '-' | sed -e 's/^-//' -e 's/-$//')
	case "$chip" in apple-*) ;; *) chip="apple-$chip" ;; esac
	printf '%s-%sgb' "$chip" "$(awk -v b="$2" 'BEGIN { printf "%d", (b + 536870912) / 1073741824 }')"
}

cmd_setup() {
	local token="" vesta_bin="" vesta_sha="" cookbook="" model="" big="" macmon="" macmon_sha="" card="" name=trial-mac
	local tpl=$REPO/deploy/app.getvesta.vesta.plist.in
	while [ $# -gt 0 ]; do
		case $1 in
		--ack-checklist) token=${2:?--ack-checklist needs the token}; shift 2 ;;
		--vesta) vesta_bin=${2:?}; shift 2 ;;
		--vesta-sha256) vesta_sha=${2:?}; shift 2 ;;
		--cookbook) cookbook=${2:?}; shift 2 ;;
		--model) model=${2:?}; shift 2 ;;
		--big-model) big=${2:?}; shift 2 ;;
		--macmon) macmon=${2:?}; shift 2 ;;
		--macmon-sha256) macmon_sha=${2:?}; shift 2 ;;
		--card) card=${2:?}; shift 2 ;;
		--name) name=${2:?}; shift 2 ;;
		--plist-template) tpl=${2:?}; shift 2 ;;
		*) die "setup: unknown option $1" ;;
		esac
	done
	[ -n "$token" ] || die "refusing to set up without the uninstall checklist: run '$0 checklist', read it, and pass its token with --ack-checklist"
	[ "$token" = "$(checklist_token)" ] || die "--ack-checklist $token is not this checklist's token ($(checklist_token)): run '$0 checklist'"
# shellcheck disable=SC2015
	[ -n "$vesta_bin" ] && [ -n "$cookbook" ] && [ -n "$model" ] || die "setup needs --vesta, --cookbook and --model"
	require_platform
	[ -f "$vesta_bin" ] || die "no such file: $vesta_bin"
	[ -d "$cookbook" ] || die "no such directory: $cookbook"
	[ -f "$tpl" ] || die "no LaunchAgent template at $tpl (run this from a clone of the repo, or pass --plist-template)"
	case "$T" in /*) ;; *) die "the trial folder must be an absolute path: $T" ;; esac
	printf '%s' "$T" | grep -Eq '^[A-Za-z0-9._/+-]+$' || die "the trial folder $T may hold only letters, digits and . _ / + -"
	printf '%s' "$name" | grep -Eq '^[A-Za-z0-9._-]+$' || die "--name $name may hold only letters, digits and . _ -"

	banner "Leftovers check: nothing of Vesta may be on this Mac already"
	[ ! -e "$T" ] || die "$T exists already: a previous trial left it, run teardown first (or remove it by hand after reading it)"
	if [ -n "$(getvesta_plists)" ]; then
		die "a getvesta LaunchAgent is in $LAUNCH_AGENTS: this Mac already runs Vesta, the trial would collide with it"
	fi
	if [ -n "$(lsof -nP -iTCP:$PORT 2>/dev/null)" ]; then die "something listens on port $PORT: stop it first"; fi
	local running
	running=$(procs "$PROC_RE")
	[ -z "$running" ] || die "processes of an earlier install are running:
$running"

	banner "The control socket path must fit sun_path (104 bytes on macOS)"
	local n
	n=$(printf '%s' "$(sock_path)" | wc -c | tr -d ' ')
	[ "$n" -lt 104 ] || die "the control socket path $(sock_path) is $n bytes, 104 is the limit: use a shorter VESTA_TRIAL_DIR"

	banner "Making $T"
	touch "$STAMP"
	mkdir -p "$T"
	trap 'rm -rf "$T"' EXIT # a setup that fails leaves no folder behind
	chmod 700 "$T"
	mkdir -p "$T/bin" "$T/config/vesta" "$T/state/vesta" "$T/data" "$T/cache" "$T/tmp" "$T/results" "$T/ssh" "$T/secrets"
	checklist_text >"$T/UNINSTALL.txt"
	: >"$T/ledger"
	ledger_add stamp "$STAMP" "touched before the folder, for the leftovers check"
	ledger_add folder "$T" "rm -rf at the end of teardown"

	cp "$vesta_bin" "$T/bin/vesta"
	chmod +x "$T/bin/vesta"
	xattr -d com.apple.quarantine "$T/bin/vesta" 2>/dev/null || true
	if [ -n "$vesta_sha" ] && [ "$(sha256_of "$T/bin/vesta")" != "$vesta_sha" ]; then
		die "the vesta binary's sha256 is not $vesta_sha"
	fi
	if [ -n "$macmon" ]; then
		[ -f "$macmon" ] || die "no such file: $macmon"
		[ -n "$macmon_sha" ] || die "--macmon needs --macmon-sha256 (macmon is pinned like Berth)"
		cp "$macmon" "$T/bin/macmon"
		chmod +x "$T/bin/macmon"
		xattr -d com.apple.quarantine "$T/bin/macmon" 2>/dev/null || true
		[ "$(sha256_of "$T/bin/macmon")" = "$macmon_sha" ] || die "macmon's sha256 is not $macmon_sha"
	else
		warn "no --macmon: power and temperature will read 0 (decision 10)"
	fi
	cp -R "$cookbook" "$T/cookbook"

	if [ -z "$card" ]; then
		card=$(derive_card "$(sysctl -n machdep.cpu.brand_string)" "$(sysctl -n hw.memsize)")
	fi
	: >"$T/settings"
	settings_set NAME "$name"
	settings_set CARD "$card"
	settings_set LISTEN "127.0.0.1:$PORT"
	settings_set YIELD ""
	settings_set MODEL "$model"
	settings_set BIG_MODEL "$big"
	settings_set PLIST_TEMPLATE "$tpl"
	settings_set TRIAL_ID "vesta-trial-$(date +%Y%m%d-%H%M%S)"
	load_settings
	write_hostjson

	say "The trial folder is $T. Uninstall checklist (also in $T/UNINSTALL.txt):"
	say ""
	checklist_text
	say ""
	say "Card id for host.json: $CARD. Next: scripts/mactrial.sh step 1"
	trap - EXIT
}

# ---- step 1: ground truth, sanitized ---------------------------------------------------------------------------

# secrets_of RAWDIR prints the strings that identify this Mac or its user, one per line (at least 4 characters).
secrets_of() {
	local d=$1 sp=$1/system_profiler_hardware.txt
	{
		if [ -f "$sp" ]; then
			sed -n -E \
				-e 's/^[[:space:]]*Serial Number[^:]*:[[:space:]]*(.*[^[:space:]])[[:space:]]*$/\1/p' \
				-e 's/^[[:space:]]*Hardware UUID:[[:space:]]*(.*[^[:space:]])[[:space:]]*$/\1/p' \
				-e 's/^[[:space:]]*Provisioning UDID:[[:space:]]*(.*[^[:space:]])[[:space:]]*$/\1/p' "$sp"
		fi
		sed -n -E 's/.*"(IOPlatformSerialNumber|IOPlatformUUID)" = "([^"]*)".*/\2/p' "$d"/*.txt 2>/dev/null || true
		id -un
		hostname -s 2>/dev/null || hostname
		hostname
		scutil --get ComputerName 2>/dev/null || true
		scutil --get LocalHostName 2>/dev/null || true
	} | awk 'length($0) >= 4' | sort -u
}

# sanitize_file IN OUT SECRETSFILE
sanitize_file() {
	local in=$1 out=$2 secrets=$3 script lit
	script=$(mktemp "$T/tmp/sanitize.XXXXXX")
	{
		printf '%s\n' 's/^([[:space:]]*Serial Number[^:]*:).*/\1 REDACTED/'
		printf '%s\n' 's/^([[:space:]]*(Hardware UUID|Provisioning UDID):).*/\1 REDACTED/'
		printf '%s\n' 's/^([ |+o-]*"(IOPlatformSerialNumber|IOPlatformUUID|serial-number|IOMACAddress|ecid|unique-chip-id)" = ).*/\1REDACTED/'
		while IFS= read -r lit; do
			[ -n "$lit" ] || continue
			echo "s/$(sed_escape "$lit")/REDACTED/g"
		done <"$secrets"
		echo 's/[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}/00000000-0000-0000-0000-000000000000/g'
		echo 's/[0-9A-Fa-f]{8}-[0-9A-Fa-f]{16}/00000000-0000000000000000/g'
		echo 's/([0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}/00:00:00:00:00:00/g'
		echo 's|/Users/[^/ "]+|/Users/user|g'
	} >"$script"
	sed -E -f "$script" "$in" >"$out"
	rm -f "$script"
}

# check_sanitized DIR SECRETSFILE: nothing identifying survived in any file of DIR.
check_sanitized() {
	local dir=$1 secrets=$2 lit bad=0 left
	while IFS= read -r lit; do
		[ -n "$lit" ] || continue
		if grep -rqF -- "$lit" "$dir"; then
			warn "a sanitized file still holds a string that identifies this Mac or its user"
			bad=1
		fi
	done <"$secrets"
	left=$(grep -rhoE '[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}|([0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}' "$dir" |
		grep -v -x -e '00000000-0000-0000-0000-000000000000' -e '00:00:00:00:00:00' || true)
	if [ -n "$left" ]; then
		warn "a sanitized file still holds a UUID or MAC address"
		bad=1
	fi
	return "$bad"
}

step1() {
	need_trial
	banner "Step 1: ground truth, before Vesta"
	local raw=$T/tmp/raw out=$T/fixtures
	rm -rf "$raw" "$out"
	mkdir -p "$raw" "$out"
	sw_vers >"$raw/sw_vers.txt" 2>&1 || true
	sysctl hw.memsize iogpu.wired_limit_mb machdep.cpu.brand_string >"$raw/sysctl.txt" 2>&1 || true
	vm_stat >"$raw/vm_stat.txt" 2>&1 || true
	ioreg -r -d 1 -w0 -c AGXAccelerator >"$raw/ioreg_agx.txt" 2>&1 || true
	if command -v macmon >/dev/null 2>&1; then
		macmon pipe -s 5 >"$raw/macmon.txt" 2>&1 || true
	else
		say "no macmon on the PATH: macmon.txt is not captured"
	fi
	system_profiler SPHardwareDataType >"$raw/system_profiler_hardware.txt" 2>&1 || true
	local secrets=$T/tmp/secrets f
	secrets_of "$raw" >"$secrets"
	for f in "$raw"/*.txt; do sanitize_file "$f" "$out/$(basename "$f")" "$secrets"; done
	if ! check_sanitized "$out" "$secrets"; then
		rm -rf "$out" "$raw" "$secrets"
		die "step 1: the sanitizer left something identifying in the fixtures; they are deleted. Nothing was kept."
	fi
	rm -rf "$raw" "$secrets"
	mkdir -p "$T/results/step1"
	cp "$out"/*.txt "$T/results/step1/"
	verdict CHECK "step 1: $(find "$out" -name '*.txt' | wc -l | tr -d ' ') sanitized files in $out; read them, then commit them as testdata (internal/telemetry/testdata replaces its hand-written fixtures)"
	finish_step 1
}

# ---- step 2: host check -------------------------------------------------------------------------------------------

step2() {
	need_trial
	banner "Step 2: vesta host check"
	local f=$T/results/step2/host-check.txt rc=0
	logged "$f" V host check || rc=$?
	cat "$f"
	if [ "$rc" = 0 ]; then
		verdict PASS "host check reports no error"
	else
		verdict FAIL "host check exited $rc"
	fi
	if grep -i 'apple card' "$f" | grep -qiv 'warn\|error'; then
		verdict PASS "the apple card id ($CARD) is the one host check names"
	else
		verdict FAIL "host check does not say the apple card $CARD is ok"
	fi
	verdict CHECK "Berth must show as not applicable, macmon as found, Docker as absent but expected: read $f"
	grep -i 'berth\|macmon\|docker' "$f" || true
	finish_step 2
}

# ---- step 3: serve in the foreground (a background job of this script) --------------------------------------------

listeners() { lsof -nP -iTCP:$PORT -sTCP:LISTEN 2>/dev/null || true; }

step3() {
	need_trial
	banner "Step 3: vesta serve, loopback only, no LaunchAgent"
	if serve_alive; then say "serve already runs (pid $(serve_pid))"; else
		agent_loaded && die "the LaunchAgent is loaded: step 3 runs serve by hand"
		serve_start
	fi
	if wait_for 60 serve_ready; then
		verdict PASS "serve answers on its control socket $(sock_path)"
	else
		verdict FAIL "serve did not answer within 60 s; tail of its log:"
		tail -n 20 "$T/state/vesta/serve.log" | redact
		finish_step 3 || true
		return 1
	fi
	local l
	l=$(listeners)
	mkdir -p "$T/results/step3"
	printf '%s\n' "$l" | redact >"$T/results/step3/listeners.txt"
	if [ -z "$l" ]; then
		verdict FAIL "nothing listens on port $PORT"
	elif printf '%s\n' "$l" | awk -v port="$PORT" 'NR > 1 && index($0, "127.0.0.1:" port) == 0 { bad = 1 } END { exit !bad }'; then
		verdict FAIL "port $PORT listens beyond loopback (before any join): $l"
	else
		verdict PASS "port $PORT listens on loopback only"
	fi
	finish_step 3
}

# ---- step 4: install, up, three requests -------------------------------------------------------------------------

chat() { # N MAXTOKENS PROMPT; prints the HTTP code
	curl -sS --max-time 300 -o "$T/results/step4/chat$1.json" -w '%{http_code}' \
		-H "Authorization: Bearer $(cat "$T/config/vesta/keys/trial.key")" -H 'Content-Type: application/json' \
		-d "{\"model\":\"$MODEL\",\"max_tokens\":$2,\"messages\":[{\"role\":\"user\",\"content\":\"$3\"}]}" \
		"http://127.0.0.1:$PORT/v1/chat/completions" || echo 000
}

ioreg_inuse() {
	local out
	out=$(ioreg -r -d 1 -w0 -c AGXAccelerator 2>/dev/null) || return 1
	printf '%s\n' "$out" | grep -o '"In use system memory"=[0-9]*' | head -n 1 | cut -d= -f2 || true
}

# metrics_json FILE: this Host's /metrics, JSON.
metrics_json() { V --json metrics >"$1" 2>/dev/null; }

deployment_ready() {
	metrics_json "$T/tmp/m.json" && [ "$(jget "$T/tmp/m.json" deployment.state)" = ready ]
}

step4() {
	need_trial
	banner "Step 4: install and start $MODEL, three requests, then compare the numbers"
	serve_ready || die "serve does not answer: run step 3"
	mkdir -p "$T/results/step4"
	local d=$T/results/step4
	[ -f "$T/config/vesta/keys/trial.key" ] || V clients add trial --harness other >"$d/clients-add.txt" 2>&1 ||
		die "vesta clients add trial failed: $(cat "$d/clients-add.txt")"
	local before_inuse
	before_inuse=$(ioreg_inuse || true)
	logged "$d/install.txt" V install "$MODEL" || { tail -n 20 "$d/install.txt"; die "vesta install $MODEL failed (see $d/install.txt)"; }
	logged "$d/up.txt" V up "$MODEL" || { tail -n 20 "$d/up.txt"; die "vesta up $MODEL failed (see $d/up.txt)"; }
	local i code
	for i in 1 2 3; do
		code=$(chat "$i" 32 "Say hello in five words.")
		if [ "$code" = 200 ]; then verdict PASS "request $i answered 200"; else verdict FAIL "request $i answered $code ($d/chat$i.json)"; fi
	done

	# One long answer, sampled while it decodes.
	chat 4 600 "Write a long story about a lighthouse keeper." >"$T/tmp/chat4.code" &
	local bg=$! maxutil=0 u
	for i in 1 2 3 4 5 6; do
		sleep "$TICK"
		metrics_json "$T/tmp/m.json" || true
		u=$(jget "$T/tmp/m.json" sample.util_pct)
		if awk -v u="${u:-0}" -v m="$maxutil" 'BEGIN { exit !(u > m) }'; then maxutil=$u; fi
		cp "$T/tmp/m.json" "$d/metrics-during-decode.json"
	done
	wait "$bg" || true

	metrics_json "$d/metrics.json" || die "vesta metrics failed"
	local inuse limit vram_used dep_vram ram_total log sample_power sample_temp
	inuse=$(ioreg_inuse || true)
	limit=$(jget "$d/metrics.json" memory.limit)
	vram_used=$(jget "$d/metrics.json" sample.vram_used)
	dep_vram=$(jget "$d/metrics.json" sample.deployment_vram)
	ram_total=$(jget "$d/metrics.json" sample.ram_total)
	sample_power=$(jget "$d/metrics.json" sample.power_w)
	sample_temp=$(jget "$d/metrics.json" sample.temp_c)
	log=$(jget "$d/metrics.json" deployment.log)
	{
		echo "ioreg in use before up: ${before_inuse:-?}"
		echo "ioreg in use now: ${inuse:-?}"
		echo "vesta limit (memory.limit): ${limit:-?}"
		echo "vesta sample vram_used: ${vram_used:-?}  deployment_vram: ${dep_vram:-?}  ram_total: ${ram_total:-?}"
		echo "vesta sample power_w: ${sample_power:-?}  temp_c: ${sample_temp:-?}  max util_pct while decoding: $maxutil"
		echo "engine log: ${log:-?}"
	} >"$d/numbers.txt"
	cat "$d/numbers.txt"

	local want_ram
	want_ram=$(sysctl -n hw.memsize 2>/dev/null || true)
	if [ -n "$ram_total" ] && [ -n "$want_ram" ]; then
		if [ "$ram_total" = "$want_ram" ]; then verdict PASS "sample RAM total equals hw.memsize"; else verdict FAIL "sample RAM total $ram_total is not hw.memsize $want_ram"; fi
	fi
	verdict CHECK "RAM in use within 5 % of Activity Monitor: compare ram_used in $d/metrics.json with Activity Monitor by hand"

	# (a) the limit against what llama.cpp logged.
	local logged_mib logged_bytes
	if [ -n "$log" ] && [ -r "$log" ]; then
		logged_mib=$(grep -o 'recommendedMaxWorkingSetSize *= *[0-9.]*' "$log" | head -n 1 | grep -o '[0-9.]*$' || true)
	else
		logged_mib=""
	fi
	if [ -n "$logged_mib" ] && [ -n "$limit" ]; then
		logged_bytes=$(awk -v m="$logged_mib" 'BEGIN { printf "%.0f", m * 1048576 }')
		if within "$limit" "$logged_bytes" 1; then
			verdict PASS "Vesta's GPU memory limit $limit is within 1 % of llama.cpp's recommendedMaxWorkingSetSize ($logged_bytes)"
		else
			verdict FAIL "Vesta's limit $limit differs $(pct "$limit" "$logged_bytes") % from llama.cpp's recommendedMaxWorkingSetSize $logged_bytes: the rule is replaced (decision 7)"
		fi
	else
		verdict CHECK "limit vs recommendedMaxWorkingSetSize: could not read both (limit '${limit:-}', log '${log:-}'): compare by hand"
	fi
	# (b) the sample's GPU memory against ioreg.
	if [ -n "$vram_used" ] && [ -n "$inuse" ]; then
		if within "$vram_used" "$inuse" 10; then
			verdict PASS "sample GPU memory in use $vram_used is within 10 % of ioreg $inuse"
		else
			verdict FAIL "sample GPU memory in use $vram_used differs $(pct "$vram_used" "$inuse") % from ioreg $inuse"
		fi
		verdict CHECK "the rise at load ($((inuse - ${before_inuse:-0})) bytes) should be about the engine's reported Metal buffer size"
	else
		verdict CHECK "GPU memory in use vs ioreg: a reading is missing (sample '${vram_used:-}', ioreg '${inuse:-}')"
	fi
	# (c) util, power, temperature.
	if awk -v u="$maxutil" 'BEGIN { exit !(u > 0) }'; then verdict PASS "util rose above 0 during decode ($maxutil %)"; else verdict FAIL "util stayed 0 during decode"; fi
	if command -v macmon >/dev/null 2>&1; then
		macmon pipe -s 2 >"$d/macmon.txt" 2>&1 || true
		verdict CHECK "power $sample_power W and temperature $sample_temp C must agree with macmon's own readings: $d/macmon.txt"
	else
		verdict CHECK "no macmon: power and temperature read 0 by design"
	fi
	# (d) Usage against llama.cpp's own report of its Metal buffers.
	local bufs
	if [ -n "$log" ] && [ -r "$log" ]; then
		bufs=$(awk '/[Mm]etal/ && /buffer size/ { for (i = 1; i < NF; i++) if ($i == "=") { s += $(i + 1); break } } END { if (s > 0) printf "%.0f", s * 1048576 }' "$log")
	else
		bufs=""
	fi
	if [ -n "$bufs" ] && [ -n "$dep_vram" ] && [ "$dep_vram" != 0 ]; then
		if within "$dep_vram" "$bufs" 15; then
			verdict PASS "Usage (deployment_vram) $dep_vram is within 15 % of llama.cpp's Metal buffers $bufs"
		else
			verdict FAIL "Usage $dep_vram differs $(pct "$dep_vram" "$bufs") % from llama.cpp's Metal buffers $bufs: compare phys_footprint (decision 8)"
		fi
	else
		verdict CHECK "Usage vs llama.cpp's Metal buffers: no reading (deployment_vram '${dep_vram:-}', buffers '${bufs:-}'): compare by hand"
	fi
	finish_step 4
}

# ---- step 5: fit -------------------------------------------------------------------------------------------------

step5() {
	need_trial
	banner "Step 5: vesta fit"
	serve_ready || die "serve does not answer: run step 3"
	local d=$T/results/step5 a
	mkdir -p "$d"
	V --json fit "$MODEL" >"$d/fit-model.json" 2>"$d/fit-model.err" || true
	a=$(jget "$d/fit-model.json" fits)
	if [ "$a" = yes ]; then verdict PASS "fit $MODEL says yes"; else verdict FAIL "fit $MODEL says '${a:-nothing}' (see $d/fit-model.json)"; fi
	if printf '%s' "$(jget "$d/fit-model.json" detail)" | grep -qi 'limit'; then
		verdict PASS "the answer names the GPU memory limit"
	else
		verdict FAIL "the answer's detail does not name the limit: $(jget "$d/fit-model.json" detail)"
	fi
	if [ -z "${BIG_MODEL:-}" ]; then
		verdict CHECK "no --big-model at setup: run vesta fit on a recipe whose weights exceed the limit by hand; it must say no, naming the limit and the reserve"
	else
		V --json fit "$BIG_MODEL" >"$d/fit-big.json" 2>"$d/fit-big.err" || true
		a=$(jget "$d/fit-big.json" fits)
		if [ "$a" = no ]; then verdict PASS "fit $BIG_MODEL says no"; else verdict FAIL "fit $BIG_MODEL says '${a:-nothing}', expected no"; fi
		local det
		det=$(jget "$d/fit-big.json" detail)
		if printf '%s' "$det" | grep -qi 'limit' && printf '%s' "$det" | grep -qi 'reserve'; then
			verdict PASS "the no names the limit and the reserve"
		else
			verdict FAIL "the no does not name both the limit and the reserve: $det"
		fi
	fi
	finish_step 5
}

# ---- step 6: lifetime --------------------------------------------------------------------------------------------

state_of() { metrics_json "$T/tmp/m6.json" && jget "$T/tmp/m6.json" deployment.state; }
state_failed() { [ "$(state_of)" = failed ]; }
serve_down() { ! serve_alive; }

ensure_up() { # serve running and MODEL ready
	serve_alive || serve_start
	wait_for 60 serve_ready || die "serve did not come back"
	V up "$MODEL" >/dev/null 2>&1 || die "vesta up $MODEL failed"
	wait_for 120 deployment_ready || die "$MODEL did not become ready"
}

step6() {
	need_trial
	banner "Step 6: lifetime"
	agent_loaded && die "the LaunchAgent is loaded: step 6 runs serve by hand (boot it out first)"
	local d=$T/results/step6 t0
	mkdir -p "$d"
	ensure_up
	engine_procs >"$d/engine-before.txt" || true
	[ -s "$d/engine-before.txt" ] || verdict FAIL "no llama-server process is running although $MODEL is ready"

	say "kill -9 vesta serve: the guard must stop the engine within 10 s"
	kill -KILL "$(serve_pid)"
	t0=$SECONDS
	if wait_for 10 no_engine; then
		verdict PASS "serve killed with -9: the engine was gone after $((SECONDS - t0)) s"
	else
		verdict FAIL "serve killed with -9: the engine is still running after 10 s"
		engine_procs | while read -r p _; do kill -KILL "$p" 2>/dev/null || true; done
	fi
	rm -f "$T/state/serve.pid"

	say "kill -9 the engine: vesta ps must show it failed within 5 s, with the cause"
	ensure_up
	for p in $(engine_procs | awk '{print $1}'); do kill -KILL "$p" 2>/dev/null || true; done
	if wait_for 5 state_failed; then
		verdict PASS "engine killed with -9: the Deployment is failed (cause: $(jget "$T/tmp/m6.json" deployment.cause))"
	else
		verdict FAIL "engine killed with -9: state is '$(state_of)' after 5 s, expected failed"
	fi
	V ps >"$d/ps-after-engine-kill.txt" 2>&1 || true

	say "Ctrl-C on serve: the engine drains"
	ensure_up
	kill -INT "$(serve_pid)"
	if wait_for 240 serve_down && wait_for 60 no_engine; then
		verdict PASS "SIGINT on serve: serve and the engine stopped"
	else
		verdict FAIL "SIGINT on serve: serve or the engine is still running"
	fi
	rm -f "$T/state/serve.pid"
	local left
	left=$(procs "$PROC_RE" || true)
	if [ -z "$left" ]; then verdict PASS "no orphan in pgrep 'llama|vesta'"; else verdict FAIL "orphans: $left"; fi
	finish_step 6
}

# ---- step 7: launchd ---------------------------------------------------------------------------------------------

render_agent_plist() {
	local tpl=${PLIST_TEMPLATE:-$REPO/deploy/app.getvesta.vesta.plist.in}
	[ -f "$tpl" ] || die "no LaunchAgent template at $tpl"
	sed -e "s|@HOME@/.local/bin/vesta|$T/bin/vesta|g" \
		-e "s|@HOME@/.local/state/vesta|$T/state/vesta|g" \
		-e "s|@HOME@/.local/bin|$T/bin|g" \
		-e "s|@HOME@|$HOME|g" "$tpl" |
		awk -v c="$T/config" -v s="$T/state" -v d="$T/data" -v h="$T/cache" '
			/<key>PATH<\/key>/ {
				print "\t\t<key>XDG_CONFIG_HOME</key>\n\t\t<string>" c "</string>"
				print "\t\t<key>XDG_STATE_HOME</key>\n\t\t<string>" s "</string>"
				print "\t\t<key>XDG_DATA_HOME</key>\n\t\t<string>" d "</string>"
				print "\t\t<key>XDG_CACHE_HOME</key>\n\t\t<string>" h "</string>"
			}
			{ print }'
}

render_dummy_plist() {
	cat <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>$DUMMY_LABEL</string>
	<key>ProgramArguments</key>
	<array>
		<string>/bin/sleep</string>
		<string>3600</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
EOF
}

plist_path() { printf '%s/%s.plist' "$LAUNCH_AGENTS" "$1"; }

install_agent() { # LABEL RENDERFUNC
	local p
	p=$(plist_path "$1")
	mkdir -p "$LAUNCH_AGENTS"
	"$2" >"$p"
	ledger_add plist "$p" "remove"
	ledger_add launchd "$1" "launchctl bootout $(domain)/$1"
	launchctl bootstrap "$(domain)" "$p"
}

job_running() { # LABEL
	local out
	out=$(launchctl print "$(domain)/$1" 2>/dev/null) || return 1
	printf '%s\n' "$out" | grep -Eq 'state = running|pid = [0-9]+'
}
job_idle() { ! job_running "$1"; }
dummy_idle() { job_idle "$DUMMY_LABEL"; }
dummy_running() { job_running "$DUMMY_LABEL"; }

step7() {
	need_trial
	banner "Step 7: launchd"
	serve_alive && { serve_stop; say "stopped the foreground serve: launchd runs it from here"; }
	no_engine || die "an engine is still running"
	local d=$T/results/step7 lines
	mkdir -p "$d"
	if ! agent_loaded; then
		install_agent "$AGENT_LABEL" render_agent_plist
	fi
	wait_for 60 serve_ready || die "the LaunchAgent started but serve does not answer: see $T/state/vesta/serve.log"
	verdict PASS "the LaunchAgent serves ($(domain)/$AGENT_LABEL)"
	V up "$MODEL" >/dev/null 2>&1 || die "vesta up $MODEL failed"
	wait_for 120 deployment_ready || die "$MODEL did not become ready"
	lines=$(wc -l <"$T/state/vesta/serve.log" | tr -d ' ')
	say "launchctl kickstart -k: the engine must be stopped by serve's drain, serve must come back"
	launchctl kickstart -k "$(domain)/$AGENT_LABEL"
	if wait_for 280 no_engine; then verdict PASS "the engine is gone after the agent was kicked"; else verdict FAIL "the engine survived kickstart -k"; fi
	if wait_for 60 serve_ready; then verdict PASS "serve is back (KeepAlive/kickstart)"; else verdict FAIL "serve did not come back"; fi
	tail -n +"$((lines + 1))" "$T/state/vesta/serve.log" | redact >"$d/serve.log.after-kickstart"
	if [ -s "$d/serve.log.after-kickstart" ]; then
		verdict CHECK "serve.log was written; read $d/serve.log.after-kickstart: the engine must have been stopped by serve's drain, not by launchd"
	else
		verdict FAIL "serve.log has nothing new after the kickstart"
	fi

	say "yield: a dummy agent $DUMMY_LABEL (sleep 3600, no KeepAlive) that a start must stop and never restart"
	if ! launchctl print "$(domain)/$DUMMY_LABEL" >/dev/null 2>&1; then install_agent "$DUMMY_LABEL" render_dummy_plist; fi
	settings_set YIELD "$DUMMY_LABEL"
	load_settings
	write_hostjson
	restart_serve
	if wait_for 30 dummy_running; then verdict PASS "the dummy agent runs"; else verdict FAIL "the dummy agent does not run"; fi
	V down >/dev/null 2>&1 || true
	V up "$MODEL" >"$d/up-with-yield.txt" 2>&1 || verdict FAIL "vesta up $MODEL with a yielded job failed: $(tail -n 3 "$d/up-with-yield.txt")"
	if wait_for 60 dummy_idle; then
		sleep "$TICK"
		sleep "$TICK"
		if dummy_idle; then verdict PASS "the start stopped the dummy agent and it stayed stopped"; else verdict FAIL "the dummy agent was started again"; fi
	else
		verdict FAIL "the start did not stop the dummy agent"
	fi
	finish_step 7
}

# ---- step 8: join the Fleet (optional) ---------------------------------------------------------------------------

ts_cmd() {
	if [ "${TS_MODE:-app}" = userspace ]; then "$TS_BIN" --socket="$T/ts.sock" "$@"; else "$TS_BIN" "$@"; fi
}

find_tailscale() {
	if [ -n "${TS_BIN_OVERRIDE:-}" ]; then
		TS_BIN=$TS_BIN_OVERRIDE
	elif [ -x /Applications/Tailscale.app/Contents/MacOS/Tailscale ]; then
		TS_BIN=/Applications/Tailscale.app/Contents/MacOS/Tailscale
	else
		TS_BIN=$(command -v tailscale || true)
	fi
	[ -n "${TS_BIN:-}" ] || die "no tailscale CLI: install the Tailscale app, or pass --tailscale PATH"
}

hssh() { ssh -F "$T/ssh/config" "$HOME_TARGET" "$@"; }

# hssh_state says what logging in to the home Host with the trial key does: login, denied (the Host answered and refused
# the key) or unreachable (anything else: no proof either way).
hssh_state() {
	local err rc=0
	err=$(hssh true 2>&1 >/dev/null) || rc=$?
	if [ "$rc" = 0 ]; then
		echo login
	elif printf '%s' "$err" | grep -q 'Permission denied'; then
		echo denied
	else
		echo unreachable
	fi
}

write_ssh_wrapper() {
	local real
	real=$(PATH=$ORIG_PATH command -v ssh) || die "no ssh on the PATH"
	cat >"$T/bin/ssh" <<EOF
#!/bin/sh
# vesta host add runs plain "ssh": this wrapper makes it use the key made for the trial and the trial's own known_hosts.
exec "$real" -F "$T/ssh/config" "\$@"
EOF
	chmod +x "$T/bin/ssh"
	cat >"$T/ssh/config" <<EOF
Host *
	IdentityFile $T/ssh/id_ed25519
	IdentitiesOnly yes
	IdentityAgent none
	ForwardAgent no
	UserKnownHostsFile $T/ssh/known_hosts
	StrictHostKeyChecking accept-new
	BatchMode yes
EOF
}

step8() {
	need_trial
	banner "Step 8: join the Fleet (optional; only with the owner's agreement)"
	# shellcheck disable=SC2016 # the remote shell expands $HOME
	local home="" home_name="" alias="" home_key='$HOME/.config/vesta/keys/bench.key' TS_BIN_OVERRIDE=""
	TS_MODE=app
	while [ $# -gt 0 ]; do
		case $1 in
		--home) home=${2:?}; shift 2 ;;
		--home-name) home_name=${2:?}; shift 2 ;;
		--alias) alias=${2:?}; shift 2 ;;
		--home-key-file) home_key=${2:?}; shift 2 ;;
		--ts-mode) TS_MODE=${2:?}; shift 2 ;;
		--tailscale) TS_BIN_OVERRIDE=${2:?}; shift 2 ;;
		--tailscaled) TSD_BIN=${2:?}; shift 2 ;;
		*) die "step 8: unknown option $1" ;;
		esac
	done
# shellcheck disable=SC2015
	[ -n "$home" ] && [ -n "$home_name" ] && [ -n "$alias" ] || die "step 8 needs --home SSH-TARGET --home-name NAME --alias MODEL (the home Host's name in its Fleet, and a model that answers there)"
	case "$TS_MODE" in app | userspace) ;; *) die "--ts-mode is app or userspace" ;; esac
	printf '%s' "$home" | grep -Eq '^[A-Za-z0-9._@:-]+$' || die "--home $home is not a plain ssh target"
	settings_set HOME_TARGET "$home"
	load_settings
	local pub=$T/ssh/id_ed25519.pub
	if [ ! -f "$pub" ]; then
		write_ssh_wrapper
		ssh-keygen -q -t ed25519 -N '' -C "$TRIAL_ID" -f "$T/ssh/id_ed25519"
		ledger_add ssh-key "$T/ssh/id_ed25519" "marker $TRIAL_ID on $home"
		ledger_add home-ssh-key "$TRIAL_ID" "authorized on $home; teardown removes the line"
		say "An ssh key was made for this trial. On the home Host ($home), add this one line to ~/.ssh/authorized_keys:"
		say ""
		say "restrict $(cat "$pub")"
		say ""
		say "then run this step again. teardown removes the line (its comment is the marker $TRIAL_ID)."
		return 4
	fi
	hssh true >/dev/null 2>&1 || die "the trial key does not log in to $home yet: is the line in its authorized_keys?"
	verdict PASS "the trial ssh key logs in to $home"

	find_tailscale
	# A Mac that already has a Tailscale login is the owner's: never take it over.
	bs=$(ts_cmd status --json 2>/dev/null || true)
	if printf '%s' "$bs" | grep -q '"BackendState": *"Running"'; then
		die "this Mac's Tailscale is logged in already: it is the owner's, not ours. Use --ts-mode userspace"
	fi
	local keyfile=$T/secrets/tskey authkey=${MACTRIAL_TS_AUTHKEY:-}
	if [ -z "$authkey" ]; then
		[ -t 0 ] || die "no tailscale auth key: set MACTRIAL_TS_AUTHKEY or run on a terminal to type it (it is not echoed)"
		printf 'Tailscale auth key (ephemeral, tagged, single-use; not echoed): ' >&2
		IFS= read -rs authkey
		printf '\n' >&2
	fi
	(umask 077 && printf '%s' "$authkey" >"$keyfile")
	authkey=""
	unset MACTRIAL_TS_AUTHKEY
	if [ "$TS_MODE" = userspace ]; then
		local tsd=${TSD_BIN:-$(command -v tailscaled || true)}
		[ -n "$tsd" ] || { rm -f "$keyfile"; die "userspace mode needs tailscaled: --tailscaled PATH"; }
		mkdir -p "$T/tailscale"
		nohup "$tsd" --tun=userspace-networking --statedir="$T/tailscale" --socket="$T/ts.sock" >"$T/tailscale/tailscaled.log" 2>&1 </dev/null &
		echo $! >"$T/tailscale/tailscaled.pid"
		ledger_add tailscaled "$T/tailscale/tailscaled.pid" "kill"
		sleep "$TICK"
	fi
	ledger_add tailscale-node "${TRIAL_ID}" "tailscale logout; delete the node in the admin console"
	ledger_add tailscale-key "single-use auth key" "revoke in the admin console"
	local hn=$TRIAL_ID rc=0
	ts_cmd up "--auth-key=file:$keyfile" "--hostname=$hn" --accept-dns=false --accept-routes=false >"$T/results/tailscale-up.txt" 2>&1 || rc=$?
	rm -f "$keyfile"
	[ "$rc" = 0 ] || { redact <"$T/results/tailscale-up.txt" >&2; die "tailscale up failed ($rc)"; }
	local ip
	ip=$(ts_cmd ip -4 | head -n 1)
	[ -n "$ip" ] || die "tailscale gave no IPv4 address"
	verdict PASS "joined the tailnet as $hn, address $ip (the node and key are to be deleted in the admin console at teardown)"

	settings_set LISTEN "127.0.0.1:$PORT $ip:$PORT"
	load_settings
	write_hostjson
	if serve_alive || agent_loaded; then
		restart_serve
	else
		serve_start
		wait_for 60 serve_ready || true
	fi
	if ! serve_ready; then
		verdict FAIL "serve does not answer with $ip in listen (userspace tailscaled has no local address to bind: use the app)"
		finish_step 8 || true
		return 1
	fi
	local d=$T/results/step8
	mkdir -p "$d"
	if logged "$d/host-add.txt" V host add "$home"; then
		ledger_add peer "$home_name" "vesta host rm $home_name (drops the peer keys on both Hosts)"
		verdict PASS "vesta host add $home"
	else
		ledger_add peer "$home_name" "host add may have half run: host rm $home_name"
		verdict FAIL "vesta host add $home failed: $(tail -n 3 "$d/host-add.txt")"
	fi
	logged "$d/host-ls.txt" V host ls || true
	V up "$MODEL" >/dev/null 2>&1 || true
	local code
	code=$(hssh "curl -sS -o /dev/null -w '%{http_code}' --max-time 300 -H \"Authorization: Bearer \$(cat $home_key)\" -H 'Content-Type: application/json' -d '{\"model\":\"$alias\",\"max_tokens\":16,\"messages\":[{\"role\":\"user\",\"content\":\"Say hello.\"}]}' http://127.0.0.1:$PORT/v1/chat/completions" 2>"$d/home-request.err" || true)
	if [ "$code" = 200 ]; then
		verdict PASS "a request for $alias on the home Host was answered 200"
		verdict CHECK "it must have been forwarded to this Mac: vesta metrics here shows a new run for the recipe ($d/host-ls.txt)"
	else
		verdict FAIL "the request for $alias on the home Host answered '${code:-nothing}'"
	fi
	finish_step 8
}

# ---- step 9: teardown --------------------------------------------------------------------------------------------

confirmed() { case " $CONFIRMED " in *" $1 "*) return 0 ;; *) return 1 ;; esac; }

teardown_report() { printf '  %-5s %s\n' "$1" "$2"; }

cmd_teardown() {
	local keep="" discard=0
	CONFIRMED=""
	while [ $# -gt 0 ]; do
		case $1 in
		--keep-results) keep=${2:?}; shift 2 ;;
		--discard-results) discard=1; shift ;;
		--confirm) CONFIRMED="$CONFIRMED ${2:?}"; shift 2 ;;
		*) die "teardown: unknown option $1" ;;
		esac
	done
	need_trial
	banner "Step 9: uninstall"
	local open=0 p label
	if [ -d "$T/fixtures" ] && [ -z "$keep" ] && [ "$discard" = 0 ]; then
		die "the sanitized fixtures and results in $T would be deleted: pass --keep-results DIR (outside the home folder, e.g. a USB stick) or --discard-results"
	fi
	if [ -n "$keep" ]; then
		mkdir -p "$keep"
		cp -R "$T/results" "$keep/"
		[ ! -d "$T/fixtures" ] || cp -R "$T/fixtures" "$keep/"
		say "kept the sanitized results and fixtures in $keep"
	fi

	# Peer keys first: host rm needs the daemon and the ssh key.
	if ledger_has peer; then
		local peer
		peer=$(ledger_val peer)
		if ! serve_ready; then
			agent_loaded || serve_alive || serve_start
			wait_for 60 serve_ready || true
		fi
		if V host rm "$peer" >"$T/results/host-rm.txt" 2>&1; then
			teardown_report ok "vesta host rm $peer (peer keys revoked on both Hosts)"
		else
			warn "vesta host rm $peer from here failed: $(tail -n 2 "$T/results/host-rm.txt")"
			if [ -n "${HOME_TARGET:-}" ] && hssh "PATH=\$HOME/.local/bin:\$PATH vesta host rm $NAME" >>"$T/results/host-rm.txt" 2>&1; then
				teardown_report ok "vesta host rm $NAME on $HOME_TARGET (peer keys revoked there)"
			else
				teardown_report OPEN "the peer keys: run 'vesta host rm $NAME' on the home Host by hand"
				open=1
			fi
		fi
	fi

	# The agents, serve, the engine.
	for label in "$AGENT_LABEL" "$DUMMY_LABEL"; do
		launchctl bootout "$(domain)/$label" >/dev/null 2>&1 || true
	done
	while IFS=$'\t' read -r kind p _; do
		if [ "$kind" = plist ]; then rm -f "$p"; fi
	done <"$T/ledger"
	teardown_report ok "LaunchAgents booted out, plists removed"
	serve_stop
	for p in $(engine_procs | awk '{print $1}'); do kill -TERM "$p" 2>/dev/null || true; done
	wait_for 30 no_engine || true
	for p in $(procs "$PROC_RE" | grep -F "$T/" | awk '{print $1}'); do kill -KILL "$p" 2>/dev/null || true; done
	teardown_report ok "serve and the engines stopped"

	# Tailscale.
	if ledger_has tailscale-node; then
		find_tailscale_quiet
		if [ -n "${TS_BIN:-}" ]; then
			if [ -f "$T/tailscale/tailscaled.pid" ]; then TS_MODE=userspace; fi
			ts_cmd logout >/dev/null 2>&1 || true
			ts_cmd down >/dev/null 2>&1 || true
			teardown_report ok "tailscale logout"
		else
			teardown_report OPEN "no tailscale CLI found to log out: log out in the Tailscale app"
			open=1
		fi
		if [ -f "$T/tailscale/tailscaled.pid" ]; then kill "$(cat "$T/tailscale/tailscaled.pid")" 2>/dev/null || true; fi
		if confirmed tailscale-admin; then
			teardown_report ok "admin console: node deleted and auth key revoked (your word)"
		else
			teardown_report OPEN "delete the node $(ledger_val tailscale-node) in the Tailscale admin console and revoke the auth key, then --confirm tailscale-admin"
			open=1
		fi
	fi

	if ledger_has home-ssh-key; then
		local marker state
		marker=$(ledger_val home-ssh-key)
		if [ -z "${HOME_TARGET:-}" ] || [ ! -f "$T/ssh/config" ]; then
			teardown_report OPEN "the trial key on the home Host: remove the line with $marker from its authorized_keys, then --confirm home-ssh-key"
			if ! confirmed home-ssh-key; then open=1; fi
		else
			state=$(hssh_state)
			if [ "$state" = login ]; then
				hssh "f=\$HOME/.ssh/authorized_keys; tmp=\$f.\$\$.vesta-trial; grep -vF '$marker' \"\$f\" >\"\$tmp\"; cat \"\$tmp\" >\"\$f\"; rm -f \"\$tmp\"" >/dev/null 2>&1 || true
				state=$(hssh_state)
			fi
			case $state in
			denied) teardown_report ok "the trial key no longer logs in to $HOME_TARGET (checked: permission denied)" ;;
			*)
				teardown_report OPEN "could not prove the trial key is revoked on $HOME_TARGET ($state): remove the line with $marker from its authorized_keys, then --confirm home-ssh-key"
				if ! confirmed home-ssh-key; then open=1; fi
				;;
			esac
		fi
	fi

	if [ "$open" = 1 ]; then
		say ""
		say "teardown is not finished: the lines marked OPEN need you. $T is kept (it holds the ledger). Run teardown again."
		return 3
	fi
	rm -rf "$T"
	teardown_report ok "$T removed"
	say ""
	say "Now step 10: scripts/mactrial.sh leftovers"
}

find_tailscale_quiet() {
	TS_BIN=""
	if [ -x /Applications/Tailscale.app/Contents/MacOS/Tailscale ]; then
		TS_BIN=/Applications/Tailscale.app/Contents/MacOS/Tailscale
	else
		TS_BIN=$(command -v tailscale || true)
	fi
	if [ -n "${TS_BIN_OVERRIDE:-}" ]; then TS_BIN=$TS_BIN_OVERRIDE; fi
}

# ---- step 10: nothing left ---------------------------------------------------------------------------------------

cmd_leftovers() {
	local keep=0
	while [ $# -gt 0 ]; do
		case $1 in
		--keep-stamp) keep=1; shift ;;
		*) die "leftovers: unknown option $1" ;;
		esac
	done
	banner "Step 10: nothing left"
	mkdir -p "$(dirname "$STAMP")"
	[ -f "$STAMP" ] || die "no stamp $STAMP: the trial did not run on this Mac (or its stamp was removed); nothing to compare with"
	local l
	if [ -e "$T" ]; then verdict FAIL "the trial folder $T still exists"; fi
	l=$(find "$HOME" -newer "$STAMP" -not -path "$T/*" -not -path "$T" -not -path "$HOME/Library/Caches/*" 2>/dev/null | head -n 60 || true)
	if [ -z "$l" ]; then verdict PASS "no file under $HOME changed since the stamp"; else
		verdict CHECK "files changed since the stamp: each must be explained (yours, or the system's):"
		printf '%s\n' "$l"
	fi
	l=$(getvesta_plists)
	if [ -z "$l" ]; then verdict PASS "no getvesta LaunchAgent plist"; else verdict FAIL "LaunchAgent plists left: $l"; fi
	if launchctl print "$(domain)/$AGENT_LABEL" >/dev/null 2>&1 || launchctl print "$(domain)/$DUMMY_LABEL" >/dev/null 2>&1; then
		verdict FAIL "a trial agent is still loaded in $(domain)"
	else
		verdict PASS "no trial agent is loaded"
	fi
	l=$(lsof -nP -iTCP:$PORT 2>/dev/null || true)
	if [ -z "$l" ]; then verdict PASS "nothing uses port $PORT"; else verdict FAIL "port $PORT is in use: $l"; fi
	l=$(procs "$PROC_RE" || true)
	if [ -z "$l" ]; then verdict PASS "no vesta, llama or macmon process"; else verdict FAIL "processes left: $l"; fi
	verdict CHECK "Metal's shader cache under $(getconf DARWIN_USER_CACHE_DIR 2>/dev/null || echo 'the per-user cache dir') is the known straggler: it belongs to the system"
	if [ "$VERDICT_FAILS" = 0 ] && [ "$keep" = 0 ]; then rm -f "$STAMP"; fi
	if [ "$VERDICT_FAILS" -gt 0 ]; then
		say "step 10: $VERDICT_FAILS FAIL"
		return 1
	fi
	say "step 10 done"
}

# ---- the rest ----------------------------------------------------------------------------------------------------

cmd_status() {
	need_trial
	say "trial folder: $T (card $CARD, listen: $LISTEN)"
	say "ledger (kind, value, how it is revoked):"
	column -t -s "$(printf '\t')" "$T/ledger" 2>/dev/null || cat "$T/ledger"
	if serve_alive; then say "serve: running, pid $(serve_pid)"; else say "serve: not running by hand"; fi
	if agent_loaded; then say "LaunchAgent: loaded"; fi
}

cmd_env() {
	need_trial
	printf 'export XDG_CONFIG_HOME=%q XDG_STATE_HOME=%q XDG_DATA_HOME=%q XDG_CACHE_HOME=%q\n' "$XDG_CONFIG_HOME" "$XDG_STATE_HOME" "$XDG_DATA_HOME" "$XDG_CACHE_HOME"
	printf 'export PATH=%q\n' "$T/bin:$ORIG_PATH"
}

cmd_step() {
	local n=${1:-}
	[ -n "$n" ] || die "step needs a number, 1 to 10"
	shift
	case "$n" in
	1) require_platform; step1 ;;
	2) require_platform; step2 ;;
	3) require_platform; step3 ;;
	4) require_platform; step4 ;;
	5) require_platform; step5 ;;
	6) require_platform; step6 ;;
	7) require_platform; step7 ;;
	8) require_platform; step8 "$@" ;;
	9) cmd_teardown "$@" ;;
	10) cmd_leftovers "$@" ;;
	*) die "no step $n: steps are 1 to 10" ;;
	esac
}

usage() { awk 'NR > 1 && /^#/ { print; next } NR > 1 { exit }' "$SELF" | sed 's/^# \{0,1\}//'; }

main() {
	local cmd=${1:-}
	[ -n "$cmd" ] || { usage; exit 2; }
	shift
	case "$cmd" in
	-h | --help | help) usage ;;
	checklist)
		checklist_text
		say ""
		say "token: $(checklist_token)"
		;;
	setup) cmd_setup "$@" ;;
	step) cmd_step "$@" ;;
	teardown) cmd_teardown "$@" ;;
	leftovers) cmd_leftovers "$@" ;;
	status) cmd_status ;;
	env) cmd_env ;;
	render-plist)
		need_trial
		case ${1:-} in
		agent) render_agent_plist ;;
		dummy) render_dummy_plist ;;
		*) die "render-plist agent|dummy" ;;
		esac
		;;
	*)
		echo "mactrial: unknown command $cmd" >&2
		usage >&2
		exit 2
		;;
	esac
}

main "$@"

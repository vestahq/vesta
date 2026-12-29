#!/usr/bin/env bash
# Tests site/install.sh against a release built by scripts/release.sh, in a clean container: scripts/installtest.sh
#
# Builds a snapshot release (or uses the one in RELEASE_DIR), serves it over http on 127.0.0.1 and runs the installer in
# IMAGE (default alpine:3.20: busybox sh, wget and tar, nothing else installed) with VESTA_BASE_URL pointing at it.
# Checks that it installs the binary and says which version, puts nothing in place when the archive does not match
# checksums.txt, refuses an unsupported architecture, and upgrades over an installed vesta. Needs docker and python3.
# VESTA_TEST_TAG is the tag RELEASE_DIR was built for (default v0.0.0-snapshot). Takes about a minute, most of it the three cross-builds.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

image=${IMAGE:-alpine:3.20}
tag=${VESTA_TEST_TAG:-v0.0.0-snapshot}
work=$(mktemp -d)
server=
cleanup() {
	[ -z "$server" ] || kill "$server" 2>/dev/null || true
	rm -rf "$work"
}
trap cleanup EXIT

release=${RELEASE_DIR:-}
if [ -z "$release" ]; then
	release=$work/release
	scripts/release.sh "$tag" "$release" >/dev/null
fi
cp -r "$release" "$work/good"
cp -r "$release" "$work/bad"
# The tampered release: one byte of the linux/amd64 archive is changed, its checksum line is left as it was.
python3 - "$work/bad" <<'PY'
import glob, sys
for p in glob.glob(sys.argv[1] + "/*linux_*.tar.gz"):
    b = bytearray(open(p, "rb").read())
    b[-1] ^= 0xFF
    open(p, "wb").write(b)
PY

port=$((20000 + RANDOM % 20000))
(cd "$work" && exec python3 -m http.server "$port" --bind 127.0.0.1 >/dev/null 2>&1) &
server=$!
for _ in $(seq 50); do
	python3 -c "import socket; socket.create_connection(('127.0.0.1', $port), 0.2)" 2>/dev/null && break
	sleep 0.1
done

fail=0
check() { # check NAME CONDITION-OUTPUT
	if [ "$2" = ok ]; then echo "ok   $1"; else echo "FAIL $1: $2"; fail=1; fi
}

# in_container DIR SCRIPT runs SCRIPT (sh) in a fresh container with site/install.sh and the release served from DIR.
in_container() {
	docker run --rm --network host -v "$PWD/site/install.sh:/install.sh:ro" \
		-e VESTA_BASE_URL="http://127.0.0.1:$port/$1" -e VESTA_VERSION="$tag" "$image" sh -c "$2"
}

out=$(in_container good 'sh /install.sh 2>&1 && ~/.local/bin/vesta version && ~/.local/bin/vesta --version') || true
case $out in
*"installed vesta $tag"*"is not on your PATH"*"run: vesta init"*"vesta $tag ("*) check "installs and says what to do next" ok ;;
*) check "installs and says what to do next" "$out" ;;
esac

out=$(in_container good 'sh /install.sh >/dev/null 2>&1; sh /install.sh 2>&1; echo "exit $?"; ls -A ~/.local/bin') || true
case $out in
*"exit 0"*) check "runs again over an installed vesta, leaving only vesta" "$(printf %s "$out" | grep -qx vesta && ! printf %s "$out" | grep -q '\.vesta\.new' && echo ok || echo "$out")" ;;
*) check "runs again over an installed vesta, leaving only vesta" "$out" ;;
esac

out=$(in_container bad 'sh /install.sh 2>&1; echo "exit $?"; ls ~/.local/bin 2>&1') || true
case $out in
*"checksum mismatch"*"exit 1"*) check "refuses an archive that does not match checksums.txt" "$(printf %s "$out" | grep -q 'vesta$' && echo "$out" || echo ok)" ;;
*) check "refuses an archive that does not match checksums.txt" "$out" ;;
esac

out=$(in_container good 'mkdir /shim; printf "#!/bin/sh\ncase \$1 in -m) echo riscv64;; *) echo Linux;; esac\n" > /shim/uname; chmod +x /shim/uname; PATH=/shim:$PATH sh /install.sh 2>&1; echo "exit $?"') || true
case $out in
*"no vesta release for Linux/riscv64"*"supported: linux/amd64"*"exit 1"*) check "refuses an unsupported architecture" ok ;;
*) check "refuses an unsupported architecture" "$out" ;;
esac

out=$(in_container good 'VESTA_BIN_DIR=/opt/bin sh /install.sh 2>&1; /opt/bin/vesta version') || true
case $out in
*"vesta $tag"*) check "installs to VESTA_BIN_DIR" ok ;;
*) check "installs to VESTA_BIN_DIR" "$out" ;;
esac

out=$(in_container good 'INSTALL_DIR=/opt/a sh /install.sh >/dev/null 2>&1; echo "exit $?"; /opt/a/vesta version; ls -A ~/.local/bin 2>/dev/null | wc -l') || true
case $out in
"exit 0"*"vesta $tag"*"0") check "installs to INSTALL_DIR, not ~/.local/bin" ok ;;
*) check "installs to INSTALL_DIR, not ~/.local/bin" "$out" ;;
esac

out=$(in_container good 'BIN_DIR=/opt/b INSTALL_DIR=/opt/a sh /install.sh >/dev/null 2>&1; echo "exit $?"; ls -A /opt/b; ls -A /opt/a 2>/dev/null | wc -l') || true
case $out in
"exit 0"*"vesta"*"0") check "BIN_DIR wins over INSTALL_DIR" ok ;;
*) check "BIN_DIR wins over INSTALL_DIR" "$out" ;;
esac

[ "$fail" = 0 ] && echo "installtest: all green" || { echo "installtest: failed"; exit 1; }

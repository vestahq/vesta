#!/bin/sh
# Installs vesta from its latest GitHub release into ~/.local/bin. Read it, then run it:
#
#   curl -fsSL https://getvesta.app/install.sh | sh
#
# It detects your OS and architecture, downloads the release archive and checks it against the release's
# checksums.txt (sha256) before it installs anything, and never uses sudo. Run it again to upgrade.
#
#   VESTA_VERSION   a tag to install instead of the latest, such as v0.1.0
#   VESTA_BIN_DIR   where to put vesta instead of ~/.local/bin (the only variable that moves it: INSTALL_DIR and BIN_DIR,
#                   which other installers read, stop this one before it writes anything)
#
# Supported: linux/amd64, linux/arm64 and darwin/arm64 (Apple silicon). Needs curl or wget, tar, and sha256sum or shasum.
# VESTA_BASE_URL (a directory holding the archive and checksums.txt) replaces the GitHub download, for a mirror or a test.
set -eu

repo=vestahq/vesta

say() { printf '%s\n' "$*" >&2; }
die() {
	say "install.sh: $*"
	exit 1
}
have() { command -v "$1" >/dev/null 2>&1; }

# fetch URL FILE downloads to FILE; a failed download (any HTTP error too) fails the install.
fetch() {
	if have curl; then
		curl -fsSL -o "$2" "$1"
	else
		wget -q -O "$2" "$1"
	fi
}

# latest_tag prints the tag of the latest release: GitHub redirects /releases/latest to /releases/tag/TAG.
latest_tag() {
	url=https://github.com/$repo/releases/latest
	if have curl; then
		final=$(curl -fsSL -o /dev/null -w '%{url_effective}' "$url") || return 1
	else
		final=$(wget -q --max-redirect=0 -S -O /dev/null "$url" 2>&1 | sed -n 's/^ *[Ll]ocation: *//p' | tr -d '\r' | tail -n 1) || return 1
	fi
	case $final in
	*/releases/tag/*) printf '%s\n' "${final##*/}" ;;
	*) return 1 ;;
	esac
}

sha256_of() {
	if have sha256sum; then
		sha256sum "$1" | cut -d ' ' -f 1
	else
		shasum -a 256 "$1" | cut -d ' ' -f 1
	fi
}

main() {
	have curl || have wget || die "needs curl or wget"
	have tar || die "needs tar"
	have sha256sum || have shasum || die "needs sha256sum or shasum to check the download"

	os=$(uname -s)
	arch=$(uname -m)
	case $os/$arch in
	Linux/x86_64 | Linux/amd64) target=linux_amd64 ;;
	Linux/aarch64 | Linux/arm64) target=linux_arm64 ;;
	Darwin/arm64) target=darwin_arm64 ;;
	*) die "no vesta release for $os/$arch; supported: linux/amd64, linux/arm64 and darwin/arm64 (Apple silicon)" ;;
	esac

	# Another installer's variable is a guess at this one's: going on would put vesta in ~/.local/bin, over the one there.
	for v in INSTALL_DIR BIN_DIR; do
		eval "val=\${$v:-}"
		[ -z "$val" ] || [ -n "${VESTA_BIN_DIR:-}" ] || die "$v is not read here; set VESTA_BIN_DIR=$val to install there (nothing was installed)"
	done
	if [ -n "${VESTA_BIN_DIR:-}" ]; then
		bindir=$VESTA_BIN_DIR
	else
		[ -n "${HOME:-}" ] || die "HOME is not set; set VESTA_BIN_DIR to where vesta should go"
		bindir=$HOME/.local/bin
	fi

	tag=${VESTA_VERSION:-}
	if [ -z "$tag" ]; then
		tag=$(latest_tag) || die "cannot find the latest release of $repo; set VESTA_VERSION to a tag listed at https://github.com/$repo/releases"
	fi
	case $tag in
	v[0-9]*) ;;
	[0-9]*) tag=v$tag ;;
	*) die "VESTA_VERSION must look like v0.1.0, got $tag" ;;
	esac
	version=${tag#v}
	file=vesta_${version}_${target}.tar.gz
	base=${VESTA_BASE_URL:-https://github.com/$repo/releases/download/$tag}

	tmp=$(mktemp -d "${TMPDIR:-/tmp}/vesta-install.XXXXXX")
	trap 'rm -rf "$tmp"' EXIT HUP INT TERM

	say "installing vesta $tag for $os/$arch"
	fetch "$base/checksums.txt" "$tmp/checksums.txt" || die "cannot download $base/checksums.txt (is $tag a release?)"
	fetch "$base/$file" "$tmp/$file" || die "cannot download $base/$file"

	want=$(awk -v f="$file" '$2 == f || $2 == "*" f { print $1; exit }' "$tmp/checksums.txt")
	[ -n "$want" ] || die "checksums.txt has no entry for $file"
	got=$(sha256_of "$tmp/$file")
	if [ "$got" != "$want" ]; then
		die "checksum mismatch for $file (expected $want, got $got); nothing was installed"
	fi

	tar -xzf "$tmp/$file" -C "$tmp" vesta || die "cannot unpack $file"
	chmod 755 "$tmp/vesta"
	"$tmp/vesta" version >/dev/null 2>&1 || die "the downloaded vesta does not run on this machine; nothing was installed"

	mkdir -p "$bindir" || die "cannot create $bindir; set VESTA_BIN_DIR to a directory you can write (this script never uses sudo)"
	# Copied under a temporary name and renamed, so a running vesta or an interrupted install never leaves half a file.
	cp "$tmp/vesta" "$bindir/.vesta.new.$$" || die "cannot write to $bindir; set VESTA_BIN_DIR to a directory you can write (this script never uses sudo)"
	mv -f "$bindir/.vesta.new.$$" "$bindir/vesta"
	say "installed $("$bindir/vesta" version) to $bindir/vesta"

	case ":$PATH:" in
	*":$bindir:"*) ;;
	*)
		shown=$bindir
		case $bindir in "$HOME"/*) shown=\$HOME${bindir#"$HOME"} ;; esac
		say ""
		say "$bindir is not on your PATH. Add it to your shell's startup file:"
		case ${SHELL:-} in
		*/fish) say "  fish_add_path \"$shown\"" ;;
		*) say "  export PATH=\"$shown:\$PATH\"" ;;
		esac
		;;
	esac
	first=$(command -v vesta 2>/dev/null || true)
	if [ -n "$first" ] && [ "$first" != "$bindir/vesta" ]; then
		say ""
		say "note: $first comes first on your PATH, so \`vesta\` runs that one, not the one just installed"
	fi
	say ""
	say "run: vesta init"
}

main "$@"

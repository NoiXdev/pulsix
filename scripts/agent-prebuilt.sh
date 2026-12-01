#!/bin/sh
# agent-prebuilt.sh — swap the signed macOS agents into a dist.
#
# The macOS agents are signed and notarized on a macOS runner before the
# manager image is built (backlog 3.48), because a signature with a secure
# timestamp is not reproducible: the image and the GitHub release have to
# carry the very same signed file, so it is made once and handed to both.
# The release hands it to the image build through the shared workflow's
# context_artifact (at internal/agentdist/prebuilt), and to
# release-agents.yml through the same artifact; both run this after
# agent-binaries.sh built the full dist.
#
# A prebuilt directory holds:
#
#   release-tag                                  the tag the agents were built for
#   pulsix-agent-darwin-<arch>                   the signed binary
#   pulsix-agent-darwin-<arch>.sha256            "<hash>  <name>" of it
#   pulsix-agent-darwin-<arch>.unsigned.sha256   "<hash>  <name>" of the
#                                                binary the signing job signed
#
# Before anything is replaced, every one of these must hold:
#
#   - release-tag is the tag this build stamps (--tag); a mismatch names
#     both, since it means the signing run predicted another tag;
#   - every darwin binary in the dist has a prebuilt counterpart, and
#     nothing else is prebuilt;
#   - each .unsigned.sha256 equals the dist's own build of that name (the
#     signing job built the same bytes, from the same source, Go and tag);
#   - each signed file matches its .sha256, and the Mach-O check
#     (machosigcheck, internal/agentdist/machosig) proves it is the dist's
#     own build plus an embedded signature: hardened runtime, not ad-hoc,
#     a CMS signature blob, the NoiXdev team, and code directory hashes
#     over exactly those bytes. It does not verify the CMS signature
#     itself; Gatekeeper and the notary service do that.
#
# The macOS package (backlog 3.137c) may ride along:
#
#   pulsix-agent-darwin-universal.pkg          the signed, notarized package
#   pulsix-agent-darwin-universal.pkg.sha256   "<hash>  <name>" of it
#
# With --installers <dir> and --pkg-checker <pkgcheck>, it is copied into
# <dir> only when it matches its .sha256 and pkgcheck
# (internal/agentdist/pkgcheck) proves its scripts carry exactly the darwin
# agents that end up in the dist, and that it is signed with a Developer ID
# Installer certificate of the NoiXdev team. An unsigned package (a dry
# run without credentials) is never embedded: no unsigned installer
# reaches end users. With --require-signed and --installers the package
# is required, unless --pkg-optional says the release's signing run
# skipped it (macos-build-pkg.sh --skip-without-installer-identity,
# backlog 3.141): then its absence is a notice, while a package that is
# there is checked exactly as before. A package without --installers is
# an error. With --pkg-valid-now (a fresh release, not a backfill) the
# signing certificate must also be valid now.
#
# A prebuilt file identical to the dist's build is what a dry run without
# signing credentials hands over; it changes nothing and is accepted
# unless --require-signed (a live release) is given. No prebuilt
# directory is a no-op for a local or CI image build, and an error with
# --require-signed.
#
# Usage: scripts/agent-prebuilt.sh [--require-signed] --checker <machosigcheck>
#          [--pkg-checker <pkgcheck> --installers <dir> [--pkg-valid-now] [--pkg-optional]]
#          --tag <tag> <prebuilt-dir> <dist-dir>
# POSIX sh: this runs in the manager image's build stage (busybox ash).
set -eu

# The Apple team of the NoiXdev Developer ID certificate. A signature by
# any other team, however valid, is refused.
team="5V8ZCK434F"

usage() {
	echo "usage: agent-prebuilt.sh [--require-signed] --checker <machosigcheck> [--pkg-checker <pkgcheck> --installers <dir> [--pkg-valid-now] [--pkg-optional]] --tag <tag> <prebuilt-dir> <dist-dir>" >&2
	exit 2
}

die() {
	echo "agent-prebuilt: $*" >&2
	exit 1
}

require_signed=""
checker=""
pkg_checker=""
installers=""
pkg_valid_now=""
pkg_optional=""
tag=""
while [ "$#" -gt 0 ]; do
	case "$1" in
	--require-signed) require_signed=1 ;;
	--checker)
		[ "$#" -ge 2 ] || usage
		checker="$2"
		shift
		;;
	--tag)
		[ "$#" -ge 2 ] || usage
		tag="$2"
		shift
		;;
	--pkg-checker)
		[ "$#" -ge 2 ] || usage
		pkg_checker="$2"
		shift
		;;
	--installers)
		[ "$#" -ge 2 ] || usage
		installers="$2"
		shift
		;;
	--pkg-valid-now) pkg_valid_now=1 ;;
	--pkg-optional) pkg_optional=1 ;;
	-*) usage ;;
	*) break ;;
	esac
	shift
done
[ "$#" -eq 2 ] && [ -n "$checker" ] && [ -n "$tag" ] || usage
# Both or neither: a package is only ever embedded after its check.
[ -z "$pkg_checker" ] && [ -z "$installers" ] || { [ -n "$pkg_checker" ] && [ -n "$installers" ]; } || usage
[ -z "$pkg_valid_now" ] || [ -n "$pkg_checker" ] || usage
[ -z "$pkg_optional" ] || [ -n "$pkg_checker" ] || usage
prebuilt="$1"
dist="$2"
pkg="pulsix-agent-darwin-universal.pkg"

if [ ! -e "$prebuilt" ]; then
	[ -z "$require_signed" ] || die "no $prebuilt, but signed macOS agents are required"
	echo "agent-prebuilt: no $prebuilt, keeping the binaries built here"
	exit 0
fi
[ -d "$prebuilt" ] || die "$prebuilt is not a directory"
[ -d "$dist" ] || die "dist directory '$dist' does not exist"

if command -v sha256sum > /dev/null 2>&1; then
	sha256="sha256sum"
elif command -v shasum > /dev/null 2>&1; then
	sha256="shasum -a 256"
else
	die "neither sha256sum nor shasum is available"
fi

hash_of() {
	$sha256 "$1" | cut -d ' ' -f1
}
recorded() { # the hash a checksum file names
	cut -d ' ' -f1 "$1" | head -n 1
}

[ -f "$prebuilt/release-tag" ] || die "$prebuilt has no release-tag"
built_for="$(head -n 1 "$prebuilt/release-tag")"
[ "$built_for" = "$tag" ] ||
	die "the signed macOS agents were built for $built_for, this build is $tag (the signing run predicted another release tag)"

# Validate every file first. Names are letters and digits only, so the
# list splits safely below.
names=""
for path in "$prebuilt"/*; do
	[ -e "$path" ] || continue
	name="${path##*/}"
	[ "$name" != release-tag ] || continue
	case "$name" in "$pkg" | "$pkg.sha256") continue ;; esac
	if ! printf '%s\n' "$name" | grep -Eq '^pulsix-agent-darwin-[a-z0-9]+((\.unsigned)?\.sha256)?$'; then
		die "unexpected file in $prebuilt: $name"
	fi
	case "$name" in
	*.unsigned.sha256) [ -f "$prebuilt/${name%.unsigned.sha256}" ] || die "$name has no binary next to it" ;;
	*.sha256) [ -f "$prebuilt/${name%.sha256}" ] || die "$name has no binary next to it" ;;
	*)
		[ -f "$path.sha256" ] || die "$name has no .sha256 next to it"
		[ -f "$path.unsigned.sha256" ] || die "$name has no .unsigned.sha256 next to it"
		[ "$(recorded "$path.sha256")" = "$(hash_of "$path")" ] ||
			die "$name does not match its .sha256"
		[ -f "$dist/$name" ] || die "$name has no counterpart in $dist"
		[ "$(recorded "$path.unsigned.sha256")" = "$(hash_of "$dist/$name")" ] ||
			die "$name was signed from another build than the one in $dist (another Go version or source?)"
		names="$names $name"
		;;
	esac
done
[ -n "$names" ] || die "no agent binaries in $prebuilt"

# Complete: a darwin binary left out would ship unsigned next to signed ones.
for path in "$dist"/pulsix-agent-darwin-*; do
	[ -e "$path" ] || continue
	name="${path##*/}"
	case "$name" in *.sha256) continue ;; esac
	[ -f "$prebuilt/$name" ] || die "$name has no signed copy in $prebuilt"
done

for name in $names; do
	if cmp -s "$prebuilt/$name" "$dist/$name"; then
		[ -z "$require_signed" ] || die "$name is not signed"
		echo "agent-prebuilt: $name is unsigned (no signing credentials), keeping it"
		continue
	fi
	"$checker" -team "$team" "$prebuilt/$name" "$dist/$name" ||
		die "$name is not this build plus a valid signature"
done

# The package, checked against the agents about to be embedded (the
# signed prebuilt files, complete by the check above) before anything is
# replaced.
embed_pkg=""
if [ -e "$prebuilt/$pkg" ] || [ -e "$prebuilt/$pkg.sha256" ]; then
	[ -n "$installers" ] || die "$prebuilt carries $pkg, but no --installers directory was given"
	[ -f "$prebuilt/$pkg" ] || die "$pkg.sha256 has no package next to it"
	[ -f "$prebuilt/$pkg.sha256" ] || die "$pkg has no .sha256 next to it"
	[ "$(recorded "$prebuilt/$pkg.sha256")" = "$(hash_of "$prebuilt/$pkg")" ] ||
		die "$pkg does not match its .sha256"
	agents=""
	for name in $names; do
		agents="$agents $prebuilt/$name"
	done
	pkg_status=0
	# shellcheck disable=SC2086 # the flags are empty or one word; names have no spaces
	"$pkg_checker" -team "$team" ${require_signed:+-require-signed} ${pkg_valid_now:+-valid-now} "$prebuilt/$pkg" $agents || pkg_status=$?
	case "$pkg_status" in
	0) embed_pkg=1 ;;
	3) echo "agent-prebuilt: $pkg is not signed (no signing credentials); not embedding it" ;;
	*) die "$pkg is not the signed package of these agents" ;;
	esac
elif [ -n "$installers" ] && [ -n "$require_signed" ]; then
	[ -n "$pkg_optional" ] || die "no $pkg in $prebuilt, but a signed package is required"
	echo "agent-prebuilt: no $pkg in $prebuilt; the signing run skipped it, so this release ships without the macOS package"
fi

for name in $names; do
	cmp -s "$prebuilt/$name" "$dist/$name" && continue
	cp "$prebuilt/$name" "$dist/$name"
	chmod 0755 "$dist/$name"
	(cd "$dist" && $sha256 "$name" > "$name.sha256")
	echo "agent-prebuilt: embedded the signed $name"
done

if [ -n "$embed_pkg" ]; then
	mkdir -p "$installers"
	cp "$prebuilt/$pkg" "$installers/$pkg"
	chmod 0644 "$installers/$pkg"
	(cd "$installers" && $sha256 "$pkg" > "$pkg.sha256")
	echo "agent-prebuilt: embedded the signed $pkg"
fi

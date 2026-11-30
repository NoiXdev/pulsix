#!/bin/sh
# agent-prebuilt.sh — swap prebuilt (signed) agent binaries into a dist.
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
# A prebuilt directory holds, per binary:
#
#   pulsix-agent-<os>-<arch>                  the signed binary
#   pulsix-agent-<os>-<arch>.sha256           "<hash>  <name>" of it
#   pulsix-agent-<os>-<arch>.unsigned.sha256  "<hash>  <name>" of the
#                                             binary it was signed from
#
# A binary is swapped in only when that unsigned checksum equals the
# checksum of the dist's own build of the same name: the signed file is
# then a signature over exactly the bytes this build produced, from the
# same source, Go and version. Everything is checked before anything is
# replaced. Without signing credentials the "signed" binary is the build
# itself, and the swap changes nothing.
#
# No prebuilt directory is not an error: a local or CI image build has
# none and keeps the binaries agent-binaries.sh built.
#
# Usage: scripts/agent-prebuilt.sh <prebuilt-dir> <dist-dir>
# POSIX sh: this runs in the manager image's build stage (busybox ash).
set -eu

if [ "$#" -ne 2 ]; then
	echo "usage: agent-prebuilt.sh <prebuilt-dir> <dist-dir>" >&2
	exit 2
fi
prebuilt="$1"
dist="$2"

die() {
	echo "agent-prebuilt: $*" >&2
	exit 1
}

if [ ! -e "$prebuilt" ]; then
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

# Validate every file first. Names are letters and digits only, so the
# list splits safely below.
names=""
for path in "$prebuilt"/*; do
	[ -e "$path" ] || continue
	name="${path##*/}"
	if ! printf '%s\n' "$name" | grep -Eq '^pulsix-agent-[a-z0-9]+-[a-z0-9]+((\.unsigned)?\.sha256)?$'; then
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
			die "$name was signed from another build than the one in $dist"
		names="$names $name"
		;;
	esac
done
[ -n "$names" ] || die "no agent binaries in $prebuilt"

for name in $names; do
	cp "$prebuilt/$name" "$dist/$name"
	chmod 0755 "$dist/$name"
	(cd "$dist" && $sha256 "$name" > "$name.sha256")
	echo "agent-prebuilt: embedded the prebuilt $name"
done

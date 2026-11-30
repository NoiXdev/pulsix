#!/bin/sh
# macos-sign-agents.sh — sign and notarize the macOS agent binaries.
#
# Gatekeeper blocks a downloaded binary that is not signed with a
# Developer ID and notarized by Apple (backlog 3.48). This signs every
# pulsix-agent-darwin-<arch> in an agent dist directory (the layout
# agent-binaries.sh writes) in place, submits them to Apple's notary
# service and, once it accepted them, rewrites each .sha256 from the
# signed bytes. Every other file in the directory is left alone.
#
# It runs on a macOS runner after the release workflow imported the
# NoiXdev certificate into the keychain, the way macSCP's release does:
#
#   codesign --force --options runtime --timestamp --sign <identity>
#     hardened runtime and a secure timestamp, both required by
#     notarization; no entitlements, the agent needs none.
#   xcrun notarytool submit --wait --timeout 45m, with the App Store
#     Connect API key: all darwin binaries in one zip, one submission per
#     run; on failure the submission's notary log is printed.
#
# A bare binary cannot carry a stapled ticket: Gatekeeper fetches it from
# Apple on first launch. Notarization does not change the bytes, so the
# signed file is final. A signature with a timestamp is not reproducible:
# signing the same binary twice gives two different files.
#
# Usage: scripts/macos-sign-agents.sh [--dry-run | --skip-without-credentials] <dist-dir>
#
#   (no flag)                   credentials required; a missing one fails
#                               before anything is touched, so a release
#                               never ships unsigned binaries silently.
#   --dry-run                   validate the directory, sign nothing.
#   --skip-without-credentials  sign when every credential is set, skip
#                               with a notice when none is (forks, pull
#                               requests), fail when only some are.
#
# Environment:
#   APPLE_API_KEY        path to the App Store Connect API key (.p8)
#   APPLE_API_KEY_ID     its key ID
#   APPLE_API_ISSUER     its issuer ID
#   MACOS_SIGN_IDENTITY  optional; otherwise the one "Developer ID
#                        Application" identity in the keychain, by hash
#
# POSIX sh, like the other release scripts: the runner's bash is 3.2.
set -eu

usage() {
	echo "usage: macos-sign-agents.sh [--dry-run | --skip-without-credentials] <dist-dir>" >&2
	exit 2
}

die() {
	echo "macos-sign-agents: $*" >&2
	exit 1
}

mode=require
case "${1:-}" in
--dry-run)
	mode=dry
	shift
	;;
--skip-without-credentials)
	mode=auto
	shift
	;;
-*) usage ;;
esac
[ "$#" -eq 1 ] || usage
dist="$1"
[ -d "$dist" ] || die "dist directory '$dist' does not exist"

if command -v sha256sum > /dev/null 2>&1; then
	sha256="sha256sum"
elif command -v shasum > /dev/null 2>&1; then
	sha256="shasum -a 256"
else
	die "neither sha256sum nor shasum is available"
fi

# The darwin binaries, each checked against its own checksum first: a
# signature must never bless a file that is not the one that was built.
# Names are letters and digits only, so the list splits safely below.
names=""
for path in "$dist"/pulsix-agent-darwin-*; do
	[ -e "$path" ] || continue
	name="${path##*/}"
	case "$name" in
	*.sha256)
		[ -f "${path%.sha256}" ] || die "$name has no binary next to it"
		continue
		;;
	esac
	if ! printf '%s\n' "$name" | grep -Eq '^pulsix-agent-darwin-[a-z0-9]+$'; then
		die "unexpected file in $dist: $name"
	fi
	[ -f "$path.sha256" ] || die "$name has no .sha256 next to it"
	want="$(cut -d ' ' -f1 "$path.sha256" | head -n 1)"
	have="$($sha256 "$path" | cut -d ' ' -f1)"
	[ "$want" = "$have" ] || die "$name does not match its .sha256; refusing to sign it"
	names="$names $name"
done
[ -n "$names" ] || die "no darwin agent binaries in $dist (run scripts/agent-binaries.sh first)"

if [ "$mode" = dry ]; then
	echo "macos-sign-agents: dry run, would sign and notarize:$names"
	exit 0
fi

present=""
missing=""
for var in APPLE_API_KEY APPLE_API_KEY_ID APPLE_API_ISSUER; do
	eval "value=\${$var:-}"
	if [ -n "$value" ]; then
		present="$present $var"
	else
		missing="$missing $var"
	fi
done
if [ "$mode" = auto ] && [ -z "$present" ]; then
	echo "macos-sign-agents: no signing credentials, skipping:$names (unsigned)"
	exit 0
fi
[ -z "$missing" ] || die "missing credentials:$missing"
[ -f "$APPLE_API_KEY" ] || die "APPLE_API_KEY does not name a file"

# By hash, not by name: the name carries a person's name, and a hash
# cannot match a second identity with a similar name.
identity="${MACOS_SIGN_IDENTITY:-}"
if [ -z "$identity" ]; then
	found="$(security find-identity -v -p codesigning | grep -F '"Developer ID Application:' || true)"
	count="$(printf '%s' "$found" | grep -c . || true)"
	[ "$count" -eq 1 ] || die "expected one Developer ID Application identity in the keychain, found $count"
	identity="$(printf '%s\n' "$found" | awk '{ print $2 }')"
fi

for name in $names; do
	file="$dist/$name"
	codesign --force --options runtime --timestamp --sign "$identity" "$file" ||
		die "cannot sign $name"
	codesign --verify --strict "$file" || die "the signature of $name does not verify"
	# -dvv, not -dv: codesign prints the Authority lines only at level 2.
	info="$(codesign -dvv "$file" 2>&1)" || die "cannot read the signature of $name"
	if ! printf '%s\n' "$info" | grep -q '^Authority=Developer ID Application:'; then
		die "$name is not signed with a Developer ID Application identity"
	fi
	if ! printf '%s\n' "$info" | grep -Eq '^CodeDirectory .*flags=0x[0-9a-f]+\([^)]*runtime'; then
		die "$name is signed without the hardened runtime"
	fi
	echo "macos-sign-agents: signed $name"
done

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/agents"
for name in $names; do
	cp "$dist/$name" "$tmp/agents/$name"
done
ditto -c -k "$tmp/agents" "$tmp/agents.zip" || die "cannot zip the binaries for notarization"

# --wait can take minutes without output; that is Apple's queue, not a
# hang. --timeout gives up well before the release job's own timeout
# (60 minutes), so a stuck queue still ends here, with the submission id
# and its log, instead of in a cancelled job. The exit status alone is
# not trusted: the JSON must say Accepted.
echo "macos-sign-agents: notarizing:$names"
result=0
xcrun notarytool submit "$tmp/agents.zip" \
	--key "$APPLE_API_KEY" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER" \
	--wait --timeout 45m --output-format json > "$tmp/notary.json" 2>&1 || result=$?
if ! grep -Eq '"status"[[:space:]]*:[[:space:]]*"Accepted"' "$tmp/notary.json"; then
	cat "$tmp/notary.json" >&2
	id="$(sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([0-9A-Za-z-]*\)".*/\1/p' "$tmp/notary.json" | head -n 1)"
	if [ -n "$id" ]; then
		echo "macos-sign-agents: notary log of submission $id:" >&2
		xcrun notarytool log "$id" \
			--key "$APPLE_API_KEY" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER" >&2 ||
			echo "macos-sign-agents: the notary log is not available yet" >&2
	fi
	die "notarization was not accepted (exit $result)"
fi

# Only now: until here each checksum still names the unsigned bytes, so a
# run that failed half-way leaves files every consumer rejects.
for name in $names; do
	(cd "$dist" && $sha256 "$name" > "$name.sha256")
done
echo "macos-sign-agents: signed and notarized:$names"

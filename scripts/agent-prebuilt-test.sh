#!/usr/bin/env bash
# agent-prebuilt-test.sh — proves scripts/agent-prebuilt.sh swaps prebuilt
# (signed) agent binaries into a dist only when each one was signed from
# exactly the binary that dist holds: its recorded unsigned checksum must
# match the dist's own build, and its own checksum must match its bytes.
# Anything off fails before a single file is replaced, and a dist without
# a prebuilt directory is left alone.
#
# Usage: scripts/agent-prebuilt-test.sh

set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/agent-prebuilt.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

if command -v sha256sum > /dev/null 2>&1; then
	sha256_of() { sha256sum "$1" | cut -d ' ' -f1; }
else
	sha256_of() { shasum -a 256 "$1" | cut -d ' ' -f1; }
fi

fail=0
bad() {
	echo "agent-prebuilt-test: $case_name: $*" >&2
	fail=1
}

setup() {
	rm -rf "$work/dist" "$work/prebuilt"
	mkdir "$work/dist"
}

dist_pair() { # <name> <bytes>: the dist's own build
	printf '%s' "$2" > "$work/dist/$1"
	(cd "$work/dist" && printf '%s  %s\n' "$(sha256_of "$1")" "$1" > "$1.sha256")
}

# prebuilt <name> <signed-bytes> <unsigned-bytes>: a signed binary, its
# checksum, and the checksum of the binary it was signed from.
prebuilt() {
	mkdir -p "$work/prebuilt"
	printf '%s' "$2" > "$work/prebuilt/$1"
	(cd "$work/prebuilt" && printf '%s  %s\n' "$(sha256_of "$1")" "$1" > "$1.sha256")
	printf '%s' "$3" > "$work/unsigned"
	printf '%s  %s\n' "$(sha256_of "$work/unsigned")" "$1" > "$work/prebuilt/$1.unsigned.sha256"
}

snapshot() {
	for f in "$work/dist"/*; do
		echo "== ${f##*/}"
		cat "$f"
	done
}

run_script() {
	status=0
	out="$("$script" "$work/prebuilt" "$work/dist" 2>&1)" || status=$?
}

want_fail() {
	[ "$status" -ne 126 ] && [ "$status" -ne 127 ] || bad "script did not run: $out"
	[ "$status" -ne 0 ] || bad "expected a non-zero exit, got 0: $out"
}
want_ok() {
	[ "$status" -eq 0 ] || bad "expected exit 0, got $status: $out"
}
want_untouched() {
	[ "$(snapshot)" = "$before" ] || bad "the dist changed"
}

arm=pulsix-agent-darwin-arm64
intel=pulsix-agent-darwin-amd64
linux=pulsix-agent-linux-amd64

case_name=apply
setup
dist_pair "$arm" "arm build"
dist_pair "$linux" "linux build"
prebuilt "$arm" "arm build+signature" "arm build"
linux_before="$(cat "$work/dist/$linux" "$work/dist/$linux.sha256")"
run_script
want_ok
[ "$(cat "$work/dist/$arm")" = "arm build+signature" ] || bad "did not embed the signed binary"
[ "$(cat "$work/dist/$arm.sha256")" = "$(sha256_of "$work/dist/$arm")  $arm" ] ||
	bad "the checksum is not the signed binary's: $(cat "$work/dist/$arm.sha256")"
[ "$(cat "$work/dist/$linux" "$work/dist/$linux.sha256")" = "$linux_before" ] || bad "touched the linux binary"
[ "$(find "$work/dist" -name '*.unsigned.sha256' | wc -l)" -eq 0 ] || bad "left an unsigned checksum in the dist"

case_name=no_prebuilt_dir
setup
dist_pair "$arm" "arm build"
before="$(snapshot)"
run_script
want_ok
want_untouched

case_name=unsigned_skip_mode
# Without signing credentials the prebuilt binary is the build itself.
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build" "arm build"
before="$(snapshot)"
run_script
want_ok
want_untouched

case_name=signed_from_another_build
setup
dist_pair "$arm" "arm build v2"
prebuilt "$arm" "arm build v1+signature" "arm build v1"
before="$(snapshot)"
run_script
want_fail
want_untouched
case "$out" in *"$arm"*) ;; *) bad "message does not name $arm: $out" ;; esac

case_name=signed_checksum_mismatch
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
printf 'tampered' > "$work/prebuilt/$arm"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=missing_unsigned_checksum
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
rm "$work/prebuilt/$arm.unsigned.sha256"
before="$(snapshot)"
run_script
want_fail
want_untouched
case "$out" in *".unsigned.sha256 next to it"*) ;; *) bad "message does not name the missing file: $out" ;; esac

case_name=missing_checksum
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
rm "$work/prebuilt/$arm.sha256"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=not_in_dist
setup
dist_pair "$linux" "linux build"
prebuilt "$arm" "arm build+signature" "arm build"
before="$(snapshot)"
run_script
want_fail
want_untouched
case "$out" in *"no counterpart"*) ;; *) bad "message does not say the dist lacks it: $out" ;; esac

case_name=empty_prebuilt_dir
setup
dist_pair "$arm" "arm build"
mkdir "$work/prebuilt"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=foreign_file
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
echo hi > "$work/prebuilt/notes.txt"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=all_or_nothing
# The second binary is bad: the first must not have been swapped in.
setup
dist_pair "$arm" "arm build"
dist_pair "$intel" "intel build"
prebuilt "$arm" "arm build+signature" "arm build"
prebuilt "$intel" "intel build+signature" "another intel build"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=two_binaries
setup
dist_pair "$arm" "arm build"
dist_pair "$intel" "intel build"
prebuilt "$arm" "arm build+signature" "arm build"
prebuilt "$intel" "intel build+signature" "intel build"
run_script
want_ok
[ "$(cat "$work/dist/$arm")" = "arm build+signature" ] || bad "did not embed $arm"
[ "$(cat "$work/dist/$intel")" = "intel build+signature" ] || bad "did not embed $intel"

case_name=usage
status=0
out="$("$script" 2>&1)" || status=$?
[ "$status" -eq 2 ] || bad "expected exit 2 without arguments, got $status: $out"

if [ "$fail" -ne 0 ]; then
	exit 1
fi
echo "agent-prebuilt-test: all cases ok"

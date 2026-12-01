#!/usr/bin/env bash
# macos-build-pkg-test.sh — proves scripts/macos-build-pkg.sh builds the
# macOS package the way a release relies on: it packages exactly the
# checked agents, signs the app with the Application identity and the
# package with the Installer identity, notarizes, staples and verifies
# before anything is written, and a live run without credentials fails
# before anything is built. A dry run builds nothing; an unsigned or
# ad hoc build calls no notary and signs nothing for real. With
# --skip-without-installer-identity a keychain without the Installer
# identity builds and writes nothing and warns (backlog 3.141); without
# the flag it still fails.
#
# It runs against fakes of swiftc, lipo, codesign, security, xattr,
# pkgbuild, plutil, productbuild, xcrun and pkgutil on PATH, so it needs
# neither a Mac nor credentials. The fake pkgbuild records the root and
# scripts it was given; the fake productbuild writes a "package" naming
# the component and whether it was signed.
#
# On a Mac with the real tools it also builds a real ad hoc package from
# two stand-in agents and looks inside it (skipped elsewhere).
#
# Usage: scripts/macos-build-pkg-test.sh

set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/macos-build-pkg.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
real_path="$PATH"

mkdir "$work/bin"

cat > "$work/bin/swiftc" <<'FAKE'
#!/bin/sh
set -eu
echo "swiftc $*" >> "$FAKE_LOG"
# swiftc -O -target <t> -o <out> <src>
[ "$1 $2 $4" = "-O -target -o" ] || exit 2
echo "app for $3" > "$5"
FAKE

cat > "$work/bin/lipo" <<'FAKE'
#!/bin/sh
set -eu
echo "lipo $*" >> "$FAKE_LOG"
[ "$1 $2" = "-create -output" ] || exit 2
cat "$4" "$5" > "$3"
FAKE

cat > "$work/bin/codesign" <<'FAKE'
#!/bin/sh
set -eu
echo "codesign $*" >> "$FAKE_LOG"
case "$1" in
--force)
	if [ "$2" = "--sign" ]; then
		[ "$3" = "-" ] || exit 2
		echo "adhoc" > "$4/Contents/signed-by"
	else
		[ "$2 $3 $4 $5" = "--options runtime --timestamp --sign" ] || exit 2
		echo "$6" > "$7/Contents/signed-by"
	fi
	;;
--verify) [ -f "$4/Contents/signed-by" ] ;;
-dvv)
	{
		if [ -n "${FAKE_NO_RUNTIME:-}" ]; then
			echo "CodeDirectory v=20400 size=100 flags=0x0(none) hashes=1+2 location=embedded"
		else
			echo "CodeDirectory v=20500 size=100 flags=0x10000(runtime) hashes=1+2 location=embedded"
		fi
		echo "Authority=Developer ID Application: Example Org (TEAMID1234)"
	} >&2
	;;
*) exit 2 ;;
esac
FAKE

cat > "$work/bin/security" <<'FAKE'
#!/bin/sh
set -eu
echo "security $*" >> "$FAKE_LOG"
case "$*" in
"find-identity -v -p codesigning") printf '%s' "${FAKE_IDENTITIES:-}" | grep -F 'Application' || true ;;
"find-identity -v") printf '%s' "${FAKE_IDENTITIES:-}" ;;
*) exit 2 ;;
esac
echo "     N valid identities found"
FAKE

cat > "$work/bin/xattr" <<'FAKE'
#!/bin/sh
echo "xattr $*" >> "$FAKE_LOG"
FAKE

cat > "$work/bin/plutil" <<'FAKE'
#!/bin/sh
set -eu
echo "plutil $*" >> "$FAKE_LOG"
[ "$1 $2 $3 $4" = "-replace 0.BundleIsRelocatable -bool false" ] || exit 2
echo "relocatable=false" >> "$5"
FAKE

cat > "$work/bin/pkgbuild" <<'FAKE'
#!/bin/sh
set -eu
echo "pkgbuild $*" >> "$FAKE_LOG"
if [ "$1" = "--analyze" ]; then
	echo "relocatable=true" > "$4"
	exit 0
fi
root="" scripts="" plist="" out=""
while [ "$#" -gt 1 ]; do
	case "$1" in
	--root) root="$2"; shift ;;
	--scripts) scripts="$2"; shift ;;
	--component-plist) plist="$2"; shift ;;
	esac
	shift
done
out="$1"
{
	echo "component-plist: $(tail -n 1 "$plist")"
	(cd "$root" && find . -type f | sort | while read -r f; do echo "root $f: $(cat "$f")"; done)
	(cd "$scripts" && for f in *; do echo "== scripts/$f"; cat "$f"; echo; done)
} > "$out"
FAKE

cat > "$work/bin/productbuild" <<'FAKE'
#!/bin/sh
set -eu
echo "productbuild $*" >> "$FAKE_LOG"
dist="" pkgs="" sign=""
while [ "$#" -gt 1 ]; do
	case "$1" in
	--distribution) dist="$2"; shift ;;
	--package-path) pkgs="$2"; shift ;;
	--sign) sign="$2"; shift ;;
	esac
	shift
done
{
	echo "signed-by: $sign"
	cat "$dist"
	cat "$pkgs"/*
} > "$1"
FAKE

cat > "$work/bin/xcrun" <<'FAKE'
#!/bin/sh
set -eu
echo "xcrun $*" >> "$FAKE_LOG"
case "$1 $2" in
"notarytool submit")
	cp "$3" "$FAKE_SUBMITTED"
	status="${FAKE_NOTARY_STATUS:-Accepted}"
	printf '{"id":"0000-1111","message":"Processing complete","status":"%s"}\n' "$status"
	[ "$status" = Accepted ]
	;;
"notarytool log") echo "fake notary log for $3" ;;
"stapler staple") echo "stapled" >> "$3" ;;
"stapler validate") tail -n 1 "$3" | grep -q '^stapled$' ;;
*) exit 2 ;;
esac
FAKE

cat > "$work/bin/pkgutil" <<'FAKE'
#!/bin/sh
set -eu
echo "pkgutil $*" >> "$FAKE_LOG"
[ "$1" = "--check-signature" ] || exit 2
signer="$(head -n 1 "$2" | sed 's/^signed-by: //')"
[ -n "$signer" ] || { echo "Status: no signature"; exit 1; }
echo "Status: signed by a developer certificate issued by Apple for distribution"
echo "   1. $signer"
FAKE

chmod +x "$work/bin/"*

export FAKE_LOG="$work/tools.log"
export FAKE_SUBMITTED="$work/submitted.pkg"

identities='  1) 0123456789ABCDEF0123456789ABCDEF01234567 "Developer ID Application: Example Org (TEAMID1234)"
  2) 89ABCDEF0123456789ABCDEF0123456789ABCDEF "Developer ID Installer: Example Org (TEAMID1234)"
'

if command -v sha256sum > /dev/null 2>&1; then
	sha256_of() { sha256sum "$1" | cut -d ' ' -f1; }
else
	sha256_of() { shasum -a 256 "$1" | cut -d ' ' -f1; }
fi

fail=0
bad() {
	echo "macos-build-pkg-test: $case_name: $*" >&2
	fail=1
}

arm=pulsix-agent-darwin-arm64
intel=pulsix-agent-darwin-amd64
pkg=pulsix-agent-darwin-universal.pkg

agent() { # <name> <bytes>
	printf '%s' "$2" > "$work/agents/$1"
	(cd "$work/agents" && printf '%s  %s\n' "$(sha256_of "$1")" "$1" > "$1.sha256")
}

setup() {
	export PATH="$work/bin:$real_path"
	rm -rf "$work/agents" "$work/out" "$FAKE_LOG" "$FAKE_SUBMITTED" "$work/key.p8"
	mkdir "$work/agents"
	: > "$FAKE_LOG"
	echo "fake key" > "$work/key.p8"
	export APPLE_API_KEY="$work/key.p8" APPLE_API_KEY_ID=KEYID APPLE_API_ISSUER=ISSUER
	export FAKE_IDENTITIES="$identities"
	unset MACOS_SIGN_IDENTITY MACOS_INSTALLER_IDENTITY FAKE_NO_RUNTIME FAKE_NOTARY_STATUS
	agent "$arm" "signed arm agent"
	agent "$intel" "signed intel agent"
}

run_script() { # [args...] — the tag and both directories are added
	status=0
	out="$("$script" "$@" "$work/agents" "$work/out" 2>&1)" || status=$?
}

want_fail() {
	[ "$status" -ne 126 ] && [ "$status" -ne 127 ] || bad "script did not run: $out"
	[ "$status" -ne 0 ] || bad "expected a non-zero exit, got 0: $out"
}
want_ok() {
	[ "$status" -eq 0 ] || bad "expected exit 0, got $status: $out"
}
want_no_package() {
	[ ! -e "$work/out/$pkg" ] || bad "a package was written"
}
want_no_tool() { # <regex of tool names>
	if grep -Eq "^($1) " "$FAKE_LOG"; then
		bad "called a tool it must not: $(cat "$FAKE_LOG")"
	fi
}
want_package() {
	[ -f "$work/out/$pkg" ] || { bad "no package: $out"; return; }
	[ "$(cat "$work/out/$pkg.sha256")" = "$(sha256_of "$work/out/$pkg")  $pkg" ] ||
		bad "$pkg.sha256 does not match the package"
	# The scripts carry both agents byte for byte, the daemon's plist and
	# both install scripts; the root carries the app.
	grep -Fxq "== scripts/$arm" "$work/out/$pkg" || bad "no arm64 agent in the scripts"
	grep -Fxq "signed arm agent" "$work/out/$pkg" || bad "the arm64 agent is not the one checked"
	grep -Fxq "signed intel agent" "$work/out/$pkg" || bad "the amd64 agent is not the one checked"
	grep -Fxq "== scripts/dev.noix.pulsix-agent.plist" "$work/out/$pkg" || bad "no launchd plist"
	grep -Fq "<string>--pairing</string>" "$work/out/$pkg" || bad "the daemon does not await pairing"
	grep -Fxq "== scripts/postinstall" "$work/out/$pkg" || bad "no postinstall"
	grep -Fxq "== scripts/preinstall" "$work/out/$pkg" || bad "no preinstall"
	grep -Fxq "== scripts/pathcheck.sh" "$work/out/$pkg" || bad "no path check for postinstall"
	grep -Fq "<string>/Library/PulsixAgent/pulsix-agent</string>" "$work/out/$pkg" || bad "the daemon does not start the root-only binary"
	grep -Fq "root ./Applications/Pulsix Agent.app/Contents/MacOS/pulsix-agent-connect: app for arm64-apple-macos12" "$work/out/$pkg" ||
		bad "the app is not in /Applications or not universal"
	grep -Fq "app for x86_64-apple-macos12" "$work/out/$pkg" || bad "the app lacks x86_64"
	grep -Fxq "component-plist: relocatable=false" "$work/out/$pkg" || bad "the app is relocatable"
}

case_name=sign_ok
setup
run_script --tag v1.2.3-rc.1
want_ok
want_package
grep -Fq "root ./Applications/Pulsix Agent.app/Contents/signed-by: 0123456789ABCDEF0123456789ABCDEF01234567" "$work/out/$pkg" ||
	bad "the app was not signed with the Application identity's hash"
grep -Fq "root ./Applications/Pulsix Agent.app/Contents/Info.plist" "$work/out/$pkg" || bad "no Info.plist"
grep -Fq "<string>1.2.3</string>" "$work/out/$pkg" || bad "the app's version is not 1.2.3"
grep -Fq 'version="1.2.3-rc.1"' "$work/out/$pkg" || bad "the distribution's version is not 1.2.3-rc.1"
head -n 1 "$work/out/$pkg" | grep -Fxq "signed-by: Developer ID Installer: Example Org (TEAMID1234)" ||
	bad "the package was not signed with the Installer identity"
grep -Eq '^productbuild .* --sign Developer ID Installer: Example Org \(TEAMID1234\) --timestamp ' "$FAKE_LOG" ||
	bad "productbuild without --timestamp: $(cat "$FAKE_LOG")"
grep -Eq "^xcrun notarytool submit .* --key $work/key.p8 --key-id KEYID --issuer ISSUER --wait --timeout 45m --output-format json\$" "$FAKE_LOG" ||
	bad "notarytool was not called with the API key and --wait"
grep -Fq "signed-by: Developer ID Installer" "$FAKE_SUBMITTED" || bad "submitted an unsigned package"
tail -n 1 "$work/out/$pkg" | grep -Fxq stapled || bad "the ticket was not stapled"
grep -q '^xcrun stapler validate' "$FAKE_LOG" || bad "the ticket was not validated"
grep -q '^pkgutil --check-signature' "$FAKE_LOG" || bad "the signature was not checked"
grep -Eq '^pkgbuild .* --identifier dev.noix.pulsix-agent --version 1.2.3-rc.1 --install-location / --ownership recommended ' "$FAKE_LOG" ||
	bad "pkgbuild arguments: $(grep '^pkgbuild' "$FAKE_LOG")"
# The order matters: signed before submitted, stapled before checked.
order="$(grep -Eo '^(codesign --force|productbuild|xcrun notarytool submit|xcrun stapler staple|pkgutil)' "$FAKE_LOG" | tr '\n' ',')"
[ "$order" = "codesign --force,productbuild,xcrun notarytool submit,xcrun stapler staple,pkgutil," ] || bad "order: $order"

case_name=explicit_identities
setup
export MACOS_SIGN_IDENTITY=APPHASH MACOS_INSTALLER_IDENTITY="Developer ID Installer: Explicit (TEAMID1234)"
export FAKE_IDENTITIES=""
run_script --tag v1.2.3
want_ok
grep -Fq "signed-by: APPHASH" "$work/out/$pkg" || bad "MACOS_SIGN_IDENTITY ignored"
head -n 1 "$work/out/$pkg" | grep -Fxq "signed-by: Developer ID Installer: Explicit (TEAMID1234)" || bad "MACOS_INSTALLER_IDENTITY ignored"
want_no_tool security

case_name=installer_identity_none
setup
export FAKE_IDENTITIES='  1) 0123456789ABCDEF0123456789ABCDEF01234567 "Developer ID Application: Example Org (TEAMID1234)"
'
run_script --tag v1.2.3
want_fail
want_no_package
printf '%s' "$out" | grep -q "one Developer ID Installer identity" || bad "wrong message: $out"
want_no_tool "swiftc|pkgbuild|productbuild|xcrun"
printf '%s' "$out" | grep -q "::warning" && bad "a hard failure warned instead: $out"

# The owner's decision of 2026-12-01: a release may ship without the
# package while the certificate lacks the Installer identity, but only
# when asked to, and only before anything is built.
case_name=installer_identity_skip
setup
export FAKE_IDENTITIES='  1) 0123456789ABCDEF0123456789ABCDEF01234567 "Developer ID Application: Example Org (TEAMID1234)"
'
run_script --skip-without-installer-identity --tag v1.2.3
want_ok
want_no_package
[ -z "$(ls -A "$work/out" 2> /dev/null)" ] || bad "wrote files: $(ls -A "$work/out")"
want_no_tool "swiftc|lipo|codesign|pkgbuild|productbuild|xcrun|pkgutil"
printf '%s\n' "$out" | grep -q '^::warning' || bad "no ::warning:: annotation: $out"
printf '%s' "$out" | grep -q "Developer ID Installer" || bad "the warning does not name the missing identity: $out"
printf '%s' "$out" | grep -q "MACOS_CERTIFICATE" || bad "the warning does not name the secret to fix: $out"

# Combined with the dry run's mode, the same.
case_name=installer_identity_skip_dry_mode
setup
export FAKE_IDENTITIES='  1) 0123456789ABCDEF0123456789ABCDEF01234567 "Developer ID Application: Example Org (TEAMID1234)"
'
run_script --skip-without-credentials --skip-without-installer-identity --tag v1.2.3
want_ok
want_no_package
want_no_tool "swiftc|codesign|pkgbuild|productbuild|xcrun"
printf '%s\n' "$out" | grep -q '^::warning' || bad "no ::warning:: annotation: $out"

# With the identity present the flag changes nothing.
case_name=installer_identity_skip_flag_with_identity
setup
run_script --skip-without-installer-identity --tag v1.2.3-rc.1
want_ok
want_package
head -n 1 "$work/out/$pkg" | grep -Fxq "signed-by: Developer ID Installer: Example Org (TEAMID1234)" ||
	bad "the package was not signed with the Installer identity"
grep -q '^xcrun stapler staple' "$FAKE_LOG" || bad "not notarized and stapled"
printf '%s' "$out" | grep -q "::warning" && bad "warned although the identity is there: $out"

# A named identity is never looked up, so never skipped.
case_name=installer_identity_skip_flag_explicit
setup
export MACOS_INSTALLER_IDENTITY="Developer ID Installer: Explicit (TEAMID1234)"
export FAKE_IDENTITIES='  1) 0123456789ABCDEF0123456789ABCDEF01234567 "Developer ID Application: Example Org (TEAMID1234)"
'
run_script --skip-without-installer-identity --tag v1.2.3
want_ok
want_package
head -n 1 "$work/out/$pkg" | grep -Fxq "signed-by: Developer ID Installer: Explicit (TEAMID1234)" || bad "MACOS_INSTALLER_IDENTITY ignored"

# Two identities are ambiguous, not missing: still a failure.
case_name=installer_identity_skip_two
setup
export FAKE_IDENTITIES="$identities"'  3) FEDCBA9876543210FEDCBA9876543210FEDCBA98 "Developer ID Installer: Other Org (TEAMID9999)"
'
run_script --skip-without-installer-identity --tag v1.2.3
want_fail
want_no_package
printf '%s' "$out" | grep -q "found 2" || bad "wrong message: $out"

# The flag never skips the Application identity.
case_name=installer_identity_skip_no_app_identity
setup
export FAKE_IDENTITIES=""
run_script --skip-without-installer-identity --tag v1.2.3
want_fail
want_no_package
printf '%s' "$out" | grep -q "one Developer ID Application identity" || bad "wrong message: $out"

case_name=missing_credentials
setup
unset APPLE_API_ISSUER
run_script --tag v1.2.3
want_fail
want_no_package
printf '%s' "$out" | grep -q "missing credentials: APPLE_API_ISSUER" || bad "wrong message: $out"
want_no_tool "swiftc|codesign|pkgbuild|productbuild|xcrun|security"

case_name=checksum_mismatch
setup
printf 'tampered' >> "$work/agents/$intel"
run_script --tag v1.2.3
want_fail
want_no_package
printf '%s' "$out" | grep -q "$intel does not match its .sha256" || bad "wrong message: $out"
[ ! -s "$FAKE_LOG" ] || bad "called a tool: $(cat "$FAKE_LOG")"

case_name=missing_arch
setup
rm "$work/agents/$arm" "$work/agents/$arm.sha256"
run_script --tag v1.2.3
want_fail
printf '%s' "$out" | grep -q "no $arm" || bad "wrong message: $out"

case_name=bad_tag
setup
run_script --tag "v1.2"
want_fail
printf '%s' "$out" | grep -q "is not vX.Y.Z" || bad "wrong message: $out"
run_script --tag 'local;rm'
want_fail

case_name=no_runtime
setup
export FAKE_NO_RUNTIME=1
run_script --tag v1.2.3
want_fail
want_no_package
printf '%s' "$out" | grep -q "without the hardened runtime" || bad "wrong message: $out"

case_name=notary_rejected
setup
export FAKE_NOTARY_STATUS=Invalid
run_script --tag v1.2.3
want_fail
want_no_package
grep -q '^xcrun notarytool log 0000-1111' "$FAKE_LOG" || bad "no notary log fetched"
want_no_tool "xcrun stapler"

case_name=dry_run
setup
run_script --dry-run --tag v1.2.3
want_ok
want_no_package
[ ! -s "$FAKE_LOG" ] || bad "a dry run called a tool: $(cat "$FAKE_LOG")"

case_name=skip_without_credentials
setup
unset APPLE_API_KEY APPLE_API_KEY_ID APPLE_API_ISSUER
run_script --skip-without-credentials --tag v1.2.3
want_ok
want_package
head -n 1 "$work/out/$pkg" | grep -Fxq "signed-by: " || bad "an unsigned build was signed"
grep -Fq "Contents/signed-by: adhoc" "$work/out/$pkg" || bad "the app was not signed ad hoc"
want_no_tool "xcrun|security|pkgutil"
printf '%s' "$out" | grep -q "unsigned" || bad "no notice: $out"

case_name=skip_with_partial_credentials
setup
unset APPLE_API_KEY_ID
run_script --skip-without-credentials --tag v1.2.3
want_fail
want_no_package

case_name=adhoc_local_tag
setup
run_script --adhoc --tag dev-local.1
want_ok
want_package
grep -Fq "<string>0.0.0</string>" "$work/out/$pkg" || bad "a local build's app version is not 0.0.0"
want_no_tool "xcrun|security"

case_name=usage
setup
status=0
out="$("$script" --tag v1.2.3 "$work/agents" 2>&1)" || status=$?
[ "$status" -eq 2 ] || bad "missing out dir: exit $status"
status=0
out="$("$script" "$work/agents" "$work/out" 2>&1)" || status=$?
[ "$status" -eq 2 ] || bad "missing tag: exit $status"

# A real ad hoc build on a Mac: the package must hold the app, both agents
# and the install scripts where Installer looks for them.
case_name=real_adhoc
if [ "$(uname -s)" = Darwin ] && PATH="$real_path" command -v swiftc > /dev/null 2>&1 &&
	PATH="$real_path" command -v pkgbuild > /dev/null 2>&1; then
	setup
	export PATH="$real_path"
	printf '#!/bin/sh\necho arm\n' > "$work/agents/$arm"
	printf '#!/bin/sh\necho intel\n' > "$work/agents/$intel"
	for a in "$arm" "$intel"; do (cd "$work/agents" && shasum -a 256 "$a" > "$a.sha256"); done
	run_script --adhoc --tag dev-test
	want_ok
	if [ -f "$work/out/$pkg" ]; then
		files="$(pkgutil --payload-files "$work/out/$pkg")"
		printf '%s\n' "$files" | grep -Fxq "./Applications/Pulsix Agent.app/Contents/MacOS/pulsix-agent-connect" || bad "no app: $files"
		pkgutil --expand "$work/out/$pkg" "$work/expanded"
		comp="$work/expanded/pulsix-agent-component.pkg"
		for f in "$arm" "$intel" preinstall postinstall pathcheck.sh dev.noix.pulsix-agent.plist; do
			[ -f "$comp/Scripts/$f" ] || bad "no $f in the scripts"
		done
		cmp -s "$comp/Scripts/$arm" "$work/agents/$arm" || bad "the packaged arm64 agent differs"
		grep -q 'relocatable="false"' "$comp/PackageInfo" || bad "the app is relocatable"
	fi
else
	echo "macos-build-pkg-test: real_adhoc skipped (needs macOS with swiftc and pkgbuild)"
fi

if [ "$fail" -ne 0 ]; then
	exit 1
fi
echo "macos-build-pkg-test: all cases passed"

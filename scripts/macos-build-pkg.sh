#!/bin/sh
# macos-build-pkg.sh — build the signed and notarized macOS package.
#
# The package (backlog 3.137c, plan
# docs/superpowers/plans/2026-11-30-agent-pairing-3.137c.md) installs the
# agent as a launchd daemon that waits to be paired, and the Pulsix Agent
# app that handles pulsix-agent:// links. It carries no token and no
# address, so it is the same file for every organization and is signed
# once per release. One package for both architectures: both signed agent
# binaries ride in its scripts, and postinstall installs the one for the
# machine, so the agent on disk is byte for byte the release asset.
#
# It runs on the release's macOS runner after macos-sign-agents.sh, with
# the same certificate in the keychain (Developer ID Application for the
# app, Developer ID Installer for the package) and the same API key:
#
#   swiftc + lipo     the app (deploy/agent/macos/helper), universal
#   xattr -cr         no extended attributes in the payload
#   codesign          the app: --options runtime --timestamp, no
#                     entitlements
#   pkgbuild          the component: the app in /Applications (not
#                     relocatable), the scripts with both agents and the
#                     launchd plist (deploy/agent/launchd)
#   productbuild      the product archive, --sign with the Installer
#                     identity and --timestamp
#   notarytool        submit --wait --timeout 45m, must be Accepted
#   stapler           staple the ticket, then validate it
#   pkgutil           --check-signature must name Developer ID Installer
#
# Output: <out-dir>/pulsix-agent-darwin-universal.pkg and its .sha256
# ("<hash>  <name>"), written only once everything above passed.
#
# Usage: scripts/macos-build-pkg.sh [--dry-run | --skip-without-credentials | --adhoc]
#          [--skip-without-installer-identity] --tag <tag> <agents-dir> <out-dir>
#
#   (no flag)                   credentials required; a missing one fails
#                               before anything is built.
#   --dry-run                   validate the inputs, build nothing.
#   --skip-without-credentials  sign and notarize when every credential is
#                               set; build an unsigned package with a
#                               notice when none is (forks, pull requests);
#                               fail when only some are. The manager image
#                               never embeds an unsigned package.
#   --adhoc                     a local build: the app signed ad hoc, the
#                               package unsigned, nothing notarized.
#   --skip-without-installer-identity
#                               when signing and the keychain holds no
#                               Developer ID Installer identity (and
#                               MACOS_INSTALLER_IDENTITY is unset), build
#                               nothing, write nothing, print a GitHub
#                               ::warning:: and exit 0. Owner decision
#                               2026-12-01 (backlog 3.141): a release may
#                               ship without the package until the org's
#                               certificate carries that identity. Two or
#                               more identities, or a missing Application
#                               identity, still fail.
#
# <agents-dir> holds pulsix-agent-darwin-arm64 and -amd64 with their
# .sha256 (signed in a release). <tag> names the version (vX.Y.Z[-pre.N],
# or a local name of letters, digits, dots and dashes with --adhoc).
#
# Environment:
#   APPLE_API_KEY             path to the App Store Connect API key (.p8)
#   APPLE_API_KEY_ID          its key ID
#   APPLE_API_ISSUER          its issuer ID
#   MACOS_SIGN_IDENTITY       optional; otherwise the one "Developer ID
#                             Application" identity, by hash
#   MACOS_INSTALLER_IDENTITY  optional; otherwise the one "Developer ID
#                             Installer" identity, by name
#
# POSIX sh, like the other release scripts: the runner's bash is 3.2.
set -eu

usage() {
	echo "usage: macos-build-pkg.sh [--dry-run | --skip-without-credentials | --adhoc] [--skip-without-installer-identity] --tag <tag> <agents-dir> <out-dir>" >&2
	exit 2
}

die() {
	echo "macos-build-pkg: $*" >&2
	exit 1
}

mode=require
skip_no_installer=""
tag=""
while [ "$#" -gt 0 ]; do
	case "$1" in
	--dry-run) mode=dry ;;
	--skip-without-credentials) mode=auto ;;
	--adhoc) mode=adhoc ;;
	--skip-without-installer-identity) skip_no_installer=1 ;;
	--tag)
		[ "$#" -ge 2 ] || usage
		tag="$2"
		shift
		;;
	-*) usage ;;
	*) break ;;
	esac
	shift
done
[ "$#" -eq 2 ] && [ -n "$tag" ] || usage
agents="$1"
out="$2"

repo="$(cd "$(dirname "$0")/.." && pwd)"
macos="$repo/deploy/agent/macos"
plist_src="$repo/deploy/agent/launchd/dev.noix.pulsix-agent.plist"
pkg_name="pulsix-agent-darwin-universal.pkg"
label="dev.noix.pulsix-agent"

# The version: a release tag, or a local name for an ad hoc build. The
# app's bundle version takes the numbers only.
if printf '%s\n' "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-(alpha|beta|rc)\.[0-9]+)?$'; then
	version="${tag#v}"
	bundle_version="$(printf '%s\n' "$version" | sed 's/-.*//')"
elif [ "$mode" = adhoc ] && printf '%s\n' "$tag" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9.-]*$'; then
	version="$tag"
	bundle_version="0.0.0"
else
	die "tag '$tag' is not vX.Y.Z or vX.Y.Z-(alpha|beta|rc).N"
fi

[ -d "$agents" ] || die "agents directory '$agents' does not exist"
for f in "$macos/helper/main.swift" "$macos/helper/Info.plist" "$macos/pkg/distribution.xml" \
	"$macos/pkg/preinstall" "$macos/pkg/postinstall" "$macos/pkg/pathcheck.sh" "$plist_src"; do
	[ -f "$f" ] || die "missing $f"
done

if command -v sha256sum > /dev/null 2>&1; then
	sha256="sha256sum"
elif command -v shasum > /dev/null 2>&1; then
	sha256="shasum -a 256"
else
	die "neither sha256sum nor shasum is available"
fi

# Both agents, each matching its checksum: the package must carry exactly
# the files the release attaches.
for arch in arm64 amd64; do
	f="$agents/pulsix-agent-darwin-$arch"
	[ -f "$f" ] || die "no pulsix-agent-darwin-$arch in $agents"
	[ -f "$f.sha256" ] || die "pulsix-agent-darwin-$arch has no .sha256 next to it"
	want="$(cut -d ' ' -f1 "$f.sha256" | head -n 1)"
	have="$($sha256 "$f" | cut -d ' ' -f1)"
	[ "$want" = "$have" ] || die "pulsix-agent-darwin-$arch does not match its .sha256; refusing to package it"
done

if [ "$mode" = dry ]; then
	echo "macos-build-pkg: dry run, would build $pkg_name $version"
	exit 0
fi

signed=1
if [ "$mode" = adhoc ]; then
	signed=""
else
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
		echo "macos-build-pkg: no signing credentials, building $pkg_name unsigned"
		signed=""
	else
		[ -z "$missing" ] || die "missing credentials:$missing"
		[ -f "$APPLE_API_KEY" ] || die "APPLE_API_KEY does not name a file"
	fi
fi

if [ -n "$signed" ]; then
	# The app's identity by hash, like macos-sign-agents.sh.
	app_identity="${MACOS_SIGN_IDENTITY:-}"
	if [ -z "$app_identity" ]; then
		found="$(security find-identity -v -p codesigning | grep -F '"Developer ID Application:' || true)"
		count="$(printf '%s' "$found" | grep -c . || true)"
		[ "$count" -eq 1 ] || die "expected one Developer ID Application identity in the keychain, found $count"
		app_identity="$(printf '%s\n' "$found" | awk '{ print $2 }')"
	fi
	# productbuild takes the Installer identity by name; the name stays in
	# the job's log, never in the repository.
	pkg_identity="${MACOS_INSTALLER_IDENTITY:-}"
	if [ -z "$pkg_identity" ]; then
		found="$(security find-identity -v | grep -F '"Developer ID Installer:' || true)"
		count="$(printf '%s' "$found" | grep -c . || true)"
		# Checked before anything is built, so a skip leaves no file
		# behind for the image or the release to pick up.
		if [ "$count" -eq 0 ] && [ -n "$skip_no_installer" ]; then
			echo "::warning title=macOS package skipped::no Developer ID Installer identity in the keychain, so $pkg_name was not built and this release ships without it (rollout links stay unavailable). Fix: export a .p12 holding both the Developer ID Application and the Developer ID Installer identity, each with its private key, into the organization secret MACOS_CERTIFICATE (and MACOS_CERTIFICATE_PASSWORD), then remove --skip-without-installer-identity from release.yml (backlog 3.141)."
			exit 0
		fi
		[ "$count" -eq 1 ] || die "expected one Developer ID Installer identity in the keychain, found $count"
		pkg_identity="$(printf '%s\n' "$found" | sed 's/^[^"]*"\(.*\)"[^"]*$/\1/')"
	fi
fi

mkdir -p "$out"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# The app, universal, in a root that becomes /.
app="$tmp/root/Applications/Pulsix Agent.app"
mkdir -p "$app/Contents/MacOS"
sed "s/__VERSION__/$bundle_version/g" "$macos/helper/Info.plist" > "$app/Contents/Info.plist"
swiftc -O -target arm64-apple-macos12 -o "$tmp/connect-arm64" "$macos/helper/main.swift" ||
	die "cannot build the app for arm64"
swiftc -O -target x86_64-apple-macos12 -o "$tmp/connect-x86_64" "$macos/helper/main.swift" ||
	die "cannot build the app for x86_64"
lipo -create -output "$app/Contents/MacOS/pulsix-agent-connect" "$tmp/connect-arm64" "$tmp/connect-x86_64" ||
	die "cannot join the app's architectures"
# Extended attributes (quarantine, provenance) would end up as AppleDouble
# files in the payload, and codesign refuses some of them.
xattr -cr "$tmp/root" || die "cannot clear extended attributes"
if [ -n "$signed" ]; then
	codesign --force --options runtime --timestamp --sign "$app_identity" "$app" || die "cannot sign the app"
	codesign --verify --strict --deep "$app" || die "the app's signature does not verify"
	info="$(codesign -dvv "$app" 2>&1)" || die "cannot read the app's signature"
	printf '%s\n' "$info" | grep -q '^Authority=Developer ID Application:' ||
		die "the app is not signed with a Developer ID Application identity"
	printf '%s\n' "$info" | grep -Eq '^CodeDirectory .*flags=0x[0-9a-f]+\([^)]*runtime' ||
		die "the app is signed without the hardened runtime"
else
	codesign --force --sign - "$app" || die "cannot sign the app ad hoc"
fi

# The scripts: both agents, the launchd plist, pre- and postinstall and
# the path check postinstall sources.
mkdir "$tmp/scripts"
for arch in arm64 amd64; do
	cp "$agents/pulsix-agent-darwin-$arch" "$tmp/scripts/"
	chmod 0755 "$tmp/scripts/pulsix-agent-darwin-$arch"
done
cp "$plist_src" "$tmp/scripts/$label.plist"
cp "$macos/pkg/preinstall" "$macos/pkg/postinstall" "$macos/pkg/pathcheck.sh" "$tmp/scripts/"
chmod 0755 "$tmp/scripts/preinstall" "$tmp/scripts/postinstall"
xattr -cr "$tmp/root" "$tmp/scripts" || die "cannot clear extended attributes"

# Not relocatable: Installer must not "update" some other copy of the app
# it finds elsewhere on the disk.
pkgbuild --analyze --root "$tmp/root" "$tmp/component.plist" || die "cannot analyse the package root"
plutil -replace 0.BundleIsRelocatable -bool false "$tmp/component.plist" || die "cannot pin the app's location"
mkdir "$tmp/components"
pkgbuild --root "$tmp/root" --component-plist "$tmp/component.plist" --scripts "$tmp/scripts" \
	--identifier "$label" --version "$version" --install-location / --ownership recommended \
	"$tmp/components/pulsix-agent-component.pkg" || die "pkgbuild failed"
sed "s/__VERSION__/$version/g" "$macos/pkg/distribution.xml" > "$tmp/distribution.xml"
if [ -n "$signed" ]; then
	productbuild --distribution "$tmp/distribution.xml" --package-path "$tmp/components" \
		--sign "$pkg_identity" --timestamp "$tmp/$pkg_name" || die "productbuild failed"
else
	productbuild --distribution "$tmp/distribution.xml" --package-path "$tmp/components" \
		"$tmp/$pkg_name" || die "productbuild failed"
fi

if [ -n "$signed" ]; then
	echo "macos-build-pkg: notarizing $pkg_name"
	result=0
	xcrun notarytool submit "$tmp/$pkg_name" \
		--key "$APPLE_API_KEY" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER" \
		--wait --timeout 45m --output-format json > "$tmp/notary.json" 2>&1 || result=$?
	if ! grep -Eq '"status"[[:space:]]*:[[:space:]]*"Accepted"' "$tmp/notary.json"; then
		cat "$tmp/notary.json" >&2
		id="$(sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([0-9A-Za-z-]*\)".*/\1/p' "$tmp/notary.json" | head -n 1)"
		if [ -n "$id" ]; then
			echo "macos-build-pkg: notary log of submission $id:" >&2
			xcrun notarytool log "$id" \
				--key "$APPLE_API_KEY" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER" >&2 ||
				echo "macos-build-pkg: the notary log is not available yet" >&2
		fi
		die "notarization was not accepted (exit $result)"
	fi
	# A package can carry its ticket, so a Mac without network access
	# installs it too.
	xcrun stapler staple "$tmp/$pkg_name" || die "cannot staple the notarization ticket"
	xcrun stapler validate "$tmp/$pkg_name" || die "the stapled ticket does not validate"
	check="$(pkgutil --check-signature "$tmp/$pkg_name" 2>&1)" || die "the package's signature does not verify"
	printf '%s\n' "$check" | grep -q 'Developer ID Installer:' ||
		die "the package is not signed with a Developer ID Installer identity"
fi

cp "$tmp/$pkg_name" "$out/$pkg_name"
(cd "$out" && $sha256 "$pkg_name" > "$pkg_name.sha256")
if [ -n "$signed" ]; then
	echo "macos-build-pkg: built, signed, notarized and stapled $pkg_name $version"
else
	echo "macos-build-pkg: built $pkg_name $version unsigned (never offered to end users)"
fi

# Release without the macOS package (backlog 3.141) — implementation plan

**Goal:** the v0.1.0-rc.7 dry run (run 46523215940) signed and notarized the macOS agents, then failed in `sign-darwin-agents` at `macos-build-pkg: expected one Developer ID Installer identity in the keychain, found 0`: the org's `MACOS_CERTIFICATE` p12 holds a Developer ID Application identity but no Developer ID Installer identity. Owner decision 2026-12-01: ship this RC without the macOS `.pkg`; signed binaries, images and the release go out. The package returns once an Installer identity is in the secret.

**Architecture:** one explicit switch in `release.yml`: `scripts/macos-build-pkg.sh --skip-without-installer-identity` writes no package (with a `::warning::`) when credentials are present but the keychain has no Installer identity. The signing job reports `macos_pkg=built|skipped`; `release-agents.yml` passes `--pkg-optional` to `agent-prebuilt.sh` only when the signing job said `skipped`, so a live release still requires the package whenever it was built. The manager already degrades without an embedded package (3.137c R14/R16): rollout reports `no_installer`, no link can be created, an old link's page reads as invalid, and the page offers no Mac download.

**Spec:** owner decision 2026-12-01 (dispatch); 3.137c plan `docs/superpowers/plans/2026-11-30-agent-pairing-3.137c.md` (R13–R16); rollout spec `docs/superpowers/specs/2026-11-28-agent-rollout-link-design.md` (goal 4, anti-goal "no unsigned installer").

## Global Constraints
- POSIX sh, shellcheck clean, fake-tool script tests; workflows actionlint clean. Nothing is pushed, tagged or run on GitHub.
- Without the new flags every path behaves exactly as before (a live release without the flag still fails on a missing Installer identity).

## Rulings
- **R1 Skip only on zero Installer identities, only with the flag, only when signing.** Two or more identities stay a failure (ambiguous, not missing); `MACOS_INSTALLER_IDENTITY` set means no keychain lookup and no skip; `--adhoc`, `--dry-run` and the unsigned fork path are unaffected. — Why: the owner's decision covers exactly the missing identity. — Cost if wrong: a release ships without the package for another reason.
- **R2 The check runs before anything is built** (it already did; the skip exits there): no swiftc, no codesign of the app, no notary call, no file in the out dir. — Why: a half-built or unsigned package must never land in the artifact the image embeds from.
- **R3 The skip exits 0 with a `::warning::` on stdout** naming the missing identity and the fix (export a p12 with both identities into `MACOS_CERTIFICATE`, then drop the flag). — Why: the run must stay green but visibly degraded.
- **R4 The downstream requirement follows the upstream result, not a second switch.** `sign-darwin-agents` outputs `macos_pkg` (`built` when the file exists after the step, else `skipped`); `agents` passes `macos_pkg_skipped: needs.sign-darwin-agents.outputs.macos_pkg == 'skipped'`. — Why: removing the one flag in `release.yml` restores "a live release requires the package" end to end; an empty output is not `skipped`, so a broken wiring fails closed. — Cost if wrong: one workflow input to remove.
- **R5 `agent-prebuilt.sh --pkg-optional`** (needs `--installers`) turns only "no package, but a signed package is required" into a notice; a package that is present is checked exactly as before. `release-agents.yml` passes it only when the tag's script knows it (feature detection, as for `--pkg-valid-now`). `workflow_dispatch` gains the same `macos_pkg_skipped` input for a backfill of such a release.
- **R6 No manager change.** The image build never passes `--require-signed`, so a missing package already leaves `internal/agentdist/installers` with only `.placeholder`; `Installers()` is nil, rollout is unavailable (`no_installer`), the page shows "not available yet" with no download link and the download route is 404 — covered by `TestInstallersFS`, `TestRolloutInstallers`, `TestRolloutPageOffersNoUnsignedDownload`, rollout's `StatusOf` table and the API's `no_installer` test. `release-agent-assets.sh` is only called for the installers directory when it holds a package.

## Review Focus
- A live release without the flag still fails on a missing Installer identity (`macos-build-pkg-test.sh` `installer_identity_none`).
- With the flag, nothing is built or written and the warning names the fix (`installer_identity_skip`).
- With the flag and an identity present, the package is built and signed as before (`installer_identity_skip_flag_with_identity`); two identities still fail (`installer_identity_skip_two`).
- A live `agent-prebuilt.sh` still requires the package without `--pkg-optional` (`pkg_required_but_missing`), and with it still checks a present package as signed (`pkg_optional_present_still_checked`).

## Tasks
1. Plan (this file). Commit `docs: plan for backlog 3.141`.
2. `scripts/macos-build-pkg.sh` `--skip-without-installer-identity` + test cases. Commit `fix(release): let a release skip the macOS package without an Installer identity`.
3. `scripts/agent-prebuilt.sh` `--pkg-optional` + test cases. Commit `fix(release): accept a skipped macOS package where the signing run skipped it`.
4. `release.yml` (flag in both branches, `macos_pkg` output, `agents` input), `release-agents.yml` (`macos_pkg_skipped` input, `--pkg-optional`). Commit `ci(release): ship the release without the macOS package for now`.
5. Backlog row 3.141; `docs/upgrades.md` note. Commit `docs: backlog 3.141`.

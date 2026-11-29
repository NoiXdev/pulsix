# Signed and notarized macOS agent binaries (backlog 3.48, macOS half) — implementation plan

**Goal:** the darwin agent binaries Pulsix ships (`pulsix-agent-darwin-amd64`, `-arm64`) are signed with the NoiXdev Developer ID Application identity, with the hardened runtime and a secure timestamp, and notarized, so a copy fetched by hand is not blocked by Gatekeeper. Prerequisite of plan 2 in `docs/superpowers/specs/2026-11-28-agent-rollout-link-design.md` (goal 9).

**Architecture:** a POSIX `sh` script, `scripts/macos-sign-agents.sh`, signs and notarizes the darwin binaries of an agent dist directory in place and rewrites their `.sha256`. It runs on a macOS runner after the certificate is imported, the way macSCP's release does it (`apple-actions/import-codesign-certs`, `codesign`, `xcrun notarytool` with the App Store Connect API key). Where in the release it runs is **open** (see "Decision needed"): this plan builds and tests the script only.

**Spec:** backlog row 3.48; rollout spec goal 9 and its Open questions answer; release pipeline 7.5 and `docs/superpowers/specs/2026-11-17-release-agent-assets-design.md`.

## Global Constraints
- Shared workflows by tag or `@main`, third-party actions SHA-pinned. Never push, tag or run a workflow.
- The script is testable without a Mac and without credentials: a fake `codesign`, `xcrun`, `security` and `ditto` on `PATH` (pattern of `scripts/release-agent-assets-test.sh`), run in CI's `go` job next to that test.
- `shellcheck` clean; `actionlint` clean on any touched workflow.
- No change to NoiXdev/github-workflows or to the docs repository.

## Decision needed (owner): where signing sits relative to the manager image

`release-agents.yml` proves every release asset byte-identical to the copy embedded in the published `noixdev/pulsix-manager` image, so that what users download equals what the manager serves. Signing changes the bytes, and a signature with a secure timestamp is not reproducible: signing the same binary twice gives two different files. So exactly one signing run has to feed both the image and the release. The manager image is built by the **shared** workflow (`create_docker_changelog_version_release`), which builds `Dockerfile.manager` from its own checkout of `ref` with `VERSION=<tag>` as its only input, and the Dockerfile cross-compiles the agents itself. Nothing produced by a Pulsix job can reach that build today.

| Option | Keeps the proof's intent | What it costs |
|---|---|---|
| **1. Sign first, inject into the image build** (dispatch option a). The guard job predicts the tag with `NoiXdev/github-workflows/actions/compute-version@main`; a macOS job builds the darwin agents with that tag, signs and notarizes them and uploads an Actions artifact; the shared workflow gains an optional input (for example `context_artifact`) that downloads it into the build context; `Dockerfile.manager` embeds the injected darwin binaries instead of its own after proving they are its own build plus a signature (a small Go check over the Mach-O segments). | Yes, unchanged proof. | A change to the org-wide shared workflow (optional input, off by default), which the 7.5 spec deliberately avoided ("changes a workflow every product picks up at once"). The release takes a notarization round (minutes) longer before the image push. The tag is predicted in two places. |
| **2. Sign in the Linux image build with rcodesign** (option b). | Only if the darwin stage is built once for both image platforms. | Needs the shared workflow to pass Docker build secrets: Apple credentials then sit in the job that holds the Docker Hub credentials and inside a `docker build`. An extra signing toolchain handles the private key. Goal 9 says "the same way macSCP does" (a macOS runner). Rejected. |
| **3. Relax the proof for darwin** (option c): sign after the image, compare darwin assets to the image "after stripping the signature". | No: the release serves signed darwin agents, the manager serves unsigned ones. | Smallest change, all in Pulsix. A darwin agent downloaded from a manager with a browser stays blocked. Plan 4's `.pkg` would have the same split: the rollout page of a manager could not serve a signed installer from its own image. |
| **4. A Pulsix-owned intermediate image**: a macOS job pushes the signed darwin binaries as `noixdev/pulsix-agent-darwin:<tag>` before the release; `Dockerfile.manager` copies them from it. | Yes. | A new public image and Docker Hub credentials in a Pulsix job; local and CI builds need a fallback when that image does not exist. |

**Recommendation: option 1.** It is the only one that keeps the guarantee without new public artifacts or credentials in new places, and it follows the standing rule to extend the shared workflows rather than grow own release code. It is not the agent's to take: it changes another repository that every product uses, and it reverses a reason the owner approved for 7.5. Plan 4 (the `.pkg`) meets the same question, so the answer covers both.

What the owner's answer unlocks, per option: 1 → a shared-workflow PR plus `release.yml` (predict tag, `macos-sign` job before `release`), `Dockerfile.manager` (prefer injected darwin binaries, with the Mach-O check), `release-agents.yml` (download the signed artifact instead of rebuilding darwin, proof unchanged). 3 → `release-agents.yml` gains a macOS job between build and proof, and the proof compares darwin assets with the signature removed.

## Rulings
- **R1 Build only the uncontested part now: the signing script and its test.** — Every option except 2 signs on a macOS runner with these steps; only where and when differ. — Cost if wrong: none; an unwired script costs nothing at release time.
- **R2 No reusable workflow yet.** Its inputs (artifact in and out, before or after the release) depend on the decision. — Cost if wrong: one small workflow to write after the decision.
- **R3 Sign every `pulsix-agent-darwin-<arch>` in the dist, nothing else; refuse a darwin binary whose `.sha256` does not match before signing.** — Signing must never bless a corrupted file. — Cost if wrong: none.
- **R4 `codesign --force --options runtime --timestamp`, no entitlements.** Hardened runtime and a secure timestamp are what notarization requires; the agent needs no entitlement (macSCP's reasoning). After signing, `codesign --verify --strict` and `codesign -dvv` must show `Authority=Developer ID Application` and the `runtime` flag. — Cost if wrong: notarization rejects the submission, loudly.
- **R5 The identity is found, not named.** `MACOS_SIGN_IDENTITY` if set, else the one `Developer ID Application` identity `security find-identity -v -p codesigning` lists, by its SHA-1 hash; none or several fail. — Keeps a personal name out of a public repository and fails loudly if the imported p12 changes. — Cost if wrong: one env variable to set.
- **R6 One notarization submission per run**: all darwin binaries in one zip (`ditto -c -k`), `xcrun notarytool submit --wait --output-format json` with the API key (`APPLE_API_KEY` = path to the `.p8`, `APPLE_API_KEY_ID`, `APPLE_API_ISSUER`, macSCP's names), status must be `Accepted`; otherwise the JSON and the `notarytool log` hint are printed and the run fails. — Cost if wrong: a slower release, nothing else.
- **R7 No stapling.** A bare Mach-O binary cannot carry a stapled ticket; Gatekeeper fetches the ticket online on first launch. Notarization does not change the bytes, so the signed file is final. — Cost if wrong: a quarantined copy started on a Mac without network access can still be blocked; the future `.pkg` (plan 4) is stapled.
- **R8 Checksums are rewritten only after notarization is accepted**, same format (`<hash>  <name>`). — A run that fails half-way leaves signed binaries with stale checksums, which every consumer rejects: fail-closed. — Cost if wrong: none.
- **R9 Three modes.** Default: credentials required, missing ones fail (a release must never ship unsigned silently). `--dry-run`: validate the dist, sign nothing, call no Apple tool. `--skip-without-credentials`: sign when all credentials are present, skip with a notice when all are absent (forks, PR CI), fail when only some are present. — Cost if wrong: none.
- **R10 POSIX `sh`**, like the sibling release scripts; the macOS runner's `/bin/bash` is 3.2.

## Review Focus
- A live run without credentials fails before touching a file (`missing_credentials`).
- A checksum mismatch stops signing (`checksum_mismatch`); Linux and Windows binaries are never touched (`sign_ok`).
- Notarization rejected fails and leaves no fresh checksum (`notary_rejected`).
- A signature without the hardened runtime fails (`no_runtime`).
- The notarized zip holds the signed bytes (`sign_ok`), and the new `.sha256` matches the signed file.
- Identity: none or two fail, one is used by hash (`identity_none`, `identity_two`, `sign_ok`).
- Dry run and skip-without-credentials change nothing and call no Apple tool.

## Task 1: Signing script
**Files:** `scripts/macos-sign-agents.sh`, `scripts/macos-sign-agents-test.sh`, `.github/workflows/ci.yml` (run the test next to `release-agent-assets-test.sh`).
- Failing test first (fakes for `codesign`, `xcrun`, `security`, `ditto`), then the script. `shellcheck`, `actionlint`. Commit `feat(release): add a script that signs and notarizes the macOS agent binaries`.

## Task 2: Docs
- Backlog 3.48: note what landed and the open decision; stays `planned`. `docs/upgrades.md`: nothing ships differently yet, so no entry. Commit `docs: backlog 3.48 macOS signing script and open decision`.

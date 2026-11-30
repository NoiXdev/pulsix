# Signed and notarized macOS agent binaries (backlog 3.48, macOS half) — implementation plan

**Goal:** the darwin agent binaries Pulsix ships (`pulsix-agent-darwin-amd64`, `-arm64`) are signed with the NoiXdev Developer ID Application identity, with the hardened runtime and a secure timestamp, and notarized, so a copy fetched by hand is not blocked by Gatekeeper. Prerequisite of plan 2 in `docs/superpowers/specs/2026-11-28-agent-rollout-link-design.md` (goal 9).

**Architecture:** a POSIX `sh` script, `scripts/macos-sign-agents.sh`, signs and notarizes the darwin binaries of an agent dist directory in place and rewrites their `.sha256`. It runs on a macOS runner after the certificate is imported, the way macSCP's release does it (`apple-actions/import-codesign-certs`, `codesign`, `xcrun notarytool` with the App Store Connect API key). The owner chose option 1 below on 2026-11-29: the signed files are made before the image is built and handed to the image build through a new optional input of the shared workflow, and to `release-agents.yml` through the same artifact. `scripts/agent-prebuilt.sh` swaps them in at both places.

**Merge order:** first NoiXdev/github-workflows branch `feat/docker-release-prebuilt-artifacts` (the `context_artifact` input) onto its `main`, then this branch. Merged the other way round, a release fails at the start because the shared workflow does not know the input.

**Spec:** backlog row 3.48; rollout spec goal 9 and its Open questions answer; release pipeline 7.5 and `docs/superpowers/specs/2026-11-17-release-agent-assets-design.md`.

## Global Constraints
- Shared workflows by tag or `@main`, third-party actions SHA-pinned. Never push, tag or run a workflow.
- The script is testable without a Mac and without credentials: a fake `codesign`, `xcrun`, `security` and `ditto` on `PATH` (pattern of `scripts/release-agent-assets-test.sh`), run in CI's `go` job next to that test.
- `shellcheck` clean; `actionlint` clean on any touched workflow.
- The shared-workflow change lives on its own branch in NoiXdev/github-workflows, not pushed. No change to the docs repository.

## Decision (owner, 2026-11-29: option 1): where signing sits relative to the manager image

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
- **R1 (superseded by the owner's decision)** First round built only the signing script; the wiring followed option 1.
- **R2 Jobs in `release.yml`, no separate reusable workflow.** Only the release uses them. — Cost if wrong: a move when plan 4's `.pkg` needs the same macOS job.
- **R3 Sign every `pulsix-agent-darwin-<arch>` in the dist, nothing else; refuse a darwin binary whose `.sha256` does not match before signing.** — Signing must never bless a corrupted file. — Cost if wrong: none.
- **R4 `codesign --force --options runtime --timestamp`, no entitlements.** Hardened runtime and a secure timestamp are what notarization requires; the agent needs no entitlement (macSCP's reasoning). After signing, `codesign --verify --strict` and `codesign -dvv` must show `Authority=Developer ID Application` and the `runtime` flag. — Cost if wrong: notarization rejects the submission, loudly.
- **R5 The identity is found, not named.** `MACOS_SIGN_IDENTITY` if set, else the one `Developer ID Application` identity `security find-identity -v -p codesigning` lists, by its SHA-1 hash; none or several fail. — Keeps a personal name out of a public repository and fails loudly if the imported p12 changes. — Cost if wrong: one env variable to set.
- **R6 One notarization submission per run**: all darwin binaries in one zip (`ditto -c -k`), `xcrun notarytool submit --wait --output-format json` with the API key (`APPLE_API_KEY` = path to the `.p8`, `APPLE_API_KEY_ID`, `APPLE_API_ISSUER`, macSCP's names), status must be `Accepted`; otherwise the JSON and the `notarytool log` hint are printed and the run fails. — Cost if wrong: a slower release, nothing else.
- **R7 No stapling.** A bare Mach-O binary cannot carry a stapled ticket; Gatekeeper fetches the ticket online on first launch. Notarization does not change the bytes, so the signed file is final. — Cost if wrong: a quarantined copy started on a Mac without network access can still be blocked; the future `.pkg` (plan 4) is stapled.
- **R8 Checksums are rewritten only after notarization is accepted**, same format (`<hash>  <name>`). — A run that fails half-way leaves signed binaries with stale checksums, which every consumer rejects: fail-closed. — Cost if wrong: none.
- **R9 Three modes.** Default: credentials required, missing ones fail (a release must never ship unsigned silently). `--dry-run`: validate the dist, sign nothing, call no Apple tool. `--skip-without-credentials`: sign when all credentials are present, skip with a notice when all are absent (forks, PR CI), fail when only some are present. — Cost if wrong: none.
- **R10 POSIX `sh`**, like the sibling release scripts; the macOS runner's `/bin/bash` is 3.2.
- **R11 Shared workflow input: `context_artifact` + `context_artifact_path`.** An artifact of the same run is downloaded into the build context before either image is built. The path must be relative, must match `[A-Za-z0-9_][A-Za-z0-9._-]*` per segment, and must not exist in the checkout. It goes into `.git/info/exclude`, so the release commit's `git add -A` never takes the files, whichever later step fails. All three new steps are skipped when the input is empty, so other callers see no change. Uses `actions/download-artifact` v8.0.2, whose digest check fails on mismatch by default. — Cost if wrong: one more input to change in a shared workflow.
- **R12 The tag is predicted** in `darwin-agents` with `compute-version@main`, from the same commit, version file and inputs as the shared job. — A wrong prediction cannot ship: the image's swap check sees a file signed from other bytes and fails before the push. — Cost if wrong: a failed release run, nothing published.
- **R13 Unsigned darwin binaries are built on Linux**, not on the Mac. `release-agents.yml` already proves an ubuntu-runner build equals the image's alpine build, so the swap check does not depend on cross-host reproducibility. — Cost if wrong: one extra job and artifact.
- **R14 `scripts/agent-prebuilt.sh` (superseded by R18):** the first version checked only recorded checksums, which proves nothing about the bytes. See R18 to R20.
- **R15 `release-agents.yml` runs the tag's own `agent-prebuilt.sh`** (the one its image ran) on the downloaded artifact, before the build-info checks and the unchanged proof. A backfill of a signed release takes `prebuilt_run_id`, which needs `actions: read`. — Cost if wrong: a backfill without the run id fails the proof for darwin, before attaching anything.
- **R16 Signing job modes:** live runs the script without flags (credentials required, so a release never ships unsigned silently); a dry run uses `--skip-without-credentials` (forks pass unsigned, the org's dry run signs for real). It runs in the `release` environment because it holds secrets. The `.p8` is removed in an `always()` step. — Cost if wrong: an extra notarization per dry run.

- **R17 Secrets stay NoiXdev organization secrets** (owner decision 2026-11-30, replacing the review's recommendation to move them to `release` environment secrets). Only `sign-darwin-agents`, which runs under `environment: release`, references them. Accepted risk: organization secrets reach every workflow of the repository, so write access to the repository protects the Developer ID key. The names are the same either way, so moving them later needs no workflow change. — Cost if wrong: a workflow pushed by someone with write access could read the key.
- **R18 A structural Mach-O check in Go, `internal/agentdist/machosig` plus `cmd/machosigcheck`** (finding 2). It verifies the strongest thing feasible without Apple's tools:
  - the signed file has `LC_CODE_SIGNATURE` as its last load command, and its blob ends the file and `__LINKEDIT`;
  - with the signature removed (that load command zeroed and subtracted from the header, the blob and up to 15 zero bytes of alignment padding cut off, and the `__LINKEDIT` sizes masked), the file is **exactly** the image's own build with its linker signature removed the same way;
  - every code directory (SHA-256 or SHA-1) hashes exactly those bytes page by page, with `codeLimit` at the blob;
  - policy: hardened runtime; not ad-hoc and not linker-signed; a non-empty CMS blob wrapper; team `5V8ZCK434F`.

  The CMS signature and its certificate chain are not verified; Gatekeeper and the notary service do that. The check therefore binds the code Apple notarized to the bytes built here. Tests:
  - real fixtures: C binaries for arm64 (linker-signed) and amd64 (unsigned), signed ad-hoc with the real `codesign`;
  - synthesized Developer ID-shaped signatures for the policy paths;
  - a test that signs real Go builds with `codesign` on a Mac (run in CI's agent-macos job).

  Verified by hand on 20 MB agent builds signed ad-hoc, both on macOS and inside the alpine build image. — Cost if wrong: a future `codesign` that rewrites more of the header fails the release loudly, and the check needs widening.
- **R19 The team ID is a constant in `agent-prebuilt.sh`**, `5V8ZCK434F`: the team of the certificate macSCP already signs with. It comes from the same organization secret. — Cost if wrong: the first signed release fails in the image build; change one constant.
- **R20 Completeness and signedness** (finding 3):
  - when a prebuilt directory exists, every darwin binary of the dist needs a signed counterpart, and only darwin files may be prebuilt;
  - `--require-signed` refuses a file identical to the build. A live `release-agents.yml` run passes it.
  - The image build cannot tell a dry run from a live one (it gets only `VERSION`), so the gate before the push is the sign job itself, which requires the credentials outside a dry run.
- **R21 The predicted tag travels as `release-tag` in the artifact** (finding 4). `agent-prebuilt.sh --tag` compares it with the build's `VERSION` and names both on a mismatch. `darwin-agents` also writes the predicted tag to the step summary.
- **R22 `notarytool submit --wait --timeout 45m`**, well below the job's 60 minutes (finding 5). On any failure with a submission id, the script prints `notarytool log <id>` fetched with the same key.

- **R23 The signature index is validated in full before anything is hashed** (fix round 2, finding A):
  - each slot appears once;
  - no two slots point at one code directory;
  - slot 0 must hold a code directory.

  Every code directory, slot 0 and the alternates 0x1000 to 0x1004 alike, must pass the policy: hardened runtime, neither ad-hoc nor linker-signed, the team. Hashing therefore covers at most six distinct code directories, one pass each. — Cost if wrong: none; codesign writes none of what is refused.
- **R24 Entitlements (special slots 5 and 7) are refused** (finding B). The agent needs none, and entitlements would widen what the hardened runtime allows. — Cost if wrong: adding an entitlement later needs this check widened on purpose.
- **R25 `__LINKEDIT` vmsize must equal its filesize rounded up to 16 KiB; x86_64 also accepts 4 KiB** (finding C). A code directory with version 0x20300 or later must have `codeLimit64` = 0. Measured: codesign rounds to 16 KiB on both architectures (Go agent builds and the C fixtures). — Cost if wrong: if a future codesign rounds differently, the release fails loudly in the image build.
- **R26 Known residual, accepted**: the CMS signature and its certificate chain are not verified here. Gatekeeper and the notary service do that. The check binds Apple's notarized code directory to the bytes built here; it does not prove who signed it beyond the team field the code directory states.
- **R27 Known residual, accepted** (re-review finding D): the image build never passes `--require-signed`, because it receives only `VERSION` and cannot tell a dry run from a live one. If something on the macOS runner replaced the signed files in a live run's artifact with unsigned copies, the image would still be pushed, with unsigned darwin agents. `release-agents.yml` refuses those files, but only after the push. No foreign code can get in this way: machosig still demands byte identity with the image's own build, and an unsigned copy is exactly that build. The outcome is therefore no worse than before 3.48. The gate before the push remains the sign job, which requires the credentials outside a dry run. — Cost if wrong: one release whose darwin agents are unsigned; the next release fixes it.

## Review Focus
- A live run without credentials fails before touching a file (`missing_credentials`).
- A checksum mismatch stops signing (`checksum_mismatch`); Linux and Windows binaries are never touched (`sign_ok`).
- Notarization rejected fails and leaves no fresh checksum (`notary_rejected`).
- A signature without the hardened runtime fails (`no_runtime`).
- The notarized zip holds the signed bytes (`sign_ok`), and the new `.sha256` matches the signed file.
- Identity: none or two fail, one is used by hash (`identity_none`, `identity_two`, `sign_ok`).
- Dry run and skip-without-credentials change nothing and call no Apple tool.
- A signed file is embedded only if it is exactly the image's own build plus a signature (`TestVerifyRefusesOtherCode`, `TestVerifyRefusesAStaleCodeDirectory`, `TestVerifyRealCodesignOnGoBuilds`), with the release policy (`TestVerifyReleasePolicy`). The set must be complete and made for this tag (`incomplete_set`, `tag_mismatch`), and a live run refuses unsigned files (`unsigned_when_required`). Local builds without a prebuilt dir are unchanged (`no_prebuilt_dir`).
- The shared workflow with an empty `context_artifact` behaves exactly as before (all new steps `if:`-gated; review the diff).
- The downloaded files never reach the release commit (`.git/info/exclude`, checked by `git check-ignore` in the workflow).

## Task 1: Signing script
**Files:** `scripts/macos-sign-agents.sh`, `scripts/macos-sign-agents-test.sh`, `.github/workflows/ci.yml` (run the test next to `release-agent-assets-test.sh`).
- Failing test first (fakes for `codesign`, `xcrun`, `security`, `ditto`), then the script. `shellcheck`, `actionlint`. Commit `feat(release): add a script that signs and notarizes the macOS agent binaries`.

## Task 2: Docs (first round)
- Backlog 3.48: note what landed and the open decision. Commit `docs: backlog 3.48 macOS signing script and open decision`.

## Task 3: Shared workflow input (NoiXdev/github-workflows, branch `feat/docker-release-prebuilt-artifacts`, not pushed)
- `create_docker_changelog_version_release.yaml`: the inputs, the path validation, then make room, download and check steps (R11). README section. actionlint. Commit `feat(docker-release): download a caller's artifact into the build context`.

## Task 4: Swap script and image
**Files:** `scripts/agent-prebuilt.sh`, `scripts/agent-prebuilt-test.sh`, `deploy/docker/Dockerfile.manager`, `.gitignore`, `.github/workflows/ci.yml`.
- Failing test first. Cases: apply, no_prebuilt_dir, unsigned_skip_mode, signed_from_another_build, signed_checksum_mismatch, missing_unsigned_checksum, missing_checksum, not_in_dist, empty_prebuilt_dir, foreign_file, all_or_nothing, two_binaries, usage. Then the script. Commit `feat(release): embed prebuilt signed agent binaries in the manager image`.

## Task 5: Release wiring
**Files:** `.github/workflows/release.yml` (`darwin-agents`, `sign-darwin-agents`, the shared job's new inputs, `agents` passes the artifact), `.github/workflows/release-agents.yml` (`prebuilt_artifact`, `prebuilt_run_id`, swap step). actionlint. Commit `feat(release): sign and notarize the macOS agents before the image is built`.

## Task 6: Docs
- Backlog 3.48 with the merge order (stays planned for Windows), `docs/upgrades.md` section, this plan. Commit `docs: backlog 3.48 macOS signing wired into the release`.

## Task 7: Fix round 1 (review 2026-11-30)
- `internal/agentdist/machosig` with fixtures and `internal/agentdist/cmd/machosigcheck` (R18). Then `agent-prebuilt.sh` with `--checker`, `--tag`, `--require-signed`, completeness and darwin only (R19 to R21); new test cases (finding 7). Then `macos-sign-agents.sh` with `--timeout 45m` and the notary log (R22).
- Workflows: `release-tag` in the artifact, the predicted tag in the step summary, `machosigcheck` in `release-agents.yml`, secrets comments (R17). CI runs machosig on the Mac. Docs.

# Worker image: pinned Python dependencies and no Python warnings in runs (backlog 2.155) — implementation plan

**Goal:** the worker image builds the same Ansible runtime every time, and a Python warning that `ansible-playbook`, `ansible-runner` or `ansible-galaxy` prints never reaches a run's output or the worker's "skipping malformed runner event" warning.

**Architecture:** two layers. (1) The image installs ansible-core and ansible-runner under a constraints file that pins every transitive Python package to an exact version. (2) The runner puts `PYTHONWARNINGS=ignore` into the environment of both Ansible spawns it owns (`ansible-runner run` and `ansible-galaxy … install`). No manager, migration or protocol change.

**Spec:** `docs/BACKLOG.md` row 2.155. Cause: CI run 46843759852 (`docker` job, `TestPlaybookUIDBoundary/TestLocalhostPlayRunsUnderThePlayUID`). cryptography 51.0.0 (PyPI, 2026-12-02) deprecates DSA; ansible-core 2.21.4 imports `cryptography.hazmat.primitives.asymmetric.dsa` at module level in `ansible/_internal/_ssh/_ssh_agent.py:18`, so every `ansible-playbook` start emits a `CryptographyDeprecationWarning`. `ansible-runner` runs the play in a pty, so Python's stderr lands in the stdout the worker parses as JSON events.

## Global Constraints
- ansible-core 2.21.4 and ansible-runner 2.4.3 stay as they are; only their dependencies get pinned.
- Ansible's own `[WARNING]` and `[DEPRECATION WARNING]` output (its Display, not Python's `warnings`) is unaffected and still reaches the run.
- The in-image assertion "a run prints no line that is not an event" stays.

## Rulings
- **R1 Transitive pins live in `deploy/worker/constraints.txt`, applied with `pip install -c`;** the two direct pins stay on the `pip install` line — the direct pins are the deliberate, behaviour-changing ones and stay visible where they are installed, the constraints are the dependency closure that only has to be reproducible — cost if wrong: a bump has to edit two files (the Dockerfile comment says so).
- **R2 cryptography 50.0.2, the newest release before 51.0.0;** every other package at the newest version pip resolves today (2026-12-02), which is what main's last green image (2026-12-01) carried — 51.0.0 is the release that deprecates DSA; 50.0.2 imports `dsa` silently under `python -W error` — cost if wrong: 51.0.0's fixes (OpenSSL 4.1.1 in its wheels, an Argon2 deadlock, stricter X.509 parsing) wait for the next deliberate bump; with R4 in place that bump no longer breaks a run.
- **R3 Exact versions, no `--require-hashes`** — PyPI never lets a file be replaced under the same name and version, so `==` already fixes what is installed; hashes per wheel per architecture make every bump a lock-file tool job — cost if wrong: a compromised index could serve a different file for a pinned version.
- **R4 `PYTHONWARNINGS=ignore` in the run's and galaxy's environment, set by the runner (`subprocessEnv`, `galaxyEnv`), appended last so it overrides an inherited value; not an `ENV` in the image** — the worker also runs outside the image against an operator's own Ansible, and galaxy's allow-listed environment would not inherit an image `ENV` at all. Plain `ignore` rather than a category filter: `CryptographyDeprecationWarning` is a `UserWarning`, not a `DeprecationWarning`, and a module-qualified category in `PYTHONWARNINGS` makes Python print "Invalid -W option ignored" — another stray line — wherever that module is missing — cost if wrong: a Python-level warning a play author would have wanted is hidden; Ansible's own warnings are not.
- **R5 The event parser stays as it is** (a non-JSON stdout line is skipped with a logged warning) — the pty merges stderr into stdout before the worker sees it, so the worker cannot tell a stderr line from a broken event; the logged warning plus the in-image assertion is the alarm that caught this — cost if wrong: none beyond today.
- **R6 CI's `go` and `e2e-ansible` jobs install their Ansible with the same `-c deploy/worker/constraints.txt`** — both already promise "the worker image's runtime, in lockstep", and without the constraints their dependencies drift exactly as the image's did — cost if wrong: none; a constraint for a package a job does not install is ignored.
- **R7 The image build checks its own pins** (review M1): after the install, `pip freeze` must equal constraints.txt plus the two direct pins (names lowercased, `_` as `-`), else the build fails with the diff; then `pip check`. In the Dockerfile, not a docker-job step — every build path (CI's docker job, release.yml, a local build) runs it, and a failing build cannot produce an image to ship — cost if wrong: a bump that copies the freeze incompletely fails at build time instead of floating, which is the point.

## Review Focus
- The run env carries `PYTHONWARNINGS=ignore` even when the worker's own env says otherwise (`TestRunEnvIsHygienic`).
- Galaxy's env carries it too (`TestGalaxyEnvironment`).
- In the image, a localhost play prints only events (`TestPlaybookUIDBoundary/TestLocalhostPlayRunsUnderThePlayUID`), and the image resolves cryptography 50.0.2.

## Tasks
1. Plan; backlog row 2.155 (planned). Commit `docs: plan for backlog 2.155`.
2. `internal/worker/runner/runner.go` `subprocessEnv`, `galaxy.go` `galaxyEnv`; tests extended in `runner_test.go` `TestRunEnvIsHygienic` and `galaxy_test.go` `TestGalaxyEnvironment`. Commit `fix(worker): keep Python warnings out of Ansible runs`.
3. `deploy/worker/constraints.txt`, `deploy/worker/Dockerfile` (install with `-c`, comment with the bump procedure), `.github/workflows/ci.yml` (`go` and `e2e-ansible` installs with `-c`). Build locally, run `TestPlaybookUIDBoundary`. Commit `build(worker): pin the Ansible runtime's Python dependencies`.
4. Backlog row 2.155 to done. Commit `docs: backlog 2.155 done`.

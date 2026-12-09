# Windows real-process test for script check values (backlog 3.135) — implementation plan

**Goal:** the value rules of 3.6j (`internal/scriptargs`) are pinned on Windows by real processes: a `.bat` and a small ANSI C program receive each accepted value as one argument, unchanged, and a refused value never starts a process.

**Architecture:**
- How a program starts (read, not changed): the plugin binds the values (`Template.BindNamed`), checks the files, and `execRunner.Run` calls `exec.CommandContext(path, argv[1:]...)`. On Windows Go builds one command line with `syscall.makeCmdLine` (each argument through `appendEscapeArg`: wrapped in `"` when it holds a space or tab, `\` doubled only before a `"` or before the closing quote, `"` escaped as `\"`) and calls `CreateProcessW` with the program as application name. An `.exe` parses that line itself (the C runtime, MS rules, which Go's quoting targets). For a `.bat`/`.cmd` Windows starts `cmd.exe /c` with the line, and cmd.exe splits it by its own rules: quotes toggle, `\` is no escape. `SysProcAttr.CmdLine` is never set (exec_windows.go sets only creation flags).
- Bug found by reading: for a batch program a value holding a space and ending in `\` (`C:\Program Files\App\`) is quoted by Go as `"C:\Program Files\App\\"`, and cmd.exe hands the batch file `%~1` = `C:\Program Files\App\\`: the value arrives altered. The rules accepted it. Fix: `Template.bindOne` refuses such a value for a batch program. No other accepted value reaches a `.bat`/`.cmd` started directly altered (for `cmd.exe /c` see R9): the batch rule already refuses `"`, so the only backslashes Go doubles are the trailing ones before its closing quote.
- New Windows-only test `internal/agent/checks/plugins/script/args_windows_test.go`: the script plugin (`newPlugin`) with the real `execRunner` wrapped in a recorder (argv per run and stdout), a `fakeChecker` that passes the program (the real checker refuses the user-writable temp directory, as in the Unix twin `TestRealRunPassesValuesLiterally`), and a `Template` `[program, {v}, end, {v}]` with the pattern `.+`. The `.bat` echoes `%1`, `%~1`, `%2`, `%~3`, `%4`, `%*`; the C program (`testdata/printargs.c`, compiled with the runner's gcc during the test) prints `GetCommandLineA()` and every `argv[i]`.
- CI: the `agent-windows` job's unit-test step sets `PULSIX_TEST_REQUIRE_GCC=1`, so a missing gcc fails the C program test there instead of skipping it.

**Spec:** `docs/BACKLOG.md` row 3.135 (from 3.6j, security review finding 8; plan `2026-11-26-script-check-arguments-3.6j.md` R7, R15, R16, R21).

## Global Constraints
- No change to the runner, the command line Go builds, the manager or the protocol. The fix only refuses more (a batch value), on the agent.
- The Windows test cannot run on the Mac: it is compiled, vetted and linted with `GOOS=windows` here and runs first in the `agent-windows` CI job.

## Rulings
- R1 Fix the trailing-backslash case by refusing it for batch programs (`must not end in '\' when it holds a space, for a batch program`), not by building the batch command line ourselves through `SysProcAttr.CmdLine` — a refusal keeps one command-line builder for every program and the configured literal arguments of 3.6g exactly as they run today; the value can almost always drop its trailing `\` — cost if wrong: a host that needs such a value for a `.bat` passes it to a PowerShell script or an `.exe`, or a later item quotes batch command lines itself.
- R2 A batch program's value is `%~n`; `%n` holds it in Go's quotes when it has a space — that is how cmd.exe passes a quoted argument and what every batch author strips with `%~n`. The test pins both: `%~n` equals the value, `%n` and `%*` equal Go's quoting (`syscall.EscapeArg`) — cost if wrong: none for the agent; the docs say to read `%~1`.
- R3 The test goes through the plugin (bind, file checks, real runner), with a fake checker passing the program — the same path as the Unix twin; the real checker refuses a temp directory any user may write, and placing files under a protected directory needs admin rights the test should not rely on — cost if wrong: the file check between bind and run is covered by its own Windows tests (`check_windows_*_test.go`).
- R4 Each value is bound twice, in the middle and as the last argument (`[program, {v}, end, {v}]`) — the last argument meets cmd.exe's removal of the closing quote of `/c "…"`, the middle one shows a value does not run into its neighbour — cost if wrong: none.
- R5 The C program is compiled during the test with the gcc found on `PATH` (`-static`, so it needs no MinGW DLL under the runner's System32-only `PATH`); without gcc the test skips unless `PULSIX_TEST_REQUIRE_GCC=1`, which CI sets — the pattern of `PULSIX_TEST_REQUIRE_DOCKER`; no binary in the repository — cost if wrong: a toolchain without static libraries fails the CI step loudly.
- R6 The C program's value table leaves out `*` and `?` — a MinGW runtime built with wildcard expansion globs them in `argv`; that is the program's own runtime, not the agent's quoting, and the `.bat` table covers both — cost if wrong: none.
- R7 Accepted values are asserted as arriving unchanged; refused values are asserted as the plugin's refusal naming the placeholder with no run recorded — the recorder wraps the real runner, so no recorded run means no process started.

### Fix round 1 (review `3.135-review.md`)
- R8 Literal arguments of a batch command (written in `run:` or the list form, 3.6g) are not refused at load when they hold a space and end in `\`; the doubling is documented in `docs/upgrades.md` and the backlog row instead (review Minor 3) — a load-time refusal would refuse the whole `agent.yaml`, secrets included, on hosts whose file loads today, for an argument its administrator wrote and can see the effect of when testing the command; a bound value comes from the manager, which is why only values are refused — cost if wrong: a batch file sees `C:\Program Files\App\\` for such a literal until the administrator drops the backslash; a later item can refuse it at load with an upgrade note.
- R9 `cmd.exe /c` with a quoted (spaced) script path followed by a spaced value is a known, pre-existing limit (review Minor 2): cmd.exe's own `/c` rule strips the first and last quote of the line when it holds more than two, so the command breaks. No code change; named in the backlog row and the user docs notes (run the `.bat` directly).

## Review Focus
- A batch value with a space and a trailing `\` is refused before the run: `TestBindBatchTrailingBackslashAfterSpace` (scriptargs, every OS) and the `.bat` refusal rows of `TestRealBatchReceivesValues` (Windows CI).
- cmd.exe metacharacters, delimiters and non-ASCII never start the `.bat`: refusal rows of `TestRealBatchReceivesValues`.
- Quotes, backslashes before quotes, trailing backslashes and cmd.exe metacharacters reach an `.exe` unchanged, and the ANSI command line is Go's: `TestRealProgramReceivesValues`.
- Unverified until CI runs: everything in `args_windows_test.go` (compile, vet and lint pass here with `GOOS=windows`).

## Tasks
1. This plan. Commit `docs: plan for backlog 3.135`.
2. `internal/scriptargs`: failing `TestBindBatchTrailingBackslashAfterSpace` (hardening_test.go), then the refusal in `template.go` `bindOne`. Commit `fix(agent): refuse a batch value whose trailing backslash Windows would double`.
3. `internal/agent/checks/plugins/script/args_windows_test.go` (`TestRealBatchReceivesValues`, `TestRealProgramReceivesValues`), `testdata/printargs.c`, `PULSIX_TEST_REQUIRE_GCC` in `.github/workflows/ci.yml`. Commit `test(agent): pass script check values to a real batch file and program on Windows`.
4. Backlog 3.135 done. Commit `docs: backlog 3.135 done`.

# hh — worklog

Tracks implementation progress against [PLAN.md](PLAN.md). Update in the same commit as the work.

## Environment caveat (read first)

This implementation pass runs in a **Linux container** (Go 1.24, no Swift toolchain, no macOS).
Consequences, recorded once here rather than per-task:

- All pure-Go code (engine, history, protocol, server, client, CLI) is **fully tested and
  verified here** — `go vet` + `go test -race` green on Linux.
- The darwin platform layer (`internal/darwin`, cgo) is written behind `darwin && cgo` build
  tags but **cannot be compiled or run in this environment**. Needs a verification pass on a
  real Mac (Phase 0 spike + Phase 1 integration tests are written and ready to run there).
- A small **Linux `/proc` dev sampler** (`internal/linuxproc`) was added so the daemon and the
  Phase 4 end-to-end test run for real in this environment. Dev-only; macOS remains the target.
- The Swift GUI (`gui/`) is written but **cannot be compiled here**; `swift test` / `make app`
  must be run on a Mac.
- launchd install/uninstall logic is pure Go and unit-tested (plist golden file), but the
  live `launchctl` round-trip (Phase 5 acceptance) needs a Mac.

## Tasks

### T0 — Scaffold
- [x] Copy PLAN.md into repo; init `go.mod`; directory layout; `.gitignore`; `Makefile`;
      `main.go` subcommand dispatch skeleton; this WORKLOG.

### T1 — Engine: types, ring, window math (Phase 2)
- [x] `ProcKey` (pid + start token), `ProcSample`, `Sampler` iface, engine `Config`.
- [x] Tick ingestion: ring append, prune beyond max window, per-key meta (name/path cache),
      died detection (returns died keys for history flush), gap-tick flagging.
- [x] Window query: ΔCPU per key, denominator = Σ capped Δwall (excluding first window tick's
      Δwall), CPU% (may exceed 100), mem current/peak/avg, case-insensitive filter before
      ranking, exact top-K sort.
- [x] Table tests: 100%-busy proc ≈ 100%, PID reuse, born mid-window, died mid-window,
      gap tick, window longer than uptime, filter matches non-top-K proc. `-race` clean.

### T2 — Engine: sparklines
- [x] Downsample ring over W into ≤60 buckets (bucket = max(tick, W/60)); avg CPU% and avg
      footprint per bucket; empty buckets are null; computed only for returned rows.
- [x] Tests: bucket math, null buckets across a gap, born/died partial coverage.

### T3 — Protocol types + golden fixtures (Phase 4 contract)
- [x] `internal/protocol`: request/response types, v=1, epoch-seconds timestamps.
- [x] `protocol/fixtures/*.json` request/response pairs; Go round-trip decode/encode tests.

### T4 — Persistence (Phase 3)
- [x] JSONL minute rollups: `proc` catalog rows, `min` rollups (cpuNs, mem avg/peak, samples,
      gap, died), `mark` start/stop; died flush on disappearance; day roll; retention prune.
- [x] Golden-file tests for writer; reader + aggregation for `hh history`; tests.

### T5 — Socket server + Go client (Phase 4)
- [x] Unix socket server: one JSON line per connection, 0600, stale socket cleanup;
      `top` / `status` / `config` commands; version check; error responses.
- [x] Go client; server unit tests over a real unix socket.

### T6 — Daemon + CLI (Phase 4)
- [x] `hh daemon`: config (file + flags), sampler selection per platform, tick loop, history
      recorder wiring, signal handling.
- [x] `hh top` (table + `--json`), `hh status`, `hh history`.
- [x] Linux dev sampler (`/proc`) so the daemon runs here. (Decision recorded in PLAN §10.)
- [x] End-to-end test: build binary, run daemon in temp dir, spawn busy child, assert it
      appears in `hh top`; verify history files written. (Runs on Linux via dev sampler.)

### T7 — darwin platform layer (Phases 0–1; needs Mac verification)
- [x] `internal/darwin`: cgo wrapper — proc_listpids, proc_pid_rusage(RUSAGE_INFO_V4),
      mach_timebase conversion, name/path cache, ESRCH skip / EPERM count.
- [x] `hh spike` subcommand (Phase 0): pid walk success/EPERM/ESRCH split by uid; timebase
      sanity check against a busy loop.
- [x] Darwin-tagged integration test (busy child ΔCPU > 0; raced exit) — ready to run on Mac.
- [ ] **On a Mac:** run spike, record §10 decision (LaunchAgent vs LaunchDaemon), run tests.

### T8 — launchd (Phase 5)
- [x] `hh install` / `hh uninstall`: plist generation (golden test), launchctl bootstrap /
      bootout, log dir setup.
- [ ] **On a Mac:** verify KeepAlive restart after `kill -9`.

### T9 — Swift protocol client (Phase 6a; needs Mac verification)
- [x] `gui/` SwiftPM package; `HHProtocol` target: Codable types + unix-socket transport
      (BSD sockets wrapper; NWConnection decision recorded in PLAN §10) + fixture tests.
- [x] `HHFetch` throwaway CLI target for live daemon smoke test.
- [ ] **On a Mac:** `swift test`, live fetch against running daemon.

### T10 — Swift GUI (Phase 6b; needs Mac verification)
- [x] `HHApp`: window picker (from `config`), debounced filter field, top table with
      sparkline column (Swift Charts), CPU/mem toggle, status footer, daemon-down state,
      2 s polling.
- [x] `make app`: assemble `dist/HH.app` (Info.plist + ad-hoc codesign).
- [ ] **On a Mac:** manual acceptance + screenshot in repo.

### T11 — Polish (Phase 7)
- [x] `hh top --watch`, config file (`config.json`: windows, tick, K, retention).
- [x] Final `make check` green (Go side, Linux); PLAN checkboxes/§10/§11 updated.

## Progress log

- 2026-07-18: T0 scaffold committed. Environment caveat documented above.
- 2026-07-18: T1+T2 engine landed — ring, window math, filter/top-K, gap policy, died
  detection, sparkline downsampling; 18 table tests, `-race` clean. Review nit fixed:
  deterministic tiebreak in mem sort.
- 2026-07-18: T3 protocol types + 6 golden fixtures (top/status/config/errors); round-trip
  tests green. Decision: epoch-seconds timestamps (PLAN §10).
- 2026-07-18: T4 history writer/reader landed — minute rollups, catalog rows, died flush,
  day roll (self-contained files, review fix), retention prune, TopSince reader; golden +
  aggregation tests green. Engine Tick now returns TickInfo{Gap, Died}.
- 2026-07-18: T5 socket server + Go client — one JSON line per connection, stale-socket
  cleanup with live-daemon refusal, 0600 mode, top/status/config, typed errors; tests over
  a real unix socket green.
- 2026-07-18: T6 daemon + CLI landed — config file with defaults/validation, per-platform
  sampler selection, tick loop with graceful shutdown, top/status/history commands; e2e
  test green on Linux (busy child >50% CPU with sparkline; history verified after SIGTERM).
  Review fix: -tick override now reflected in advertised config. Linux /proc dev sampler
  decision recorded in PLAN §10.
- 2026-07-18: T7 darwin cgo layer written — rusage v4 sampler with overflow-safe timebase
  conversion, name/path cache keyed by identity, EPERM/ESRCH handling; `hh spike` (uid-split
  walk + empirical timebase check); darwin-tagged integration tests. Cross-checked with
  GOOS=darwin CGO_ENABLED=0 build; cgo files themselves await a Mac.
- 2026-07-18: T8 launchd install/uninstall — plist golden + XML-escape + label-sanitize
  tests; bootstrap/bootout via launchctl. KeepAlive kill -9 check awaits a Mac.
- 2026-07-18: T9+T10 Swift package written — HHProtocol Codable types (Sendable), BSD-socket
  client (decision in PLAN §10), fixture round-trip tests consuming protocol/fixtures,
  HHFetch smoke CLI, HHApp SwiftUI GUI (config-driven window picker, debounced filter,
  Charts sparklines with null-gap segments, daemon-down state), make app bundling.
  Cannot compile here — swift test / make app await a Mac.
- 2026-07-18: T11 done — --watch and config file had landed with T6; added README, updated
  PLAN §9 phase checkboxes (Phases 2/3/4/7 done; 0/1/5/6a/6b code-complete, Mac-pending),
  final `make check` green (Go side, Linux), gofmt clean.

## Remaining work (requires a Mac)

1. `make build && ./hh spike` — verify timebase ratio ≈1.0 and EPERM coverage; record the
   LaunchAgent-vs-LaunchDaemon answer in PLAN §10/§11.
2. `make check` — runs the darwin-tagged Go integration tests and `swift test`.
3. `./hh install`, `kill -9` the daemon, confirm KeepAlive restarts it.
4. `make app`, manual GUI acceptance (filter, window switch, sparklines, daemon-down state),
   screenshot into the repo.

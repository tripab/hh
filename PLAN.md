# hh — macOS heavy-hitters monitor: implementation plan

Status: **implemented through Phase 7 on the Go side; macOS verification pending** (see
WORKLOG.md — this pass ran in a Linux environment). This file is the source of truth. Update checkboxes, the
Decisions log (§10), and Open questions (§11) as work lands — in the same commit as the change.
(`hh` is a placeholder name; rename freely.)

## 1. Goal

A lightweight background daemon that continuously records per-process CPU and memory usage on
macOS, answering "who were the heavy hitters over the past W" for configurable trailing windows
(default 1 / 5 / 15 min). Three consumers: a CLI, and a native Swift GUI showing top hitters
with per-process trend sparklines, a window-length dropdown, and a free-text process filter.
Personal tool: no signing, notarization, or App Store concerns; ad-hoc codesign only.

Non-goals: Linux/Windows, kernel CPU attribution (`kernel_task`), per-thread breakdowns,
sub-second spike forensics (processes living and dying entirely between two ticks are accepted
losses; anything alive across ≥1 tick is captured, including processes that die mid-window),
trends longer than the largest configured window (v1; see §11).

## 2. Architecture

Two codebases, one contract:

- **Go core** — one multi-call binary:
  - `hh daemon` — sampler + window engine + JSONL history writer + unix-socket query server.
    Runs as a LaunchAgent.
  - `hh top | status | history` — CLI clients over the socket; `history` reads JSONL directly
    and works when the daemon is down.
  - `hh install | uninstall` — LaunchAgent management.
- **Swift GUI** (`gui/`, SwiftPM) — presentation-only client of the same socket protocol.
- **The socket protocol is the boundary.** All ranking, filtering, and downsampling happen in
  the daemon; CLI and GUI only render. Golden request/response fixtures in
  `protocol/fixtures/` are decoded by both the Go and Swift test suites — that is the
  cross-language contract.

Key decisions:

- **All live windows are computed from a raw in-memory ring** spanning the largest configured
  window. At 2 s ticks × 15 min × ~300–500 visible processes ≈ 450 ticks × ~24 B/proc entry ≈
  **well under 20 MB**. Minute rollups are for on-disk history only, never the live query path.
  Every window — and every sparkline — is therefore fresh to the last tick.
- The GUI holds no state the daemon doesn't have; it can be rewritten or discarded without
  touching the core.

## 3. Platform layer (cgo, confined to `internal/darwin`)

- `proc_listpids(PROC_ALL_PIDS, ...)` → pid list (call once with a nil buffer for sizing).
- `proc_pid_rusage(pid, RUSAGE_INFO_V4, ...)` → `ri_user_time`, `ri_system_time`,
  `ri_phys_footprint`, `ri_proc_start_abstime`.
- **Identity key = `(pid, ri_proc_start_abstime)`** — survives PID reuse. Never key by pid alone.
- `proc_name()` / `proc_pidpath()` cached per key on first sight.
- **Timebase:** rusage time fields are Mach absolute-time ticks, not ns. Convert via
  `mach_timebase_info` (numer/denom). Intel is 1/1 — the bug hides there; Apple Silicon is not
  (commonly 125/3). Phase 0 verifies the conversion empirically on the target machine.
- **Memory metric = `ri_phys_footprint`** (what Activity Monitor's "Memory" column shows).
  Not RSS — RSS on macOS is distorted by shared mappings and the compressor.
- Expected per-pid failures, handled every tick without failing the tick: `ESRCH` (raced exit)
  → skip; `EPERM` (likely for other-user processes) → skip + count; pid 0 (`kernel_task`)
  unqueryable → documented limitation.

## 4. Sampling & window engine (pure Go, no cgo)

- `Sampler` interface (`Snapshot() ([]ProcSample, Stats)`) and `Clock` interface so the engine
  is fully unit-testable with fakes. `internal/darwin` implements `Sampler`; tests use a fake.
- Tick default 2 s (configurable 1–5 s). Per tick, append `{key, cpuNsCum, footprint}` per
  process plus the tick's Δwall.
- Window query `(by, W, K, filter)`:
  - Filter first: case-insensitive substring match against name and path, applied **before**
    ranking (so filtering to a process outside the global top-K still returns it).
  - ΔCPU = cum(newest tick in W) − cum(oldest tick in W, or process's first tick if younger).
  - Denominator = Σ per-tick awake Δwall over W, **each tick's Δwall capped at 3× interval**.
  - CPU% may exceed 100 for multithreaded processes — correct, matches `top`.
- **Sparklines:** per returned row, downsample the ring over W into at most 60 buckets
  (bucket width = max(tick interval, W/60)): avg CPU% and avg footprint per bucket. Buckets
  containing no ticks (sleep) are `null`, not zero.
- **Sleep/wake:** a tick whose Δwall exceeds 3× interval is a *gap tick*: flagged, denominator
  capped as above, history **retained** (never reset on wake). Processes burn ~0 CPU while
  asleep, so the approximation error is negligible.
- Memory ranking: current footprint, plus window peak and average reported alongside.
- Exact top-K via sort. No sketches — at this cardinality Space-Saving would be decoration.

## 5. Persistence (history only)

- Minute rollups appended as JSONL to `~/Library/Application Support/hh/history/YYYY-MM-DD.jsonl`.
- Record types: `{"t":"proc"}` catalog row on first sight of a key (key, name, path);
  `{"t":"min"}` rollup (minute ts, key, cpuNs, footprint avg/peak, samples, gap?, died?);
  `{"t":"mark"}` daemon start/stop.
- **Died flush:** when a key disappears from a tick, emit its final partial-minute rollup with
  `died: true`. This is what makes 5/15-min leaderboards include short-lived processes.
- Retention: keep N days (default 7); prune older files at midnight roll.
- Logs to `~/Library/Logs/hh/`.

## 6. Socket API (the cross-language contract)

- Unix socket `~/Library/Application Support/hh/hh.sock`, mode 0600, stale socket cleaned on
  daemon start.
- **Framing: one connection per request.** Client connects, writes one JSON line, reads one
  JSON line, closes. Stateless and trivial in both languages; at ≤1 Hz GUI polling the
  connection overhead is nil.
- Requests carry `{"v":1, "cmd": ...}`:
  - `top {windowS, by: "cpu"|"mem", k, filter?}` → rows of
    `{key, pid, name, path, cpuPct, cpuNs, memBytes, memPeakBytes, memAvgBytes,
    spark: {bucketS, t0, cpuPct: [f64|null], memBytes: [f64|null]}}` + `{generatedAt, windowS,
    epermCount}`.
  - `status` → uptime, tick stats, ring occupancy, EPERM count, config in effect.
  - `config` → configured windows/tick/K (drives the GUI dropdown — the GUI never hardcodes
    window lengths).
- `v` is mandatory; any breaking change bumps it and updates Go types + Swift types + fixtures
  + both test suites in one commit.
- Golden fixtures: `protocol/fixtures/<cmd>_<case>.json` request/response pairs, decoded (and
  round-tripped) by Go tests and by the Swift `HHProtocol` tests.

## 7. CLI

- stdlib `flag`, hand-rolled subcommand dispatch. No CLI frameworks.
- `hh top --window 5m --by cpu -k 10 --filter chrome`, `--json` for machine output,
  `--watch 2s` for live refresh (Phase 7).
- `hh install` writes `~/Library/LaunchAgents/dev.<user>.hh.plist` (RunAtLoad, KeepAlive,
  ProcessType Background) and bootstraps it via `launchctl`; `uninstall` reverses both.

## 8. Swift GUI (`gui/`)

- **SwiftPM package, no `.xcodeproj`** (project files are hostile to agentic editing). Two
  targets:
  - `HHProtocol` — socket client + `Codable` protocol types + fixture-decoding tests.
  - `HHApp` — SwiftUI executable.
- `make app` assembles `dist/HH.app` (binary + minimal Info.plist + ad-hoc `codesign`);
  Xcode remains optional for previews but is never required to build.
- Target macOS 14+; SwiftUI + Swift Charts + Network/Darwin, Apple frameworks only.
- UI, deliberately plain: toolbar with window-length `Picker` (populated from `config`) and
  filter `TextField` (debounced ~300 ms); a `Table` of top hitters — name, pid, CPU%, memory —
  with a sparkline column (Swift Charts `LineMark`, `null` buckets rendered as gaps); a CPU/mem
  sort toggle; footer showing daemon status. Polls `top` every 2 s.
- Unix-socket transport: `NWConnection` with `NWEndpoint.unix(path:)`, falling back to a
  ~50-line BSD-socket wrapper over Darwin if NWConnection's unix support proves finicky —
  decide in Phase 6a and record in §10.
- Daemon-down state: table replaced by "daemon not running — `hh install` to set it up".
  The app never spawns or manages the daemon.

## 9. Phases & acceptance criteria

- [~] **Phase 0 — Spike (½ day).** *(code ready: `hh spike`; run on a Mac pending)* Tiny cgo program: walk all pids; print success/EPERM/ESRCH
  counts split by own-uid vs other; for one target process, print cpu_ns before/after a busy
  loop and verify timebase conversion (delta ≈ wall time of a single-threaded spin). Record in
  §10: is LaunchAgent (own-uid) coverage acceptable, or is a root LaunchDaemon needed?
  Expected: own-uid suffices — user processes are where the interesting hogs are.
- [~] **Phase 1 — Platform layer.** *(written + darwin-tagged tests; Mac run pending)* `internal/darwin` wrapper + darwin-tagged integration test:
  spawn a busy child (`yes > /dev/null`), assert its ΔCPU > 0 across two snapshots; assert
  raced-exit handling by killing a child mid-walk.
- [x] **Phase 2 — Engine.** Ring, window math, filter, top-K, sparkline downsampling, gap
  policy, died detection. Table tests with fake clock/sampler covering: PID reuse, process born
  mid-window, process died mid-window, gap tick, window longer than daemon uptime, filter
  matching a non-top-K process, sparkline null buckets. `-race` clean.
- [x] **Phase 3 — Persistence.** Rollup writer + golden-file tests; died flush; retention
  prune; `hh history` reader.
- [x] **Phase 4 — Socket + CLI.** Protocol types + fixtures; server; Go client; `hh top`/
  `status`. End-to-end test: build binary to temp dir, run `hh daemon --data-dir <tmp>`, query
  `hh top`, assert a spawned busy child appears; kill on cleanup.
- [~] **Phase 5 — launchd.** *(implemented + plist tests; KeepAlive check on a Mac pending)* install/uninstall; verify KeepAlive restart after `kill -9`.
- [~] **Phase 6a — Swift protocol client.** *(written; swift test on a Mac pending)* `HHProtocol`: transport + Codable types; fixture
  tests pass; a throwaway CLI target fetches live `top` from a running daemon.
- [~] **Phase 6b — Swift GUI.** *(written; build + manual acceptance on a Mac pending)* `HHApp` per §8; `make app` produces a launchable bundle;
  manual acceptance (screenshot in repo) incl. filter, window switch, sparklines, daemon-down
  state.
- [x] **Phase 7 — Polish.** *(lipo universal binary deliberately deferred until needed)* `--watch`, history queries with daemon down, config file
  (`~/Library/Application Support/hh/config.json`: windows, tick, K, retention), universal
  binary via `lipo` if a second arch is ever needed.

Each phase lands only with `make check` green and this file updated.

## 10. Decisions log

- 2026-07: Go + hand-rolled cgo shim for the core. gopsutil rejected: its no-cgo darwin path
  shells out to `ps` (fork/exec per tick, RSS not footprint, wrong CPU semantics).
- 2026-07: **Native GUI in Swift from the start** (user decision) — a plain SwiftUI window
  app, not a menu-bar/systray client. Supersedes the earlier "Go systray v1, Swift v2" sketch.
  Consequence: Go core is now **stdlib-only** (systray dependency gone).
- 2026-07: Raw ring serves all live windows and sparklines; rollups are history-only.
  Supersedes the earlier rollup-hybrid sketch — simpler, and single-digit-MB memory makes the
  hybrid pointless.
- 2026-07: Single multi-call Go binary rather than separate daemon/CLI executables.
- 2026-07: SwiftPM + scripted `.app` assembly; no `.xcodeproj` in the repo.
- 2026-07: Deps allowlist — Go: stdlib. Swift: Apple frameworks. Anything else requires an
  entry here first.
- 2026-07: Kernel CPU (`kernel_task`) out of scope.
- 2026-07: Protocol timestamps (`generatedAt`, `t0`) are unix epoch seconds as float64, not
  ISO-8601 strings — decodes trivially and identically in Go and Swift Codable.
- 2026-07: Added `internal/linuxproc`, a /proc-based dev-only Sampler (linux build tag), so
  the daemon and the Phase 4 end-to-end test run in non-macOS development environments.
  Approximations (RSS not footprint, USER_HZ=100) are acceptable there; macOS is the target.
- 2026-07: Swift transport is a ~100-line blocking BSD-socket wrapper over Darwin, not
  NWConnection — one-connection-per-request maps directly onto synchronous socket calls; the
  GUI runs requests off-main. (Closes the Phase 6a open question.)

## 11. Open questions (close in Phases 0–6a)

- Actual EPERM rate for other-user daemons (`mds_stores`, `backupd`) when unprivileged →
  LaunchAgent vs root LaunchDaemon. Expected answer: LaunchAgent.
- Tick default 1 s vs 2 s after measuring real sampler cost on this machine.
- Whether `ri_proc_start_abstime` ever needs interpretation (expected: no — treat as an opaque
  identity token only).
- ~~`NWConnection` unix-socket path vs BSD wrapper on the Swift side (Phase 6a).~~ Answered: BSD wrapper (§10).
- Post-v1: trends beyond the largest window, served from JSONL history (`hh history` already
  reads it; would add a `series` command + GUI range extension). Not scheduled.

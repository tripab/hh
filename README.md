# hh — macOS heavy-hitters monitor

A lightweight background daemon that continuously records per-process CPU and memory usage on
macOS and answers "who were the heavy hitters over the past 1 / 5 / 15 minutes" — via a CLI
and a native SwiftUI app with per-process trend sparklines. See [PLAN.md](PLAN.md) for design
and [WORKLOG.md](WORKLOG.md) for implementation status.

## Quick start (macOS)

```sh
make build          # builds ./hh (Go, stdlib only)
./hh spike          # one-time platform probe: permissions + timebase sanity
./hh install        # installs + starts the LaunchAgent (KeepAlive)
./hh top --window 5m --by cpu -k 10 --filter chrome
./hh top --watch 2s # live view
./hh status
./hh history --since 2h   # reads on-disk rollups; works with the daemon down
make app            # assembles dist/HH.app (SwiftUI GUI)
./hh uninstall
```

Data lives in `~/Library/Application Support/hh/` (socket, `config.json`, `history/*.jsonl`,
7-day retention by default), logs in `~/Library/Logs/hh/`. Optional `config.json`:

```json
{"windowsS": [60, 300, 900], "tickS": 2, "k": 10, "retentionDays": 7}
```

## Notes

- CPU% is averaged over the queried trailing window and may exceed 100 for multithreaded
  processes (same semantics as `top`). Memory is `phys_footprint` — Activity Monitor's
  "Memory" column.
- Identity is `(pid, start-time)`, so PID reuse never merges two processes; processes that
  die mid-window still appear in window leaderboards and on-disk history.
- Everything ranks/filters/downsamples in the daemon; CLI and GUI only render.
- `make check` runs `go vet` + `go test -race` (plus `swift test` on macOS). On Linux the
  daemon runs against a dev-only `/proc` sampler for development and e2e tests.

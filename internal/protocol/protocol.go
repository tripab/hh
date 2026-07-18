// Package protocol defines the socket API types (PLAN §6) — the contract
// shared with the Swift client. Any breaking change bumps Version and updates
// Go types + Swift types + protocol/fixtures + both test suites in one commit.
//
// Timestamps are unix epoch seconds as float64 ("generatedAt", "t0"): trivial
// and unambiguous to decode in both Go and Swift (no ISO-8601 fractional-
// seconds pitfalls).
package protocol

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/tripab/hh/internal/engine"
)

const Version = 1

// Request is the single JSON line a client writes per connection.
type Request struct {
	V       int    `json:"v"`
	Cmd     string `json:"cmd"` // "top" | "status" | "config"
	WindowS int    `json:"windowS,omitempty"`
	By      string `json:"by,omitempty"` // "cpu" | "mem"
	K       int    `json:"k,omitempty"`
	Filter  string `json:"filter,omitempty"`
}

// Spark is a downsampled trend; null entries are buckets with no samples.
type Spark struct {
	BucketS  float64    `json:"bucketS"`
	T0       float64    `json:"t0"` // epoch seconds
	CPUPct   []*float64 `json:"cpuPct"`
	MemBytes []*float64 `json:"memBytes"`
}

type TopRow struct {
	Key          string  `json:"key"` // "pid:start", opaque identity token
	Pid          int32   `json:"pid"`
	Name         string  `json:"name"`
	Path         string  `json:"path"`
	CPUPct       float64 `json:"cpuPct"`
	CPUNs        uint64  `json:"cpuNs"`
	MemBytes     uint64  `json:"memBytes"`
	MemPeakBytes uint64  `json:"memPeakBytes"`
	MemAvgBytes  uint64  `json:"memAvgBytes"`
	Spark        Spark   `json:"spark"`
}

type TopResponse struct {
	V           int      `json:"v"`
	GeneratedAt float64  `json:"generatedAt"` // epoch seconds
	WindowS     int      `json:"windowS"`
	EPermCount  uint64   `json:"epermCount"`
	Rows        []TopRow `json:"rows"`
}

type StatusResponse struct {
	V          int     `json:"v"`
	UptimeS    float64 `json:"uptimeS"`
	TickS      float64 `json:"tickS"`
	Ticks      uint64  `json:"ticks"`
	Gaps       uint64  `json:"gaps"`
	RingTicks  int     `json:"ringTicks"`
	Procs      int     `json:"procs"`
	EPermCount uint64  `json:"epermCount"`
	LastTickAt float64 `json:"lastTickAt"` // epoch seconds; 0 if no tick yet
	Config     Config  `json:"config"`
}

// Config drives client UI (the GUI window dropdown) — clients never hardcode
// window lengths.
type Config struct {
	WindowsS []int   `json:"windowsS"`
	TickS    float64 `json:"tickS"`
	K        int     `json:"k"`
}

type ConfigResponse struct {
	V int `json:"v"`
	Config
}

type ErrorResponse struct {
	V     int    `json:"v"`
	Error string `json:"error"`
}

// Epoch converts a time to protocol epoch seconds; zero time maps to 0.
func Epoch(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.UnixNano()) / 1e9
}

// TopFromResult converts an engine result to the wire shape.
func TopFromResult(r engine.Result) TopResponse {
	resp := TopResponse{
		V:           Version,
		GeneratedAt: Epoch(r.GeneratedAt),
		WindowS:     int(r.Window / time.Second),
		EPermCount:  r.EPermCount,
		Rows:        make([]TopRow, len(r.Rows)),
	}
	for i, row := range r.Rows {
		resp.Rows[i] = TopRow{
			Key:          row.Key.String(),
			Pid:          row.Key.Pid,
			Name:         row.Name,
			Path:         row.Path,
			CPUPct:       row.CPUPct,
			CPUNs:        row.CPUNs,
			MemBytes:     row.MemBytes,
			MemPeakBytes: row.MemPeakBytes,
			MemAvgBytes:  row.MemAvgBytes,
			Spark: Spark{
				BucketS:  row.Spark.BucketS,
				T0:       Epoch(row.Spark.T0),
				CPUPct:   row.Spark.CPUPct,
				MemBytes: row.Spark.MemBytes,
			},
		}
	}
	return resp
}

// DecodeResponseFor unmarshals raw into the typed response for cmd, or into
// ErrorResponse if the payload carries an "error" field.
func DecodeResponseFor(cmd string, raw []byte) (any, error) {
	var probe struct {
		Error *string `json:"error"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, err
	}
	if probe.Error != nil {
		var e ErrorResponse
		err := json.Unmarshal(raw, &e)
		return e, err
	}
	switch cmd {
	case "top":
		var r TopResponse
		err := json.Unmarshal(raw, &r)
		return r, err
	case "status":
		var r StatusResponse
		err := json.Unmarshal(raw, &r)
		return r, err
	case "config":
		var r ConfigResponse
		err := json.Unmarshal(raw, &r)
		return r, err
	}
	return nil, fmt.Errorf("unknown cmd %q", cmd)
}

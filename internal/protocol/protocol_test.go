package protocol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tripab/hh/internal/engine"
)

// fixturesDir locates protocol/fixtures relative to this package.
const fixturesDir = "../../protocol/fixtures"

// jsonEqual compares two JSON documents structurally (number/whitespace
// normalization included).
func jsonEqual(t *testing.T, a, b []byte) bool {
	t.Helper()
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		t.Fatalf("bad json: %v\n%s", err, a)
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		t.Fatalf("bad json: %v\n%s", err, b)
	}
	return reflect.DeepEqual(va, vb)
}

// TestFixturesRoundTrip is the Go half of the cross-language contract: every
// fixture request decodes into Request and re-encodes to the identical JSON;
// every response decodes into its typed struct and re-encodes identically.
// Any field the types fail to carry shows up as a diff.
func TestFixturesRoundTrip(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(fixturesDir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures found in %s (err=%v)", fixturesDir, err)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var pair struct {
				Request  json.RawMessage `json:"request"`
				Response json.RawMessage `json:"response"`
			}
			if err := json.Unmarshal(raw, &pair); err != nil {
				t.Fatal(err)
			}

			var req Request
			if err := json.Unmarshal(pair.Request, &req); err != nil {
				t.Fatalf("request decode: %v", err)
			}
			reenc, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			if !jsonEqual(t, pair.Request, reenc) {
				t.Errorf("request round-trip mismatch:\n in: %s\nout: %s", pair.Request, reenc)
			}

			resp, err := DecodeResponseFor(req.Cmd, pair.Response)
			if err != nil {
				t.Fatalf("response decode: %v", err)
			}
			reenc, err = json.Marshal(resp)
			if err != nil {
				t.Fatal(err)
			}
			if !jsonEqual(t, pair.Response, reenc) {
				t.Errorf("response round-trip mismatch:\n in: %s\nout: %s", pair.Response, reenc)
			}
		})
	}
}

func TestTopFromResult(t *testing.T) {
	at := time.Date(2026, 7, 18, 12, 0, 0, 500e6, time.UTC)
	v := 42.0
	r := engine.Result{
		GeneratedAt: at,
		Window:      time.Minute,
		EPermCount:  3,
		Rows: []engine.Row{{
			Key:  engine.ProcKey{Pid: 7, Start: 9},
			Name: "x", Path: "/x",
			CPUPct: 12.5, CPUNs: 7,
			MemBytes: 1, MemPeakBytes: 2, MemAvgBytes: 1,
			Spark: engine.Spark{BucketS: 2, T0: at.Add(-time.Minute), CPUPct: []*float64{nil, &v}, MemBytes: []*float64{&v, nil}},
		}},
	}
	got := TopFromResult(r)
	if got.V != 1 || got.WindowS != 60 || got.EPermCount != 3 {
		t.Fatalf("header: %+v", got)
	}
	row := got.Rows[0]
	if row.Key != "7:9" || row.Pid != 7 {
		t.Fatalf("key/pid: %+v", row)
	}
	if row.Spark.T0 >= got.GeneratedAt || got.GeneratedAt != Epoch(at) {
		t.Fatalf("timestamps: t0=%v gen=%v", row.Spark.T0, got.GeneratedAt)
	}
	if row.Spark.CPUPct[0] != nil || *row.Spark.CPUPct[1] != 42 {
		t.Fatal("spark nulls not preserved")
	}
}

func TestEpochZero(t *testing.T) {
	if Epoch(time.Time{}) != 0 {
		t.Fatal("zero time should map to 0")
	}
}

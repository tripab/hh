package history

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tripab/hh/internal/engine"
)

var base = time.Date(2026, 7, 18, 12, 0, 0, 0, time.UTC)

const tick = 2 * time.Second

func sample(pid int32, name string, cpuNs, mem uint64) engine.ProcSample {
	return engine.ProcSample{
		Key: engine.ProcKey{Pid: pid, Start: 1}, Name: name, Path: "/bin/" + name,
		CPUNs: cpuNs, MemBytes: mem,
	}
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// TestWriterGolden drives two minutes of ticks through the recorder and
// compares the file byte-for-byte against the expected JSONL.
func TestWriterGolden(t *testing.T) {
	dir := t.TempDir()
	r, err := OpenRecorder(dir, 7, base)
	if err != nil {
		t.Fatal(err)
	}
	// Minute 1: proc A burns 1s CPU/tick over 30 ticks at 100 MB.
	// Minute 2: one more tick, then Close flushes the partial minute.
	at := base
	for i := 0; i < 31; i++ {
		s := []engine.ProcSample{sample(10, "spin", uint64(i)*1e9, 100<<20)}
		if err := r.RecordTick(at, s, engine.TickInfo{}); err != nil {
			t.Fatal(err)
		}
		at = at.Add(tick)
	}
	if err := r.Close(at); err != nil {
		t.Fatal(err)
	}

	got := readLines(t, filepath.Join(dir, "2026-07-18.jsonl"))
	want := []string{
		`{"t":"mark","ts":1784376000,"ev":"start"}`,
		`{"t":"proc","key":"10:1","pid":10,"name":"spin","path":"/bin/spin"}`,
		// minute 1: ticks at :00..:58 (30 samples), ΔCPU = 29 s
		`{"t":"min","ts":1784376000,"key":"10:1","cpuNs":29000000000,"memAvg":104857600,"memPeak":104857600,"samples":30}`,
		// partial minute 2: single tick, base carried from minute 1 → Δ = 1 s
		`{"t":"min","ts":1784376060,"key":"10:1","cpuNs":1000000000,"memAvg":104857600,"memPeak":104857600,"samples":1}`,
		`{"t":"mark","ts":1784376062,"ev":"stop"}`,
	}
	if len(got) != len(want) {
		t.Fatalf("lines = %d, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d:\n got %s\nwant %s", i, got[i], want[i])
		}
	}
}

func TestDiedFlushEmitsPartialMinute(t *testing.T) {
	dir := t.TempDir()
	r, err := OpenRecorder(dir, 7, base)
	if err != nil {
		t.Fatal(err)
	}
	at := base
	// Short-lived proc: alive ticks 0-4, gone at tick 5 (mid-minute).
	for i := 0; i < 10; i++ {
		var s []engine.ProcSample
		info := engine.TickInfo{}
		s = append(s, sample(1, "long", uint64(i)*1e8, 1<<20))
		if i < 5 {
			s = append(s, sample(99, "brief", uint64(i)*2e9, 500<<20))
		} else if i == 5 {
			info.Died = []engine.DiedProc{{Key: engine.ProcKey{Pid: 99, Start: 1}}}
		}
		if err := r.RecordTick(at, s, info); err != nil {
			t.Fatal(err)
		}
		at = at.Add(tick)
	}
	if err := r.Close(at); err != nil {
		t.Fatal(err)
	}
	lines := readLines(t, filepath.Join(dir, "2026-07-18.jsonl"))
	var diedLine string
	for _, l := range lines {
		if strings.Contains(l, `"died":true`) {
			diedLine = l
		}
	}
	if diedLine == "" {
		t.Fatalf("no died rollup found:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.Contains(diedLine, `"key":"99:1"`) ||
		!strings.Contains(diedLine, `"cpuNs":8000000000`) || // 4 ticks × 2 s
		!strings.Contains(diedLine, `"samples":5`) {
		t.Fatalf("died rollup wrong: %s", diedLine)
	}
}

func TestDayRollAndRetention(t *testing.T) {
	dir := t.TempDir()
	// Pre-create an ancient file that must be pruned.
	old := filepath.Join(dir, "2026-07-01.jsonl")
	if err := os.WriteFile(old, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	nearMidnight := time.Date(2026, 7, 18, 23, 59, 30, 0, time.UTC)
	r, err := OpenRecorder(dir, 7, nearMidnight)
	if err != nil {
		t.Fatal(err)
	}
	at := nearMidnight
	for i := 0; i < 60; i++ { // crosses midnight
		s := []engine.ProcSample{sample(1, "spin", uint64(i)*1e9, 1<<20)}
		if err := r.RecordTick(at, s, engine.TickInfo{}); err != nil {
			t.Fatal(err)
		}
		at = at.Add(tick)
	}
	if err := r.Close(at); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("retention prune did not remove 17-day-old file")
	}
	day2 := filepath.Join(dir, "2026-07-19.jsonl")
	lines := readLines(t, day2)
	// New day file must be self-contained: catalog row precedes rollups.
	var sawProc bool
	for _, l := range lines {
		if strings.Contains(l, `"t":"proc"`) {
			sawProc = true
		}
		if strings.Contains(l, `"t":"min"`) && !sawProc {
			t.Fatalf("min before proc catalog row in new day file:\n%s", strings.Join(lines, "\n"))
		}
	}
	if !sawProc {
		t.Fatalf("no catalog row in new day file:\n%s", strings.Join(lines, "\n"))
	}
}

func TestGapFlagPropagates(t *testing.T) {
	dir := t.TempDir()
	r, _ := OpenRecorder(dir, 0, base)
	s := []engine.ProcSample{sample(1, "x", 0, 1)}
	r.RecordTick(base, s, engine.TickInfo{})
	r.RecordTick(base.Add(40*time.Second), s, engine.TickInfo{Gap: true})
	r.Close(base.Add(41 * time.Second))
	lines := readLines(t, filepath.Join(dir, "2026-07-18.jsonl"))
	found := false
	for _, l := range lines {
		if strings.Contains(l, `"t":"min"`) && strings.Contains(l, `"gap":true`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("gap flag missing:\n%s", strings.Join(lines, "\n"))
	}
}

func TestTopSinceAggregation(t *testing.T) {
	dir := t.TempDir()
	r, err := OpenRecorder(dir, 7, base)
	if err != nil {
		t.Fatal(err)
	}
	at := base
	for i := 0; i < 91; i++ { // three minutes
		s := []engine.ProcSample{
			sample(1, "hog", uint64(i)*2e9, 200<<20),  // 1 core
			sample(2, "meek", uint64(i)*1e8, 900<<20), // 0.05 core, big mem
		}
		if err := r.RecordTick(at, s, engine.TickInfo{}); err != nil {
			t.Fatal(err)
		}
		at = at.Add(tick)
	}
	if err := r.Close(at); err != nil {
		t.Fatal(err)
	}

	rows, err := TopSince(dir, base, base.Add(time.Hour), "cpu", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Name != "hog" {
		t.Fatalf("cpu ranking wrong: %+v", rows)
	}
	// 90 tick intervals × 2e9 ns/tick = 180 s of CPU.
	if got := rows[0].CPUNs; got != 180e9 {
		t.Fatalf("hog cpuNs = %d, want 180e9", got)
	}
	if rows[0].Minutes != 4 { // :00, :01, :02 + partial :03 flushed by Close
		t.Fatalf("minutes = %d, want 4", rows[0].Minutes)
	}

	rows, err = TopSince(dir, base, base.Add(time.Hour), "mem", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Name != "meek" || rows[0].MemPeak != 900<<20 {
		t.Fatalf("mem ranking wrong: %+v", rows)
	}

	// Range excluding everything → no rows.
	rows, err = TopSince(dir, base.Add(-2*time.Hour), base.Add(-time.Hour), "cpu", 10)
	if err != nil || len(rows) != 0 {
		t.Fatalf("out-of-range rows = %+v (err %v)", rows, err)
	}
}

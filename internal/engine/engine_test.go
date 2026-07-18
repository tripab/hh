package engine

import (
	"math"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 7, 18, 12, 0, 0, 0, time.UTC)

const tick = 2 * time.Second

func newTestEngine() *Engine {
	return New(Config{Tick: tick, MaxWindow: 15 * time.Minute, GapFactor: 3})
}

// feed advances the engine n ticks at the standard interval, calling gen(i)
// for each tick's samples. Tick 0 is at start.
func feed(e *Engine, start time.Time, n int, gen func(i int) []ProcSample) time.Time {
	at := start
	for i := 0; i < n; i++ {
		e.Tick(at, gen(i), SampleStats{})
		at = at.Add(tick)
	}
	return at.Add(-tick) // time of last tick
}

// busy returns a sample for a process burning `frac` of one core.
func busy(key ProcKey, name string, frac float64, i int) ProcSample {
	return ProcSample{
		Key: key, Name: name, Path: "/bin/" + name,
		CPUNs:    uint64(float64(i) * frac * float64(tick.Nanoseconds())),
		MemBytes: 100 << 20,
	}
}

func approx(t *testing.T, got, want, tol float64, what string) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %v, want %v ±%v", what, got, want, tol)
	}
}

func TestBusyProcessNear100Pct(t *testing.T) {
	e := newTestEngine()
	k1 := ProcKey{Pid: 100, Start: 1}
	k2 := ProcKey{Pid: 200, Start: 1}
	feed(e, t0, 31, func(i int) []ProcSample {
		return []ProcSample{
			busy(k1, "spin", 1.0, i),
			busy(k2, "idle", 0.0, i),
		}
	})
	res := e.Top(Query{Window: time.Minute, By: "cpu", K: 10})
	if len(res.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(res.Rows))
	}
	if res.Rows[0].Name != "spin" {
		t.Fatalf("top row = %q, want spin", res.Rows[0].Name)
	}
	approx(t, res.Rows[0].CPUPct, 100, 0.01, "spin CPU%")
	approx(t, res.Rows[1].CPUPct, 0, 0.01, "idle CPU%")
}

func TestMultithreadedCanExceed100Pct(t *testing.T) {
	e := newTestEngine()
	k := ProcKey{Pid: 100, Start: 1}
	feed(e, t0, 31, func(i int) []ProcSample {
		return []ProcSample{busy(k, "many", 3.5, i)}
	})
	res := e.Top(Query{Window: time.Minute})
	approx(t, res.Rows[0].CPUPct, 350, 0.01, "CPU%")
}

func TestPidReuseIsTwoKeys(t *testing.T) {
	e := newTestEngine()
	old := ProcKey{Pid: 100, Start: 1}
	reused := ProcKey{Pid: 100, Start: 99}
	feed(e, t0, 20, func(i int) []ProcSample {
		if i < 10 {
			return []ProcSample{busy(old, "first", 1.0, i)}
		}
		return []ProcSample{busy(reused, "second", 0.5, i-10)}
	})
	res := e.Top(Query{Window: time.Minute, K: 10})
	if len(res.Rows) != 2 {
		t.Fatalf("rows = %d, want 2 (pid reuse must not merge)", len(res.Rows))
	}
	names := map[string]bool{res.Rows[0].Name: true, res.Rows[1].Name: true}
	if !names["first"] || !names["second"] {
		t.Fatalf("got rows %v, want first+second", names)
	}
}

func TestBornMidWindow(t *testing.T) {
	e := newTestEngine()
	kOld := ProcKey{Pid: 1, Start: 1}
	kNew := ProcKey{Pid: 2, Start: 2}
	// 31 ticks; newcomer appears at tick 16 (halfway), burning a full core.
	feed(e, t0, 31, func(i int) []ProcSample {
		s := []ProcSample{busy(kOld, "old", 0.1, i)}
		if i >= 16 {
			s = append(s, busy(kNew, "young", 1.0, i-16))
		}
		return s
	})
	res := e.Top(Query{Window: time.Minute})
	if res.Rows[0].Name != "young" {
		t.Fatalf("top = %q, want young", res.Rows[0].Name)
	}
	// ΔCPU counted from its first tick (14 ticks × 2 s = 28 s); denominator
	// is the whole window's wall time (29 inter-tick spans × 2 s = 58 s), so
	// a half-window process at 100% averages ~half over the window.
	approx(t, res.Rows[0].CPUPct, 100*28.0/58.0, 0.01, "young CPU%")
}

func TestDiedMidWindowStillRankedAndReported(t *testing.T) {
	e := newTestEngine()
	kHog := ProcKey{Pid: 1, Start: 1}
	kBg := ProcKey{Pid: 2, Start: 2}
	var died []DiedProc
	at := t0
	for i := 0; i < 31; i++ {
		var s []ProcSample
		s = append(s, busy(kBg, "bg", 0.05, i))
		if i < 15 {
			s = append(s, busy(kHog, "hog", 2.0, i))
		}
		d := e.Tick(at, s, SampleStats{})
		died = append(died, d.Died...)
		at = at.Add(tick)
	}
	if len(died) != 1 || died[0].Key != kHog {
		t.Fatalf("died = %+v, want exactly hog once", died)
	}
	if died[0].Name != "hog" || died[0].CPUNs == 0 {
		t.Fatalf("died flush lacks meta/cum: %+v", died[0])
	}
	res := e.Top(Query{Window: time.Minute})
	if res.Rows[0].Name != "hog" {
		t.Fatalf("top = %q, want hog (dead but heavy in-window)", res.Rows[0].Name)
	}
}

func TestGapTickCappedDenominatorAndFlag(t *testing.T) {
	e := newTestEngine()
	k := ProcKey{Pid: 1, Start: 1}
	// 10 normal ticks, then the machine sleeps 5 minutes, then 10 more.
	at := t0
	cum := uint64(0)
	for i := 0; i < 20; i++ {
		if i > 0 {
			if i == 10 {
				at = at.Add(5 * time.Minute)
			} else {
				at = at.Add(tick)
			}
			// burns a full core only while awake ticks pass
			if i != 10 {
				cum += uint64(tick.Nanoseconds())
			}
		}
		e.Tick(at, []ProcSample{{Key: k, Name: "spin", CPUNs: cum, MemBytes: 1}}, SampleStats{})
	}
	if e.Status().GapCount != 1 {
		t.Fatalf("gapCount = %d, want 1", e.Status().GapCount)
	}
	res := e.Top(Query{Window: 15 * time.Minute})
	// Denominator: 18 awake ticks ×2s + gap capped at 6s = 42s.
	// ΔCPU = 18 ticks ×2s = 36s → ~85.7%, far from the ~10% an uncapped
	// denominator (336s) would give.
	approx(t, res.Rows[0].CPUPct, 100*36.0/42.0, 0.5, "CPU% with capped gap")
}

func TestWindowLongerThanUptime(t *testing.T) {
	e := newTestEngine()
	k := ProcKey{Pid: 1, Start: 1}
	feed(e, t0, 5, func(i int) []ProcSample {
		return []ProcSample{busy(k, "spin", 1.0, i)}
	})
	res := e.Top(Query{Window: 15 * time.Minute})
	approx(t, res.Rows[0].CPUPct, 100, 0.01, "CPU% over short uptime")
}

func TestFilterFindsNonTopKAndAppliesBeforeRanking(t *testing.T) {
	e := newTestEngine()
	feed(e, t0, 11, func(i int) []ProcSample {
		s := make([]ProcSample, 0, 6)
		for p := 0; p < 5; p++ {
			s = append(s, busy(ProcKey{Pid: int32(100 + p), Start: 1}, "hog", 1.0, i))
		}
		s = append(s, busy(ProcKey{Pid: 999, Start: 1}, "Quiet", 0.01, i))
		return s
	})
	// K=3 without filter: quiet is far outside top-K.
	res := e.Top(Query{Window: time.Minute, K: 3})
	for _, r := range res.Rows {
		if r.Name == "Quiet" {
			t.Fatal("quiet should not be in unfiltered top-3")
		}
	}
	// Case-insensitive filter returns it anyway.
	res = e.Top(Query{Window: time.Minute, K: 3, Filter: "quiet"})
	if len(res.Rows) != 1 || res.Rows[0].Name != "Quiet" {
		t.Fatalf("filtered rows = %+v, want just Quiet", res.Rows)
	}
	// Filter also matches path.
	res = e.Top(Query{Window: time.Minute, K: 3, Filter: "/bin/quiet"})
	if len(res.Rows) != 1 {
		t.Fatalf("path filter rows = %d, want 1", len(res.Rows))
	}
}

func TestMemRankingAndAggregates(t *testing.T) {
	e := newTestEngine()
	kA := ProcKey{Pid: 1, Start: 1}
	kB := ProcKey{Pid: 2, Start: 1}
	feed(e, t0, 4, func(i int) []ProcSample {
		return []ProcSample{
			// A: growing footprint 100,200,300,400 MB
			{Key: kA, Name: "grower", CPUNs: 0, MemBytes: uint64(i+1) * 100 << 20},
			// B: steady 250 MB, some CPU
			{Key: kB, Name: "steady", CPUNs: uint64(i) * 1e9, MemBytes: 250 << 20},
		}
	})
	res := e.Top(Query{Window: time.Minute, By: "mem"})
	if res.Rows[0].Name != "grower" {
		t.Fatalf("mem top = %q, want grower (current 400MB)", res.Rows[0].Name)
	}
	r := res.Rows[0]
	if r.MemBytes != 400<<20 || r.MemPeakBytes != 400<<20 || r.MemAvgBytes != 250<<20 {
		t.Fatalf("mem cur/peak/avg = %d/%d/%d, want 400/400/250 MB",
			r.MemBytes>>20, r.MemPeakBytes>>20, r.MemAvgBytes>>20)
	}
}

func TestRingPrunesToMaxWindow(t *testing.T) {
	e := New(Config{Tick: tick, MaxWindow: time.Minute, GapFactor: 3})
	k := ProcKey{Pid: 1, Start: 1}
	dead := ProcKey{Pid: 2, Start: 1}
	feed(e, t0, 100, func(i int) []ProcSample {
		s := []ProcSample{busy(k, "spin", 1.0, i)}
		if i < 3 {
			s = append(s, busy(dead, "gone", 1.0, i))
		}
		return s
	})
	st := e.Status()
	if st.RingTicks > 32 {
		t.Fatalf("ring = %d ticks, want ≈31 (1 min at 2 s)", st.RingTicks)
	}
	if st.Procs != 1 {
		t.Fatalf("meta procs = %d, want 1 (gone proc pruned with its ticks)", st.Procs)
	}
}

func TestEmptyEngineAndUnknownWindow(t *testing.T) {
	e := newTestEngine()
	res := e.Top(Query{Window: time.Minute})
	if len(res.Rows) != 0 {
		t.Fatalf("rows on empty engine = %d", len(res.Rows))
	}
}

func TestKeyStringRoundTrip(t *testing.T) {
	k := ProcKey{Pid: 4242, Start: 987654321012345}
	got, err := ParseKey(k.String())
	if err != nil || got != k {
		t.Fatalf("round trip %v -> %v (%v)", k, got, err)
	}
	for _, bad := range []string{"", "12", "x:1", "1:x", "1:"} {
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("ParseKey(%q) accepted", bad)
		}
	}
}

func TestConcurrentTickAndTop(t *testing.T) {
	e := newTestEngine()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		at := t0
		for i := 0; i < 500; i++ {
			e.Tick(at, []ProcSample{busy(ProcKey{Pid: int32(i % 7), Start: 1}, "p", 1.0, i)}, SampleStats{})
			at = at.Add(tick)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 500; i++ {
			e.Top(Query{Window: time.Minute, K: 5})
			e.Status()
		}
	}()
	wg.Wait()
}

// --- sparkline tests (T2) ---

func TestSparkBucketMathShortWindow(t *testing.T) {
	e := newTestEngine()
	k := ProcKey{Pid: 1, Start: 1}
	last := feed(e, t0, 31, func(i int) []ProcSample {
		return []ProcSample{busy(k, "spin", 1.0, i)}
	})
	res := e.Top(Query{Window: time.Minute})
	sp := res.Rows[0].Spark
	// W/60 = 1s < tick → bucket width = tick = 2s → 30 buckets.
	if sp.BucketS != 2 || len(sp.CPUPct) != 30 || len(sp.MemBytes) != 30 {
		t.Fatalf("bucketS=%v n=%d/%d, want 2s and 30 buckets", sp.BucketS, len(sp.CPUPct), len(sp.MemBytes))
	}
	if !sp.T0.Equal(last.Add(-time.Minute)) {
		t.Fatalf("t0 = %v, want newest-1m", sp.T0)
	}
	// Leading edge: bucket 0 covers (t0, t0+2s) which contains no tick, and
	// the first window tick is the CPU baseline (no delta), so up to two
	// leading CPU buckets and one mem bucket are null. Everything after
	// must be a value, CPU ≈100%.
	for i, v := range sp.CPUPct {
		if i < 2 {
			continue
		}
		if v == nil {
			t.Fatalf("cpu bucket %d nil, want value", i)
		}
		approx(t, *v, 100, 0.01, "spark bucket")
	}
	if sp.CPUPct[0] != nil {
		t.Fatal("cpu bucket 0 should be null (no tick falls in it)")
	}
	for i, v := range sp.MemBytes {
		if i >= 1 && v == nil {
			t.Fatalf("mem bucket %d nil", i)
		}
	}
}

func TestSparkAtMost60Buckets(t *testing.T) {
	e := newTestEngine()
	k := ProcKey{Pid: 1, Start: 1}
	feed(e, t0, 451, func(i int) []ProcSample { // 15 min of ticks
		return []ProcSample{busy(k, "spin", 1.0, i)}
	})
	res := e.Top(Query{Window: 15 * time.Minute})
	sp := res.Rows[0].Spark
	if len(sp.CPUPct) > maxSparkBuckets {
		t.Fatalf("buckets = %d, want ≤ %d", len(sp.CPUPct), maxSparkBuckets)
	}
	if sp.BucketS != 15.0 {
		t.Fatalf("bucketS = %v, want 15 (900s/60)", sp.BucketS)
	}
}

func TestSparkNullBucketsDuringSleep(t *testing.T) {
	e := newTestEngine()
	k := ProcKey{Pid: 1, Start: 1}
	// 5 ticks, 40s sleep, 5 ticks; query 1 min window → middle buckets empty.
	at := t0
	cum := uint64(0)
	for i := 0; i < 10; i++ {
		if i > 0 {
			if i == 5 {
				at = at.Add(40 * time.Second)
			} else {
				at = at.Add(tick)
				cum += uint64(tick.Nanoseconds())
			}
		}
		e.Tick(at, []ProcSample{{Key: k, Name: "spin", CPUNs: cum, MemBytes: 1}}, SampleStats{})
	}
	res := e.Top(Query{Window: time.Minute})
	sp := res.Rows[0].Spark
	var nulls, vals int
	for _, v := range sp.MemBytes {
		if v == nil {
			nulls++
		} else {
			vals++
		}
	}
	if nulls == 0 {
		t.Fatal("expected null buckets across the sleep, got none")
	}
	if vals == 0 {
		t.Fatal("expected some non-null buckets")
	}
}

func TestSparkAbsentProcessNullBuckets(t *testing.T) {
	e := newTestEngine()
	kFull := ProcKey{Pid: 1, Start: 1}
	kLate := ProcKey{Pid: 2, Start: 2}
	feed(e, t0, 31, func(i int) []ProcSample {
		s := []ProcSample{busy(kFull, "full", 0.5, i)}
		if i >= 20 {
			s = append(s, busy(kLate, "late", 1.0, i-20))
		}
		return s
	})
	res := e.Top(Query{Window: time.Minute, K: 10})
	var late *Row
	for i := range res.Rows {
		if res.Rows[i].Name == "late" {
			late = &res.Rows[i]
		}
	}
	if late == nil {
		t.Fatal("late row missing")
	}
	if late.Spark.MemBytes[0] != nil {
		t.Fatal("late proc should have null buckets before birth")
	}
	if late.Spark.MemBytes[len(late.Spark.MemBytes)-1] == nil {
		t.Fatal("late proc should have values in trailing buckets")
	}
}

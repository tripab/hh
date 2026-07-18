// Package engine implements the in-memory sampling ring and trailing-window
// queries (PLAN §4). It is pure Go and platform-independent: samplers feed
// ticks in, queries come out. All ranking, filtering, and sparkline
// downsampling live here — clients only render.
package engine

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProcKey identifies a process across PID reuse: pid plus an opaque
// start-time token (ri_proc_start_abstime on darwin, starttime on linux).
type ProcKey struct {
	Pid   int32
	Start uint64
}

func (k ProcKey) String() string {
	return strconv.FormatInt(int64(k.Pid), 10) + ":" + strconv.FormatUint(k.Start, 10)
}

// ParseKey parses the "pid:start" form produced by ProcKey.String.
func ParseKey(s string) (ProcKey, error) {
	i := strings.IndexByte(s, ':')
	if i < 0 {
		return ProcKey{}, fmt.Errorf("bad key %q", s)
	}
	pid, err := strconv.ParseInt(s[:i], 10, 32)
	if err != nil {
		return ProcKey{}, fmt.Errorf("bad key %q: %v", s, err)
	}
	start, err := strconv.ParseUint(s[i+1:], 10, 64)
	if err != nil {
		return ProcKey{}, fmt.Errorf("bad key %q: %v", s, err)
	}
	return ProcKey{Pid: int32(pid), Start: start}, nil
}

// ProcSample is one process observation within a snapshot. CPUNs is
// cumulative user+system CPU time in nanoseconds since process start;
// MemBytes is the physical footprint.
type ProcSample struct {
	Key      ProcKey
	Name     string
	Path     string
	CPUNs    uint64
	MemBytes uint64
}

// SampleStats reports per-snapshot walk outcomes.
type SampleStats struct {
	Total int // pids listed
	EPerm int // pids skipped for permissions
	ESrch int // pids that exited mid-walk
}

// Sampler produces one snapshot of all visible processes.
type Sampler interface {
	Snapshot() ([]ProcSample, SampleStats, error)
}

// Config controls ring geometry and gap policy.
type Config struct {
	Tick      time.Duration // sampling interval
	MaxWindow time.Duration // largest queryable window; bounds the ring
	GapFactor float64       // a tick whose Δwall exceeds GapFactor×Tick is a gap tick
}

func (c Config) gapLimit() time.Duration {
	f := c.GapFactor
	if f <= 0 {
		f = 3
	}
	return time.Duration(float64(c.Tick) * f)
}

// DiedProc reports a process that vanished between two ticks, with its
// last observed cumulative values (for the history died-flush).
type DiedProc struct {
	Key      ProcKey
	Name     string
	Path     string
	CPUNs    uint64
	MemBytes uint64
	LastSeen time.Time
}

type procPoint struct {
	cpuNs uint64
	mem   uint64
}

type tickRec struct {
	at    time.Time
	dWall time.Duration // wall time since previous tick; 0 for the first tick
	gap   bool
	procs map[ProcKey]procPoint
}

type procMeta struct {
	name     string
	path     string
	lastSeen time.Time
}

// Engine ingests ticks and answers window queries. Safe for concurrent use.
type Engine struct {
	mu    sync.Mutex
	cfg   Config
	ticks []tickRec // oldest first; pruned to MaxWindow
	meta  map[ProcKey]*procMeta

	started    time.Time
	tickCount  uint64
	gapCount   uint64
	epermTotal uint64
	lastStats  SampleStats
}

func New(cfg Config) *Engine {
	return &Engine{cfg: cfg, meta: make(map[ProcKey]*procMeta)}
}

// TickInfo reports what one ingested tick looked like, for the history
// recorder: whether it was a gap tick, and which processes vanished since
// the previous tick (died-flush).
type TickInfo struct {
	Gap  bool
	Died []DiedProc
}

// Tick ingests one snapshot taken at now.
func (e *Engine) Tick(now time.Time, samples []ProcSample, stats SampleStats) TickInfo {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.started.IsZero() {
		e.started = now
	}
	e.tickCount++
	e.epermTotal += uint64(stats.EPerm)
	e.lastStats = stats

	rec := tickRec{at: now, procs: make(map[ProcKey]procPoint, len(samples))}
	if n := len(e.ticks); n > 0 {
		rec.dWall = now.Sub(e.ticks[n-1].at)
		rec.gap = rec.dWall > e.cfg.gapLimit()
	}
	if rec.gap {
		e.gapCount++
	}

	for _, s := range samples {
		rec.procs[s.Key] = procPoint{cpuNs: s.CPUNs, mem: s.MemBytes}
		m := e.meta[s.Key]
		if m == nil {
			m = &procMeta{name: s.Name, path: s.Path}
			e.meta[s.Key] = m
		}
		m.lastSeen = now
	}

	// Died detection: in previous tick, absent now.
	info := TickInfo{Gap: rec.gap}
	if n := len(e.ticks); n > 0 {
		prev := e.ticks[n-1]
		for k, p := range prev.procs {
			if _, ok := rec.procs[k]; !ok {
				m := e.meta[k]
				info.Died = append(info.Died, DiedProc{
					Key: k, Name: m.name, Path: m.path,
					CPUNs: p.cpuNs, MemBytes: p.mem, LastSeen: prev.at,
				})
			}
		}
	}

	e.ticks = append(e.ticks, rec)

	// Prune ticks older than MaxWindow behind the newest tick, and meta for
	// keys no longer present anywhere in the ring.
	cutoff := now.Add(-e.cfg.MaxWindow)
	firstKeep := 0
	for firstKeep < len(e.ticks)-1 && e.ticks[firstKeep].at.Before(cutoff) {
		firstKeep++
	}
	if firstKeep > 0 {
		e.ticks = append(e.ticks[:0], e.ticks[firstKeep:]...)
		for k, m := range e.meta {
			if m.lastSeen.Before(e.ticks[0].at) {
				delete(e.meta, k)
			}
		}
	}
	return info
}

// Query selects rows for one trailing window.
type Query struct {
	Window time.Duration
	By     string // "cpu" (default) or "mem"
	K      int    // max rows; <=0 means 10
	Filter string // case-insensitive substring on name and path
}

// Spark is a downsampled per-row trend over the queried window. Buckets with
// no ticks (daemon asleep) or where the process was absent are nil.
type Spark struct {
	BucketS  float64
	T0       time.Time
	CPUPct   []*float64
	MemBytes []*float64
}

// Row is one ranked process in a window query result.
type Row struct {
	Key          ProcKey
	Name         string
	Path         string
	CPUPct       float64
	CPUNs        uint64 // ΔCPU over the window
	MemBytes     uint64 // most recent footprint in the window
	MemPeakBytes uint64
	MemAvgBytes  uint64
	Spark        Spark
}

// Result is a window query response.
type Result struct {
	GeneratedAt time.Time // newest tick time
	Window      time.Duration
	Rows        []Row
	EPermCount  uint64 // cumulative over daemon lifetime
}

const maxSparkBuckets = 60

type acc struct {
	firstCum uint64
	lastCum  uint64
	haveCum  bool
	lastMem  uint64
	memPeak  uint64
	memSum   uint64
	memN     uint64
}

// Top answers a window query. Filtering happens before ranking, so a filtered
// process outside the global top-K is still returned (PLAN §4).
func (e *Engine) Top(q Query) Result {
	e.mu.Lock()
	defer e.mu.Unlock()

	res := Result{Window: q.Window, EPermCount: e.epermTotal}
	if len(e.ticks) == 0 {
		return res
	}
	newest := e.ticks[len(e.ticks)-1].at
	res.GeneratedAt = newest
	t0 := newest.Add(-q.Window)

	// Window ticks: at > t0, i.e. strictly inside the trailing window,
	// always including the newest tick.
	start := len(e.ticks)
	for start > 0 && e.ticks[start-1].at.After(t0) {
		start--
	}
	win := e.ticks[start:]
	if len(win) == 0 {
		return res
	}

	// Denominator: Σ capped Δwall of every window tick except the first —
	// cumulative counters at the first window tick are the baseline, so the
	// wall time leading *into* that tick is outside the measured span.
	gapLimit := e.cfg.gapLimit()
	var denom time.Duration
	for _, t := range win[1:] {
		denom += min(t.dWall, gapLimit)
	}

	accs := make(map[ProcKey]*acc)
	for _, t := range win {
		for k, p := range t.procs {
			a := accs[k]
			if a == nil {
				a = &acc{firstCum: p.cpuNs, haveCum: true}
				accs[k] = a
			}
			a.lastCum = p.cpuNs
			a.lastMem = p.mem
			a.memPeak = max(a.memPeak, p.mem)
			a.memSum += p.mem
			a.memN++
		}
	}

	filter := strings.ToLower(q.Filter)
	rows := make([]Row, 0, len(accs))
	for k, a := range accs {
		m := e.meta[k]
		name, path := "", ""
		if m != nil {
			name, path = m.name, m.path
		}
		if filter != "" &&
			!strings.Contains(strings.ToLower(name), filter) &&
			!strings.Contains(strings.ToLower(path), filter) {
			continue
		}
		var dCPU uint64
		if a.lastCum > a.firstCum { // guard against counter weirdness
			dCPU = a.lastCum - a.firstCum
		}
		var pct float64
		if denom > 0 {
			pct = float64(dCPU) / float64(denom.Nanoseconds()) * 100
		}
		rows = append(rows, Row{
			Key: k, Name: name, Path: path,
			CPUPct: pct, CPUNs: dCPU,
			MemBytes: a.lastMem, MemPeakBytes: a.memPeak,
			MemAvgBytes: a.memSum / a.memN,
		})
	}

	byMem := q.By == "mem"
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if byMem {
			if a.MemBytes != b.MemBytes {
				return a.MemBytes > b.MemBytes
			}
			if a.CPUPct != b.CPUPct {
				return a.CPUPct > b.CPUPct
			}
			return a.Key.String() < b.Key.String()
		}
		if a.CPUPct != b.CPUPct {
			return a.CPUPct > b.CPUPct
		}
		if a.MemBytes != b.MemBytes {
			return a.MemBytes > b.MemBytes
		}
		return a.Key.String() < b.Key.String() // stable tiebreak
	})
	k := q.K
	if k <= 0 {
		k = 10
	}
	if len(rows) > k {
		rows = rows[:k]
	}

	e.fillSparks(rows, win, t0, q.Window, gapLimit)
	res.Rows = rows
	return res
}

// fillSparks computes per-row sparklines over the window ticks: at most
// maxSparkBuckets buckets of avg per-tick CPU% and avg footprint. A tick's
// CPU% needs a previous observation of the same key inside the window, so a
// key's first window tick contributes memory only.
func (e *Engine) fillSparks(rows []Row, win []tickRec, t0 time.Time, w time.Duration, gapLimit time.Duration) {
	if len(rows) == 0 || w <= 0 {
		return
	}
	bucketW := w / maxSparkBuckets
	if bucketW < e.cfg.Tick {
		bucketW = e.cfg.Tick
	}
	nb := int((w + bucketW - 1) / bucketW)
	if nb < 1 {
		nb = 1
	}

	idx := make(map[ProcKey]int, len(rows))
	for i := range rows {
		idx[rows[i].Key] = i
	}
	type sums struct {
		cpuSum []float64
		cpuN   []int
		memSum []float64
		memN   []int
	}
	all := make([]sums, len(rows))
	for i := range all {
		all[i] = sums{
			cpuSum: make([]float64, nb), cpuN: make([]int, nb),
			memSum: make([]float64, nb), memN: make([]int, nb),
		}
	}
	prevCum := make(map[ProcKey]uint64, len(rows))

	for ti, t := range win {
		b := int(t.at.Sub(t0) / bucketW)
		if b < 0 {
			b = 0
		}
		if b >= nb {
			b = nb - 1
		}
		dWall := min(t.dWall, gapLimit)
		for k, p := range t.procs {
			i, ok := idx[k]
			if !ok {
				continue
			}
			s := &all[i]
			s.memSum[b] += float64(p.mem)
			s.memN[b]++
			if prev, seen := prevCum[k]; seen && ti > 0 && dWall > 0 && p.cpuNs >= prev {
				pct := float64(p.cpuNs-prev) / float64(dWall.Nanoseconds()) * 100
				s.cpuSum[b] += pct
				s.cpuN[b]++
			}
			prevCum[k] = p.cpuNs
		}
	}

	for i := range rows {
		s := &all[i]
		sp := Spark{
			BucketS:  bucketW.Seconds(),
			T0:       t0,
			CPUPct:   make([]*float64, nb),
			MemBytes: make([]*float64, nb),
		}
		for b := 0; b < nb; b++ {
			if s.cpuN[b] > 0 {
				v := s.cpuSum[b] / float64(s.cpuN[b])
				sp.CPUPct[b] = &v
			}
			if s.memN[b] > 0 {
				v := s.memSum[b] / float64(s.memN[b])
				sp.MemBytes[b] = &v
			}
		}
		rows[i].Spark = sp
	}
}

// Status is a snapshot of engine health for the status command.
type Status struct {
	Started    time.Time
	LastTickAt time.Time
	TickCount  uint64
	GapCount   uint64
	RingTicks  int
	Procs      int
	EPermTotal uint64
	LastStats  SampleStats
}

func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := Status{
		Started:    e.started,
		TickCount:  e.tickCount,
		GapCount:   e.gapCount,
		RingTicks:  len(e.ticks),
		Procs:      len(e.meta),
		EPermTotal: e.epermTotal,
		LastStats:  e.lastStats,
	}
	if n := len(e.ticks); n > 0 {
		st.LastTickAt = e.ticks[n-1].at
	}
	return st
}

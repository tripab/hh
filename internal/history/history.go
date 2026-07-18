// Package history persists minute rollups as JSONL (PLAN §5) and reads them
// back for `hh history`. Files live at <dir>/YYYY-MM-DD.jsonl; three record
// types share the stream, discriminated by "t":
//
//	{"t":"proc","key":"pid:start","pid":N,"name":...,"path":...}   catalog, once per key
//	{"t":"min","ts":<unix sec>,"key":...,"cpuNs":N,"memAvg":N,
//	 "memPeak":N,"samples":N,"gap":true?,"died":true?}             one per key per minute
//	{"t":"mark","ts":<unix sec>,"ev":"start"|"stop"}               daemon lifecycle
package history

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/tripab/hh/internal/engine"
)

const fileDateFormat = "2006-01-02"

// ProcRec is the catalog row emitted on first sight of a key.
type ProcRec struct {
	T    string `json:"t"`
	Key  string `json:"key"`
	Pid  int32  `json:"pid"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// MinRec is a per-key minute rollup. Died rollups cover a partial minute,
// emitted the moment the key disappears from a tick.
type MinRec struct {
	T       string `json:"t"`
	TS      int64  `json:"ts"` // minute start, unix seconds
	Key     string `json:"key"`
	CPUNs   uint64 `json:"cpuNs"`
	MemAvg  uint64 `json:"memAvg"`
	MemPeak uint64 `json:"memPeak"`
	Samples int    `json:"samples"`
	Gap     bool   `json:"gap,omitempty"`
	Died    bool   `json:"died,omitempty"`
}

// MarkRec records daemon start/stop.
type MarkRec struct {
	T  string `json:"t"`
	TS int64  `json:"ts"`
	Ev string `json:"ev"`
}

type minAcc struct {
	name, path string
	baseCum    uint64 // cumulative CPU at minute start (or first sight)
	lastCum    uint64
	memSum     uint64
	memPeak    uint64
	samples    int
	gap        bool
}

// Recorder turns ticks into rollup records. Not safe for concurrent use;
// the daemon calls it from the tick loop only.
type Recorder struct {
	dir           string
	retentionDays int

	f           *os.File
	fileDay     string
	minuteStart time.Time
	accs        map[engine.ProcKey]*minAcc
	inCatalog   map[engine.ProcKey]bool
}

// OpenRecorder creates dir if needed, opens today's file, and writes a start
// mark. retentionDays <= 0 disables pruning.
func OpenRecorder(dir string, retentionDays int, now time.Time) (*Recorder, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	r := &Recorder{
		dir:           dir,
		retentionDays: retentionDays,
		accs:          make(map[engine.ProcKey]*minAcc),
		inCatalog:     make(map[engine.ProcKey]bool),
	}
	if err := r.ensureFile(now); err != nil {
		return nil, err
	}
	return r, r.write(MarkRec{T: "mark", TS: now.Unix(), Ev: "start"})
}

func (r *Recorder) ensureFile(now time.Time) error {
	day := now.UTC().Format(fileDateFormat)
	if r.f != nil && day == r.fileDay {
		return nil
	}
	if r.f != nil {
		r.f.Close()
		// New day file: re-emit catalog rows on next sight so each file is
		// self-contained for readers that only open recent days.
		r.inCatalog = make(map[engine.ProcKey]bool)
	}
	f, err := os.OpenFile(filepath.Join(r.dir, day+".jsonl"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	r.f, r.fileDay = f, day
	r.prune(now)
	return nil
}

// prune removes history files older than the retention horizon.
func (r *Recorder) prune(now time.Time) {
	if r.retentionDays <= 0 {
		return
	}
	cutoff := now.UTC().AddDate(0, 0, -r.retentionDays).Format(fileDateFormat)
	files, _ := filepath.Glob(filepath.Join(r.dir, "????-??-??.jsonl"))
	for _, f := range files {
		base := filepath.Base(f)
		if day := base[:len(base)-len(".jsonl")]; day < cutoff {
			os.Remove(f)
		}
	}
}

func (r *Recorder) write(rec any) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	_, err = r.f.Write(append(b, '\n'))
	return err
}

// RecordTick ingests one tick's samples plus the engine's TickInfo.
func (r *Recorder) RecordTick(now time.Time, samples []engine.ProcSample, info engine.TickInfo) error {
	minute := now.Truncate(time.Minute)
	if r.minuteStart.IsZero() {
		r.minuteStart = minute
	}
	if !minute.Equal(r.minuteStart) {
		if err := r.flushMinute(); err != nil {
			return err
		}
		r.minuteStart = minute
		if err := r.ensureFile(now); err != nil {
			return err
		}
	}

	for _, s := range samples {
		if !r.inCatalog[s.Key] {
			r.inCatalog[s.Key] = true
			err := r.write(ProcRec{T: "proc", Key: s.Key.String(), Pid: s.Key.Pid,
				Name: s.Name, Path: s.Path})
			if err != nil {
				return err
			}
		}
		a := r.accs[s.Key]
		if a == nil {
			a = &minAcc{name: s.Name, path: s.Path, baseCum: s.CPUNs}
			r.accs[s.Key] = a
		}
		a.lastCum = s.CPUNs
		a.memSum += s.MemBytes
		if s.MemBytes > a.memPeak {
			a.memPeak = s.MemBytes
		}
		a.samples++
		a.gap = a.gap || info.Gap
	}

	// Died flush: emit the partial minute for vanished keys right away so
	// short-lived processes make it into on-disk history.
	for _, d := range info.Died {
		if err := r.flushKey(d.Key, true); err != nil {
			return err
		}
	}
	return nil
}

// flushKey writes and clears one key's current-minute rollup.
func (r *Recorder) flushKey(k engine.ProcKey, died bool) error {
	a := r.accs[k]
	if a == nil || a.samples == 0 {
		delete(r.accs, k)
		return nil
	}
	var dCPU uint64
	if a.lastCum > a.baseCum {
		dCPU = a.lastCum - a.baseCum
	}
	rec := MinRec{
		T: "min", TS: r.minuteStart.Unix(), Key: k.String(),
		CPUNs: dCPU, MemAvg: a.memSum / uint64(a.samples), MemPeak: a.memPeak,
		Samples: a.samples, Gap: a.gap, Died: died,
	}
	if died {
		delete(r.accs, k)
		delete(r.inCatalog, k) // bounds catalog-map growth over long daemon runs
	} else {
		// Roll the accumulator into the next minute: new base, cleared sums.
		r.accs[k] = &minAcc{name: a.name, path: a.path, baseCum: a.lastCum}
	}
	return r.write(rec)
}

// flushMinute emits rollups for every live key, in deterministic key order.
func (r *Recorder) flushMinute() error {
	keys := make([]engine.ProcKey, 0, len(r.accs))
	for k := range r.accs {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
	for _, k := range keys {
		if err := r.flushKey(k, false); err != nil {
			return err
		}
	}
	return nil
}

// Close flushes the partial minute, writes a stop mark, and closes the file.
func (r *Recorder) Close(now time.Time) error {
	if err := r.flushMinute(); err != nil {
		return err
	}
	if err := r.write(MarkRec{T: "mark", TS: now.Unix(), Ev: "stop"}); err != nil {
		return err
	}
	return r.f.Close()
}

// --- reader side (`hh history`) ---

// AggRow is one process aggregated over a time range of rollups.
type AggRow struct {
	Key        string
	Pid        int32
	Name       string
	Path       string
	CPUNs      uint64
	MemPeak    uint64
	MemAvgLast uint64 // avg footprint of the most recent minute seen
	Minutes    int
	Died       bool
}

// TopSince reads rollups with ts in [since, until) and returns rows ranked by
// total CPU ("cpu") or peak footprint ("mem"). Reads files directly, so it
// works with the daemon down.
func TopSince(dir string, since, until time.Time, by string, k int) ([]AggRow, error) {
	names := make(map[string]*ProcRec)
	aggs := make(map[string]*AggRow)

	for day := since.UTC().Truncate(24 * time.Hour); !day.After(until.UTC()); day = day.AddDate(0, 0, 1) {
		path := filepath.Join(dir, day.Format(fileDateFormat)+".jsonl")
		f, err := os.Open(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			line := sc.Bytes()
			var t struct {
				T string `json:"t"`
			}
			if err := json.Unmarshal(line, &t); err != nil {
				continue // tolerate a torn final line
			}
			switch t.T {
			case "proc":
				var p ProcRec
				if json.Unmarshal(line, &p) == nil {
					names[p.Key] = &p
				}
			case "min":
				var m MinRec
				if json.Unmarshal(line, &m) != nil {
					continue
				}
				ts := time.Unix(m.TS, 0)
				if ts.Before(since) || !ts.Before(until) {
					continue
				}
				a := aggs[m.Key]
				if a == nil {
					a = &AggRow{Key: m.Key}
					aggs[m.Key] = a
				}
				a.CPUNs += m.CPUNs
				if m.MemPeak > a.MemPeak {
					a.MemPeak = m.MemPeak
				}
				a.MemAvgLast = m.MemAvg
				a.Minutes++
				a.Died = a.Died || m.Died
			}
		}
		f.Close()
		if err := sc.Err(); err != nil {
			return nil, fmt.Errorf("%s: %v", path, err)
		}
	}

	rows := make([]AggRow, 0, len(aggs))
	for _, a := range aggs {
		if p := names[a.Key]; p != nil {
			a.Pid, a.Name, a.Path = p.Pid, p.Name, p.Path
		}
		rows = append(rows, *a)
	}
	byMem := by == "mem"
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if byMem {
			if a.MemPeak != b.MemPeak {
				return a.MemPeak > b.MemPeak
			}
		} else if a.CPUNs != b.CPUNs {
			return a.CPUNs > b.CPUNs
		}
		return a.Key < b.Key
	})
	if k > 0 && len(rows) > k {
		rows = rows[:k]
	}
	return rows, nil
}

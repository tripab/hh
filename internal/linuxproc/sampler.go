//go:build linux

// Package linuxproc is a /proc-based Sampler used only so the daemon and its
// end-to-end tests run in non-macOS development environments (decision in
// PLAN §10). It approximates: RSS instead of phys_footprint, USER_HZ=100
// assumed for CPU time. macOS (internal/darwin) is the production target.
package linuxproc

import (
	"bytes"
	"os"
	"strconv"
	"strings"

	"github.com/tripab/hh/internal/engine"
)

const userHZ = 100 // kernel USER_HZ; universally 100 on modern Linux

type Sampler struct{}

func New() *Sampler { return &Sampler{} }

func (s *Sampler) Snapshot() ([]engine.ProcSample, engine.SampleStats, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, engine.SampleStats{}, err
	}
	samples := make([]engine.ProcSample, 0, len(ents))
	var stats engine.SampleStats
	for _, ent := range ents {
		pid, err := strconv.ParseInt(ent.Name(), 10, 32)
		if err != nil {
			continue
		}
		stats.Total++
		ps, ok := readProc(int32(pid))
		if !ok {
			stats.ESrch++ // raced exit (or unreadable stat); skip
			continue
		}
		samples = append(samples, ps)
	}
	return samples, stats, nil
}

func readProc(pid int32) (engine.ProcSample, bool) {
	base := "/proc/" + strconv.FormatInt(int64(pid), 10)
	stat, err := os.ReadFile(base + "/stat")
	if err != nil {
		return engine.ProcSample{}, false
	}
	// comm is parenthesized and may itself contain spaces or parens; the
	// fields resume after the *last* ')'.
	open := bytes.IndexByte(stat, '(')
	close := bytes.LastIndexByte(stat, ')')
	if open < 0 || close < open || close+2 > len(stat) {
		return engine.ProcSample{}, false
	}
	name := string(stat[open+1 : close])
	fields := strings.Fields(string(stat[close+2:]))
	// fields[0] is stat field 3 (state); utime=14, stime=15, starttime=22.
	const utimeIdx, stimeIdx, startIdx = 14 - 3, 15 - 3, 22 - 3
	if len(fields) <= startIdx {
		return engine.ProcSample{}, false
	}
	utime, err1 := strconv.ParseUint(fields[utimeIdx], 10, 64)
	stime, err2 := strconv.ParseUint(fields[stimeIdx], 10, 64)
	start, err3 := strconv.ParseUint(fields[startIdx], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return engine.ProcSample{}, false
	}
	cpuNs := (utime + stime) * (1e9 / userHZ)

	var rss uint64
	if statm, err := os.ReadFile(base + "/statm"); err == nil {
		f := strings.Fields(string(statm))
		if len(f) >= 2 {
			pages, _ := strconv.ParseUint(f[1], 10, 64)
			rss = pages * uint64(os.Getpagesize())
		}
	}
	path, _ := os.Readlink(base + "/exe") // empty for other users; fine for dev

	return engine.ProcSample{
		Key:      engine.ProcKey{Pid: pid, Start: start},
		Name:     name,
		Path:     path,
		CPUNs:    cpuNs,
		MemBytes: rss,
	}, true
}

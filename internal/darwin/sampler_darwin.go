//go:build darwin && cgo

// Package darwin is the production platform layer (PLAN §3): a cgo wrapper
// over libproc. All cgo in the repo is confined to this package.
//
// NOTE: written in a Linux dev environment; verify on a real Mac (Phase 0/1,
// see WORKLOG). The Phase 0 spike (`hh spike`) checks the timebase
// conversion empirically before trusting any numbers.
package darwin

/*
#include <errno.h>
#include <libproc.h>
#include <mach/mach_time.h>
#include <string.h>
#include <sys/proc_info.h>
#include <sys/sysctl.h>
#include <unistd.h>

// uid owning pid via the world-readable kern.proc.pid sysctl; -1 on failure.
// Used by the spike to split EPERM counts by own-uid vs other-uid.
static int hh_uid_for_pid(int pid) {
	struct kinfo_proc kp;
	size_t len = sizeof(kp);
	int mib[4] = {CTL_KERN, KERN_PROC, KERN_PROC_PID, pid};
	if (sysctl(mib, 4, &kp, &len, NULL, 0) != 0 || len == 0) {
		return -1;
	}
	return (int)kp.kp_eproc.e_ucred.cr_uid;
}
*/
import "C"

import (
	"fmt"
	"syscall"
	"unsafe"

	"github.com/tripab/hh/internal/engine"
)

// Sampler implements engine.Sampler over libproc. It caches name/path per
// identity key: both are immutable for a given (pid, start-abstime) pair, so
// one lookup per process lifetime suffices.
type Sampler struct {
	numer, denom uint64 // mach_timebase_info: ns = ticks * numer / denom
	names        map[engine.ProcKey]namePath
}

type namePath struct {
	name string
	path string
}

func New() (*Sampler, error) {
	var tb C.mach_timebase_info_data_t
	if rc := C.mach_timebase_info(&tb); rc != 0 {
		return nil, fmt.Errorf("mach_timebase_info: kern_return %d", rc)
	}
	if tb.numer == 0 || tb.denom == 0 {
		return nil, fmt.Errorf("mach_timebase_info returned %d/%d", tb.numer, tb.denom)
	}
	return &Sampler{
		numer: uint64(tb.numer),
		denom: uint64(tb.denom),
		names: make(map[engine.ProcKey]namePath),
	}, nil
}

// ticksToNs converts Mach absolute-time ticks to nanoseconds without
// overflowing the multiply (Apple Silicon is commonly 125/3; Intel 1/1).
func (s *Sampler) ticksToNs(ticks uint64) uint64 {
	q, r := ticks/s.denom, ticks%s.denom
	return q*s.numer + r*s.numer/s.denom
}

func (s *Sampler) Snapshot() ([]engine.ProcSample, engine.SampleStats, error) {
	pids, err := listPids()
	if err != nil {
		return nil, engine.SampleStats{}, err
	}
	samples := make([]engine.ProcSample, 0, len(pids))
	seen := make(map[engine.ProcKey]namePath, len(pids))
	var stats engine.SampleStats
	for _, pid := range pids { // pid 0 (kernel_task) already excluded: PLAN §3 limitation
		stats.Total++
		ps, errno := s.sampleOne(pid)
		switch errno {
		case 0:
			seen[ps.Key] = namePath{name: ps.Name, path: ps.Path}
			samples = append(samples, ps)
		case syscall.ESRCH:
			stats.ESrch++ // raced exit between listpids and rusage
		case syscall.EPERM:
			stats.EPerm++
		default:
			stats.ESrch++ // treat unexpected per-pid errors as skips, never fail the tick
		}
	}
	s.names = seen // prune cache to currently-live keys
	return samples, stats, nil
}

// sampleOne queries one pid; a nonzero errno reports why it was skipped.
func (s *Sampler) sampleOne(pid int32) (engine.ProcSample, syscall.Errno) {
	var ri C.struct_rusage_info_v4
	rc, err := C.proc_pid_rusage(C.int(pid), C.RUSAGE_INFO_V4,
		(*C.rusage_info_t)(unsafe.Pointer(&ri)))
	if rc != 0 {
		if errno, ok := err.(syscall.Errno); ok {
			return engine.ProcSample{}, errno
		}
		return engine.ProcSample{}, syscall.EINVAL
	}
	key := engine.ProcKey{Pid: pid, Start: uint64(ri.ri_proc_start_abstime)}
	np, cached := s.names[key]
	if !cached {
		np = namePath{name: procName(pid), path: procPath(pid)}
	}
	// ri_user_time / ri_system_time are Mach absolute-time ticks, NOT ns
	// (PLAN §3) — convert via the timebase.
	cpuNs := s.ticksToNs(uint64(ri.ri_user_time) + uint64(ri.ri_system_time))
	return engine.ProcSample{
		Key:      key,
		Name:     np.name,
		Path:     np.path,
		CPUNs:    cpuNs,
		MemBytes: uint64(ri.ri_phys_footprint), // Activity Monitor's "Memory", not RSS
	}, 0
}

func listPids() ([]int32, error) {
	need, err := C.proc_listpids(C.PROC_ALL_PIDS, 0, nil, 0)
	if need <= 0 {
		return nil, fmt.Errorf("proc_listpids sizing: %v", err)
	}
	need += 64 * 4 // headroom for processes spawned since the sizing call
	buf := make([]byte, need)
	got, err := C.proc_listpids(C.PROC_ALL_PIDS, 0, unsafe.Pointer(&buf[0]), need)
	if got <= 0 {
		return nil, fmt.Errorf("proc_listpids: %v", err)
	}
	n := int(got) / 4
	pids := make([]int32, 0, n)
	for i := 0; i < n; i++ {
		pid := *(*int32)(unsafe.Pointer(&buf[i*4]))
		if pid > 0 { // drops kernel_task (pid 0, unqueryable) and tail padding
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

func procName(pid int32) string {
	buf := make([]byte, 2*C.MAXCOMLEN+1)
	n := C.proc_name(C.int(pid), unsafe.Pointer(&buf[0]), C.uint32_t(len(buf)))
	if n <= 0 {
		return ""
	}
	return string(buf[:n])
}

func procPath(pid int32) string {
	buf := make([]byte, C.PROC_PIDPATHINFO_MAXSIZE)
	n := C.proc_pidpath(C.int(pid), unsafe.Pointer(&buf[0]), C.uint32_t(len(buf)))
	if n <= 0 {
		return ""
	}
	return string(buf[:n])
}

// UIDForPid exposes the sysctl uid lookup for the spike; -1 means unknown.
func UIDForPid(pid int32) int {
	return int(C.hh_uid_for_pid(C.int(pid)))
}

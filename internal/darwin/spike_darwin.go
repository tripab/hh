//go:build darwin && cgo

package darwin

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"syscall"
	"time"
)

// RunSpike is the Phase 0 probe (PLAN §9): it answers two questions before
// any daemon code is trusted on a machine.
//
//  1. Coverage: walking all pids unprivileged, how many succeed vs EPERM,
//     split by own-uid vs other-uid? (Decides LaunchAgent vs LaunchDaemon.)
//  2. Timebase: does the mach-ticks→ns conversion hold up empirically?
//     A single-threaded spin's ΔCPU must approximate its wall time.
func RunSpike(w io.Writer) error {
	s, err := New()
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "mach timebase: %d/%d (ticks×numer/denom = ns)\n", s.numer, s.denom)

	pids, err := listPids()
	if err != nil {
		return err
	}
	myUID := os.Getuid()
	type bucket struct{ ok, eperm, esrch, other int }
	var own, others, unknown bucket
	for _, pid := range pids {
		b := &unknown
		switch uid := UIDForPid(pid); {
		case uid == myUID:
			b = &own
		case uid >= 0:
			b = &others
		}
		_, errno := s.sampleOne(pid)
		switch errno {
		case 0:
			b.ok++
		case syscall.ESRCH:
			b.esrch++
		case syscall.EPERM:
			b.eperm++
		default:
			b.other++
		}
	}
	fmt.Fprintf(w, "pid walk (%d pids, uid %d):\n", len(pids), myUID)
	fmt.Fprintf(w, "  own-uid:   ok=%-4d eperm=%-4d esrch=%-3d other=%d\n", own.ok, own.eperm, own.esrch, own.other)
	fmt.Fprintf(w, "  other-uid: ok=%-4d eperm=%-4d esrch=%-3d other=%d\n", others.ok, others.eperm, others.esrch, others.other)
	fmt.Fprintf(w, "  unknown:   ok=%-4d eperm=%-4d esrch=%-3d other=%d\n", unknown.ok, unknown.eperm, unknown.esrch, unknown.other)

	// Timebase check: pin the goroutine and spin one thread for ~2 s.
	pid := int32(os.Getpid())
	before, errno := s.sampleOne(pid)
	if errno != 0 {
		return fmt.Errorf("sampling self: %v", errno)
	}
	runtime.LockOSThread()
	start := time.Now()
	for time.Since(start) < 2*time.Second {
	}
	wall := time.Since(start)
	runtime.UnlockOSThread()
	after, errno := s.sampleOne(pid)
	if errno != 0 {
		return fmt.Errorf("sampling self: %v", errno)
	}
	dCPU := time.Duration(after.CPUNs - before.CPUNs)
	ratio := float64(dCPU) / float64(wall)
	fmt.Fprintf(w, "timebase check: spin wall=%v cpuΔ=%v ratio=%.3f (expect ≈1.0; ≫1 or ≪1 means broken conversion)\n",
		wall.Round(time.Millisecond), dCPU.Round(time.Millisecond), ratio)
	if ratio < 0.8 || ratio > 1.3 {
		return fmt.Errorf("timebase conversion looks wrong (ratio %.3f)", ratio)
	}
	fmt.Fprintln(w, "spike OK — record LaunchAgent vs LaunchDaemon decision in PLAN §10")
	return nil
}

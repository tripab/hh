//go:build darwin && cgo

package darwin

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/tripab/hh/internal/engine"
)

// Phase 1 integration tests (PLAN §9). These run only on macOS.

func findPid(samples []engine.ProcSample, pid int32) *engine.ProcSample {
	for i := range samples {
		if samples[i].Key.Pid == pid {
			return &samples[i]
		}
	}
	return nil
}

func TestBusyChildDeltaCPU(t *testing.T) {
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	child := exec.Command("yes")
	child.Stdout = devnull
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		child.Process.Kill()
		child.Wait()
	}()
	pid := int32(child.Process.Pid)

	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	snap1, stats, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Total == 0 {
		t.Fatal("no pids walked")
	}
	p1 := findPid(snap1, pid)
	if p1 == nil {
		t.Fatalf("child pid %d missing from snapshot", pid)
	}
	if p1.Name == "" {
		t.Error("child name empty")
	}
	if p1.MemBytes == 0 {
		t.Error("child phys_footprint is zero")
	}

	time.Sleep(1 * time.Second)

	snap2, _, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	p2 := findPid(snap2, pid)
	if p2 == nil {
		t.Fatalf("child pid %d vanished", pid)
	}
	if p2.Key != p1.Key {
		t.Fatalf("identity key changed for live process: %v -> %v", p1.Key, p2.Key)
	}
	dCPU := time.Duration(p2.CPUNs - p1.CPUNs)
	if dCPU <= 0 {
		t.Fatalf("busy child ΔCPU = %v, want > 0", dCPU)
	}
	// yes(1) is CPU-bound: over 1s of wall it should burn a large fraction
	// of a core. A timebase bug (raw ticks on Apple Silicon) would miss
	// this by ~40x in either direction.
	if dCPU < 200*time.Millisecond || dCPU > 3*time.Second {
		t.Fatalf("busy child ΔCPU = %v over ~1s wall; timebase conversion suspect", dCPU)
	}
}

func TestRacedExitESRCH(t *testing.T) {
	child := exec.Command("sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := int32(child.Process.Pid)
	child.Process.Kill()
	child.Wait() // fully reaped: the pid is now dead

	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if _, errno := s.sampleOne(pid); errno != syscall.ESRCH {
		t.Fatalf("sampling dead pid: errno = %v, want ESRCH", errno)
	}
	// A full snapshot must simply not fail even while pids churn.
	if _, _, err := s.Snapshot(); err != nil {
		t.Fatalf("snapshot with churning pids: %v", err)
	}
}

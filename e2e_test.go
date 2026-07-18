//go:build linux || darwin

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tripab/hh/internal/protocol"
)

// TestEndToEnd builds the hh binary, runs a real daemon against a temp data
// dir with a fast tick, spawns a busy child, and asserts the child shows up
// at the top of `hh top` (PLAN §9 Phase 4).
func TestEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "hh")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	dataDir := filepath.Join(tmp, "data")
	// Unix socket paths are length-limited; /tmp keeps it short.
	sockDir, err := os.MkdirTemp("", "hh")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	sock := filepath.Join(sockDir, "hh.sock")

	daemon := exec.Command(bin, "daemon", "-data-dir", dataDir, "-socket", sock, "-tick", "200ms")
	daemon.Stderr = os.Stderr
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		daemon.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		go func() { daemon.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			daemon.Process.Kill()
		}
	}()

	// Busy child burning one core.
	busy := exec.Command("sh", "-c", "while :; do :; done")
	if err := busy.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		busy.Process.Kill()
		busy.Wait()
	}()
	busyPid := int32(busy.Process.Pid)

	// Poll `hh top --json` until the busy child ranks with real CPU.
	deadline := time.Now().Add(20 * time.Second)
	var lastOut string
	for time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
		out, err := exec.Command(bin, "top", "-socket", sock, "-window", "1m", "-k", "5", "-json").Output()
		if err != nil {
			lastOut = err.Error()
			continue // daemon may still be starting
		}
		lastOut = string(out)
		var resp protocol.TopResponse
		if err := json.Unmarshal(out, &resp); err != nil {
			t.Fatalf("bad top json: %v\n%s", err, out)
		}
		for _, r := range resp.Rows {
			if r.Pid == busyPid && r.CPUPct > 50 {
				if len(r.Spark.CPUPct) == 0 {
					t.Fatalf("busy child has no sparkline: %+v", r)
				}
				verifyStatusAndHistory(t, bin, sock, dataDir, daemon)
				return
			}
		}
	}
	t.Fatalf("busy child pid %d never ranked >50%% CPU; last output:\n%s", busyPid, lastOut)
}

func verifyStatusAndHistory(t *testing.T, bin, sock, dataDir string, daemon *exec.Cmd) {
	t.Helper()
	out, err := exec.Command(bin, "status", "-socket", sock, "-json").Output()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	var st protocol.StatusResponse
	if err := json.Unmarshal(out, &st); err != nil {
		t.Fatalf("status json: %v\n%s", err, out)
	}
	if st.Ticks < 2 || st.Procs == 0 {
		t.Fatalf("status implausible: %+v", st)
	}

	// Graceful stop, then history must exist and `hh history` must read it.
	daemon.Process.Signal(syscall.SIGTERM)
	daemon.Wait()

	files, _ := filepath.Glob(filepath.Join(dataDir, "history", "*.jsonl"))
	if len(files) == 0 {
		t.Fatal("no history files written")
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	content := string(b)
	for _, want := range []string{`"t":"mark"`, `"ev":"start"`, `"ev":"stop"`, `"t":"proc"`, `"t":"min"`} {
		if !strings.Contains(content, want) {
			t.Errorf("history missing %s", want)
		}
	}

	out, err = exec.Command(bin, "history", "-data-dir", dataDir, "-since", "1h", "-json").Output()
	if err != nil {
		t.Fatalf("hh history: %v", err)
	}
	if !strings.Contains(string(out), `"Name"`) && strings.TrimSpace(string(out)) != "[]" && strings.TrimSpace(string(out)) != "null" {
		t.Fatalf("hh history output unexpected: %s", out)
	}
}

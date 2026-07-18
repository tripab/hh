package server

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tripab/hh/internal/client"
	"github.com/tripab/hh/internal/engine"
	"github.com/tripab/hh/internal/protocol"
)

var t0 = time.Date(2026, 7, 18, 12, 0, 0, 0, time.UTC)

func startTestServer(t *testing.T) (*engine.Engine, string) {
	t.Helper()
	e := engine.New(engine.Config{Tick: 2 * time.Second, MaxWindow: 15 * time.Minute, GapFactor: 3})
	s := &Server{
		Engine:    e,
		Conf:      protocol.Config{WindowsS: []int{60, 300, 900}, TickS: 2, K: 10},
		MaxWindow: 15 * time.Minute,
		Started:   t0,
		Now:       func() time.Time { return t0.Add(time.Hour) },
	}
	// Socket paths have a ~104-byte limit; keep it short.
	dir, err := os.MkdirTemp("", "hh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "hh.sock")
	l, err := s.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go s.Serve(l)
	return e, sock
}

func feed(e *engine.Engine, n int) {
	at := t0
	for i := 0; i < n; i++ {
		e.Tick(at, []engine.ProcSample{
			{Key: engine.ProcKey{Pid: 7, Start: 1}, Name: "spin", Path: "/bin/spin",
				CPUNs: uint64(i) * 2e9, MemBytes: 64 << 20},
		}, engine.SampleStats{EPerm: 1})
		at = at.Add(2 * time.Second)
	}
}

func TestTopOverSocket(t *testing.T) {
	e, sock := startTestServer(t)
	feed(e, 31)
	resp, err := client.Top(sock, 60, "cpu", 5, "")
	if err != nil {
		t.Fatal(err)
	}
	if resp.V != 1 || resp.WindowS != 60 || len(resp.Rows) != 1 {
		t.Fatalf("resp = %+v", resp)
	}
	r := resp.Rows[0]
	if r.Name != "spin" || r.Pid != 7 || r.Key != "7:1" {
		t.Fatalf("row = %+v", r)
	}
	if r.CPUPct < 99 || r.CPUPct > 101 {
		t.Fatalf("cpuPct = %v, want ≈100", r.CPUPct)
	}
	if resp.EPermCount != 31 {
		t.Fatalf("epermCount = %d, want 31 (1/tick)", resp.EPermCount)
	}
	if len(r.Spark.CPUPct) == 0 {
		t.Fatal("spark missing")
	}
}

func TestFilterOverSocket(t *testing.T) {
	e, sock := startTestServer(t)
	feed(e, 5)
	resp, err := client.Top(sock, 60, "cpu", 5, "nomatch")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Rows) != 0 {
		t.Fatalf("rows = %+v, want none", resp.Rows)
	}
}

func TestStatusAndConfig(t *testing.T) {
	e, sock := startTestServer(t)
	feed(e, 3)
	st, err := client.Status(sock)
	if err != nil {
		t.Fatal(err)
	}
	if st.Ticks != 3 || st.UptimeS != 3600 || st.TickS != 2 {
		t.Fatalf("status = %+v", st)
	}
	if len(st.Config.WindowsS) != 3 {
		t.Fatalf("status config = %+v", st.Config)
	}
	cfg, err := client.Config(sock)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.K != 10 || cfg.WindowsS[2] != 900 {
		t.Fatalf("config = %+v", cfg)
	}
}

func TestErrorResponses(t *testing.T) {
	_, sock := startTestServer(t)
	cases := []struct {
		req     protocol.Request
		wantErr string
	}{
		{protocol.Request{V: 99, Cmd: "top", WindowS: 60}, "unsupported protocol version"},
		{protocol.Request{V: 1, Cmd: "frobnicate"}, "unknown cmd"},
		{protocol.Request{V: 1, Cmd: "top"}, "windowS must be positive"},
		{protocol.Request{V: 1, Cmd: "top", WindowS: 86400}, "exceeds max"},
		{protocol.Request{V: 1, Cmd: "top", WindowS: 60, By: "disk"}, "by must be"},
	}
	for _, c := range cases {
		_, err := client.Do(sock, c.req)
		if err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("req %+v: err = %v, want containing %q", c.req, err, c.wantErr)
		}
	}
}

func TestStaleSocketReplacedLiveSocketRefused(t *testing.T) {
	dir, err := os.MkdirTemp("", "hh")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "hh.sock")

	// Stale file: a bound-then-closed socket nobody answers.
	l0, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	l0.Close()
	os.Remove(sock)
	if err := os.WriteFile(sock, nil, 0o600); err != nil { // plain file also counts as stale
		t.Fatal(err)
	}

	s := &Server{Engine: engine.New(engine.Config{Tick: time.Second, MaxWindow: time.Minute}),
		Conf: protocol.Config{TickS: 1}, MaxWindow: time.Minute, Started: t0}
	l, err := s.Listen(sock)
	if err != nil {
		t.Fatalf("stale socket not replaced: %v", err)
	}
	defer l.Close()

	fi, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket mode = %o, want 0600", perm)
	}

	// A second daemon must refuse while the first is alive.
	go s.Serve(l)
	if _, err := (&Server{}).Listen(sock); err == nil ||
		!strings.Contains(err.Error(), "in use") {
		t.Fatalf("second Listen: err = %v, want in-use refusal", err)
	}
}

// Package server implements the daemon's unix-socket query API (PLAN §6).
// Framing is one connection per request: the client writes one JSON line,
// reads one JSON line, and closes.
package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/tripab/hh/internal/engine"
	"github.com/tripab/hh/internal/protocol"
)

// maxRequestBytes bounds a request line; real requests are tiny.
const maxRequestBytes = 64 * 1024

// Server answers protocol requests from engine state.
type Server struct {
	Engine    *engine.Engine
	Conf      protocol.Config // advertised to clients; drives the GUI dropdown
	MaxWindow time.Duration   // largest queryable window (ring span)
	Started   time.Time
	Now       func() time.Time // nil means time.Now
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Listen binds the unix socket, replacing a stale socket file if the previous
// daemon died without cleanup, and restricts it to the owning user (0600).
func (s *Server) Listen(path string) (net.Listener, error) {
	if _, err := os.Stat(path); err == nil {
		// A live daemon answers a dial; only remove the file if nobody does.
		if c, err := net.DialTimeout("unix", path, 500*time.Millisecond); err == nil {
			c.Close()
			return nil, fmt.Errorf("socket %s is in use — is another daemon running?", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("removing stale socket: %w", err)
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// Serve accepts until the listener is closed.
func (s *Server) Serve(l net.Listener) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))

	respond := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			b, _ = json.Marshal(protocol.ErrorResponse{V: protocol.Version, Error: "internal encode error"})
		}
		conn.Write(append(b, '\n'))
	}
	fail := func(format string, args ...any) {
		respond(protocol.ErrorResponse{V: protocol.Version, Error: fmt.Sprintf(format, args...)})
	}

	r := bufio.NewReaderSize(conn, 4096)
	line, err := readLine(r)
	if err != nil {
		fail("reading request: %v", err)
		return
	}
	var req protocol.Request
	if err := json.Unmarshal(line, &req); err != nil {
		fail("bad request json: %v", err)
		return
	}
	if req.V != protocol.Version {
		fail("unsupported protocol version %d (want %d)", req.V, protocol.Version)
		return
	}

	switch req.Cmd {
	case "top":
		if req.WindowS <= 0 {
			fail("windowS must be positive")
			return
		}
		w := time.Duration(req.WindowS) * time.Second
		if w > s.MaxWindow {
			fail("windowS %d exceeds max %d", req.WindowS, int(s.MaxWindow/time.Second))
			return
		}
		switch req.By {
		case "", "cpu", "mem":
		default:
			fail("by must be \"cpu\" or \"mem\"")
			return
		}
		res := s.Engine.Top(engine.Query{Window: w, By: req.By, K: req.K, Filter: req.Filter})
		respond(protocol.TopFromResult(res))

	case "status":
		st := s.Engine.Status()
		respond(protocol.StatusResponse{
			V:          protocol.Version,
			UptimeS:    s.now().Sub(s.Started).Seconds(),
			TickS:      s.Conf.TickS,
			Ticks:      st.TickCount,
			Gaps:       st.GapCount,
			RingTicks:  st.RingTicks,
			Procs:      st.Procs,
			EPermCount: st.EPermTotal,
			LastTickAt: protocol.Epoch(st.LastTickAt),
			Config:     s.Conf,
		})

	case "config":
		respond(protocol.ConfigResponse{V: protocol.Version, Config: s.Conf})

	default:
		fail("unknown cmd %q", req.Cmd)
	}
}

// readLine reads up to and including '\n', enforcing maxRequestBytes.
func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > maxRequestBytes {
			return nil, errors.New("request too large")
		}
		if err == nil {
			return buf, nil
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return buf, err
	}
}

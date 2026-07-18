package cmd

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tripab/hh/internal/engine"
	"github.com/tripab/hh/internal/history"
	"github.com/tripab/hh/internal/platform"
	"github.com/tripab/hh/internal/server"
)

func init() { Commands["daemon"] = runDaemon }

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	dataDir := fs.String("data-dir", DefaultDataDir(), "state directory")
	sockFlag := fs.String("socket", "", "socket path (default <data-dir>/hh.sock)")
	tickFlag := fs.Duration("tick", 0, "sampling interval override (testing; normal range 1-5s via config.json)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := LoadConfig(*dataDir)
	if err != nil {
		return err
	}
	tick := cfg.Tick()
	if *tickFlag > 0 {
		tick = *tickFlag
		cfg.TickS = tick.Seconds() // keep the advertised config truthful
	}
	sock := *sockFlag
	if sock == "" {
		sock = SocketPath(*dataDir)
	}
	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		return err
	}

	sampler, err := platform.NewSampler()
	if err != nil {
		return err
	}

	eng := engine.New(engine.Config{Tick: tick, MaxWindow: cfg.MaxWindow(), GapFactor: 3})

	now := time.Now()
	rec, err := history.OpenRecorder(filepath.Join(*dataDir, "history"), cfg.RetentionDays, now)
	if err != nil {
		return err
	}

	srv := &server.Server{
		Engine:    eng,
		Conf:      cfg.Protocol(),
		MaxWindow: cfg.MaxWindow(),
		Started:   now,
	}
	l, err := srv.Listen(sock)
	if err != nil {
		rec.Close(time.Now())
		return err
	}
	go func() {
		if err := srv.Serve(l); err != nil {
			log.Printf("server: %v", err)
		}
	}()
	log.Printf("hh daemon: tick=%v maxWindow=%v socket=%s data=%s", tick, cfg.MaxWindow(), sock, *dataDir)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)

	doTick := func() {
		samples, stats, err := sampler.Snapshot()
		if err != nil {
			log.Printf("snapshot: %v", err)
			return
		}
		at := time.Now()
		info := eng.Tick(at, samples, stats)
		if err := rec.RecordTick(at, samples, info); err != nil {
			log.Printf("history: %v", err)
		}
	}

	doTick() // first sample immediately, not one tick late
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			doTick()
		case s := <-sig:
			log.Printf("hh daemon: %v, shutting down", s)
			l.Close()
			os.Remove(sock)
			if err := rec.Close(time.Now()); err != nil {
				return fmt.Errorf("closing history: %w", err)
			}
			return nil
		}
	}
}

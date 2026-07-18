package cmd

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/tripab/hh/internal/client"
	"github.com/tripab/hh/internal/protocol"
)

func init() {
	Commands["top"] = runTop
	Commands["status"] = runStatus
}

func runTop(args []string) error {
	fs := flag.NewFlagSet("top", flag.ContinueOnError)
	window := fs.Duration("window", time.Minute, "trailing window (e.g. 1m, 5m, 15m)")
	by := fs.String("by", "cpu", `rank by "cpu" or "mem"`)
	k := fs.Int("k", 10, "rows to show")
	filter := fs.String("filter", "", "case-insensitive substring on name/path")
	asJSON := fs.Bool("json", false, "raw JSON output")
	watch := fs.Duration("watch", 0, "refresh interval for live view (e.g. 2s); 0 = once")
	dataDir := fs.String("data-dir", DefaultDataDir(), "state directory")
	sock := fs.String("socket", "", "socket path (default <data-dir>/hh.sock)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *sock == "" {
		*sock = SocketPath(*dataDir)
	}

	show := func() error {
		resp, err := client.Top(*sock, int(*window/time.Second), *by, *k, *filter)
		if err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(resp)
		}
		printTop(resp)
		return nil
	}

	if *watch <= 0 {
		return show()
	}
	for {
		fmt.Print("\033[H\033[2J") // clear screen
		if err := show(); err != nil {
			return err
		}
		time.Sleep(*watch)
	}
}

func printTop(resp protocol.TopResponse) {
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PID\tNAME\tCPU%\tCPUTIME\tMEM\tPEAK")
	for _, r := range resp.Rows {
		fmt.Fprintf(w, "%d\t%s\t%.1f\t%s\t%s\t%s\n",
			r.Pid, r.Name, r.CPUPct,
			formatCPUTime(r.CPUNs), formatBytes(r.MemBytes), formatBytes(r.MemPeakBytes))
	}
	w.Flush()
	fmt.Printf("window %ds · %d rows", resp.WindowS, len(resp.Rows))
	if resp.EPermCount > 0 {
		fmt.Printf(" · %d perm-denied pids", resp.EPermCount)
	}
	fmt.Println()
}

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	dataDir := fs.String("data-dir", DefaultDataDir(), "state directory")
	sock := fs.String("socket", "", "socket path (default <data-dir>/hh.sock)")
	asJSON := fs.Bool("json", false, "raw JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *sock == "" {
		*sock = SocketPath(*dataDir)
	}
	st, err := client.Status(*sock)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(st)
	}
	fmt.Printf("uptime      %s\n", time.Duration(st.UptimeS*float64(time.Second)).Round(time.Second))
	fmt.Printf("tick        %gs (%d ticks, %d gaps)\n", st.TickS, st.Ticks, st.Gaps)
	fmt.Printf("ring        %d ticks, %d procs tracked\n", st.RingTicks, st.Procs)
	fmt.Printf("eperm pids  %d\n", st.EPermCount)
	fmt.Printf("windows     %v (K=%d)\n", st.Config.WindowsS, st.Config.K)
	return nil
}

func formatBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%dB", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%c", float64(b)/float64(div), "KMGTP"[exp])
}

func formatCPUTime(ns uint64) string {
	return time.Duration(ns).Round(10 * time.Millisecond).String()
}

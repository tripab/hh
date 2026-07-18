package cmd

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/tripab/hh/internal/history"
)

func init() { Commands["history"] = runHistory }

// runHistory reads on-disk minute rollups directly — it works when the
// daemon is down (PLAN §2).
func runHistory(args []string) error {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	since := fs.Duration("since", time.Hour, "how far back to aggregate")
	by := fs.String("by", "cpu", `rank by "cpu" or "mem"`)
	k := fs.Int("k", 10, "rows to show")
	asJSON := fs.Bool("json", false, "raw JSON output")
	dataDir := fs.String("data-dir", DefaultDataDir(), "state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}

	until := time.Now()
	rows, err := history.TopSince(filepath.Join(*dataDir, "history"), until.Add(-*since), until, *by, *k)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(rows)
	}
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PID\tNAME\tCPUTIME\tAVG%\tPEAKMEM\tMINUTES")
	rangeS := since.Seconds()
	for _, r := range rows {
		fmt.Fprintf(w, "%d\t%s\t%s\t%.1f\t%s\t%d%s\n",
			r.Pid, r.Name, formatCPUTime(r.CPUNs),
			float64(r.CPUNs)/1e9/rangeS*100,
			formatBytes(r.MemPeak), r.Minutes,
			map[bool]string{true: " †died", false: ""}[r.Died])
	}
	w.Flush()
	fmt.Printf("last %s · %d rows\n", *since, len(rows))
	return nil
}

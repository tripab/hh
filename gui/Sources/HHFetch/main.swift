// Throwaway Phase 6a smoke CLI: fetches config/status/top from a live daemon
// over the real socket and prints a compact summary.
//
//   swift run HHFetch [socket-path]

import Foundation
import HHProtocol

let sock = CommandLine.arguments.count > 1
    ? CommandLine.arguments[1]
    : HHClient.defaultSocketPath
let client = HHClient(socketPath: sock)

do {
    let cfg = try client.config()
    print("config: windows=\(cfg.windowsS)s tick=\(cfg.tickS)s k=\(cfg.k)")
    let st = try client.status()
    print("status: uptime=\(Int(st.uptimeS))s ticks=\(st.ticks) procs=\(st.procs) eperm=\(st.epermCount)")
    let top = try client.top(windowS: cfg.windowsS.first ?? 60, k: 5)
    print("top \(top.windowS)s:")
    for r in top.rows {
        let mem = Double(r.memBytes) / 1048576.0
        let buckets = r.spark.cpuPct.count
        let nulls = r.spark.cpuPct.filter { $0 == nil }.count
        let name = r.name.count > 30 ? String(r.name.prefix(30))
            : r.name.padding(toLength: 30, withPad: " ", startingAt: 0)
        print("  \(r.pid) \(name) " +
              String(format: "%6.1f%% %8.1fMB spark[%d buckets, %d null]",
                     r.cpuPct, mem, buckets, nulls))
    }
} catch {
    FileHandle.standardError.write("hh-fetch: \(error)\n".data(using: .utf8)!)
    exit(1)
}

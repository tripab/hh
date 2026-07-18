import Foundation
import HHProtocol

/// Presentation-only state (PLAN §2): everything shown is fetched from the
/// daemon each poll; the app holds no state the daemon doesn't have.
@MainActor
final class Model: ObservableObject {
    @Published var rows: [HHTopRow] = []
    @Published var windows: [Int] = []          // from `config`, never hardcoded
    @Published var selectedWindowS: Int = 60
    @Published var by: RankBy = .cpu
    @Published var filterText: String = ""      // bound to the text field
    @Published var daemonDown = true
    @Published var statusLine = "connecting…"

    enum RankBy: String, CaseIterable, Identifiable {
        case cpu, mem
        var id: String { rawValue }
        var label: String { self == .cpu ? "CPU" : "Memory" }
    }

    private let client = HHClient()
    private var appliedFilter = ""
    private var k = 10

    /// Debounced by the view (~300 ms) before being applied here.
    func applyFilter(_ text: String) async {
        appliedFilter = text
        await refresh()
    }

    /// One poll: fetch config on first success (or reconnect), then top+status.
    func refresh() async {
        let win = selectedWindowS
        let by = by.rawValue
        let filter = appliedFilter
        let client = client
        let needConfig = windows.isEmpty

        do {
            let fetched = try await Task.detached(priority: .utility) {
                () -> (HHConfig?, HHTopResponse, HHStatusResponse) in
                let cfg = needConfig ? try client.config().config : nil
                let top = try client.top(windowS: cfg?.windowsS.first ?? win,
                                         by: by, k: cfg?.k ?? 10, filter: filter)
                let st = try client.status()
                return (cfg, top, st)
            }.value

            if let cfg = fetched.0 {
                windows = cfg.windowsS
                k = cfg.k
                if !windows.contains(selectedWindowS) {
                    selectedWindowS = windows.first ?? 60
                }
            }
            rows = fetched.1.rows
            daemonDown = false
            let st = fetched.2
            let uptime = Duration.seconds(st.uptimeS).formatted(.units(allowed: [.days, .hours, .minutes], width: .narrow))
            statusLine = "daemon up \(uptime) · tick \(st.tickS.formatted())s · \(st.procs) procs · \(st.gaps) gaps"
                + (st.epermCount > 0 ? " · \(st.epermCount) eperm" : "")
        } catch {
            daemonDown = true
            rows = []
            windows = []
            statusLine = "\(error)"
        }
    }

    /// Poll loop (PLAN §8: ~2 s cadence). Runs for the lifetime of the view.
    func poll() async {
        while !Task.isCancelled {
            await refresh()
            try? await Task.sleep(for: .seconds(2))
        }
    }
}

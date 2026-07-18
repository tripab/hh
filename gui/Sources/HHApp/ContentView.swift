import Charts
import HHProtocol
import SwiftUI

struct ContentView: View {
    @EnvironmentObject var model: Model

    var body: some View {
        Group {
            if model.daemonDown {
                daemonDownView
            } else {
                table
            }
        }
        .toolbar { toolbarContent }
        .safeAreaInset(edge: .bottom) { footer }
        .task { await model.poll() }
        // ~300 ms debounce: re-fires whenever the text changes, cancelling
        // the previous sleeper (PLAN §8).
        .task(id: model.filterText) {
            try? await Task.sleep(for: .milliseconds(300))
            guard !Task.isCancelled else { return }
            await model.applyFilter(model.filterText)
        }
    }

    @ToolbarContentBuilder
    private var toolbarContent: some ToolbarContent {
        ToolbarItemGroup {
            Picker("Window", selection: $model.selectedWindowS) {
                ForEach(model.windows, id: \.self) { w in
                    Text(windowLabel(w)).tag(w)
                }
            }
            .pickerStyle(.segmented)
            .disabled(model.windows.isEmpty)
            .onChange(of: model.selectedWindowS) { Task { await model.refresh() } }

            Picker("Rank by", selection: $model.by) {
                ForEach(Model.RankBy.allCases) { by in
                    Text(by.label).tag(by)
                }
            }
            .pickerStyle(.segmented)
            .onChange(of: model.by) { Task { await model.refresh() } }

            TextField("Filter processes…", text: $model.filterText)
                .textFieldStyle(.roundedBorder)
                .frame(minWidth: 160)
        }
    }

    private var table: some View {
        Table(model.rows) {
            TableColumn("Process") { row in
                Text(row.name).help(row.path)
            }
            .width(min: 140, ideal: 220)
            TableColumn("PID") { row in
                Text(String(row.pid)).monospacedDigit()
            }
            .width(60)
            TableColumn("CPU %") { row in
                Text(String(format: "%.1f", row.cpuPct))
                    .monospacedDigit()
                    .frame(maxWidth: .infinity, alignment: .trailing)
            }
            .width(70)
            TableColumn("Memory") { row in
                Text(bytes(row.memBytes))
                    .monospacedDigit()
                    .help("peak \(bytes(row.memPeakBytes)) · avg \(bytes(row.memAvgBytes))")
                    .frame(maxWidth: .infinity, alignment: .trailing)
            }
            .width(90)
            TableColumn("Trend") { row in
                SparklineView(spark: row.spark, by: model.by)
                    .frame(height: 24)
            }
            .width(min: 120, ideal: 180)
        }
    }

    private var daemonDownView: some View {
        ContentUnavailableView {
            Label("daemon not running", systemImage: "bolt.slash")
        } description: {
            Text("Run `hh install` to set it up. The app never starts the daemon itself.")
        }
    }

    private var footer: some View {
        Text(model.statusLine)
            .font(.caption)
            .foregroundStyle(.secondary)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 10)
            .padding(.vertical, 4)
            .background(.bar)
    }

    private func windowLabel(_ s: Int) -> String {
        s % 60 == 0 ? "\(s / 60)m" : "\(s)s"
    }

    private func bytes(_ b: UInt64) -> String {
        ByteCountFormatter.string(fromByteCount: Int64(b), countStyle: .memory)
    }
}

/// One row's trend: a line over the window's buckets. `nil` buckets render
/// as gaps — consecutive non-nil runs become separate line series (PLAN §8).
struct SparklineView: View {
    let spark: HHSpark
    let by: Model.RankBy

    private var values: [Double?] { by == .cpu ? spark.cpuPct : spark.memBytes }

    private struct Point: Identifiable {
        let id: Int
        let bucket: Int
        let value: Double
        let segment: Int
    }

    private var points: [Point] {
        var pts: [Point] = []
        var segment = 0
        var inRun = false
        for (i, v) in values.enumerated() {
            if let v {
                if !inRun { segment += 1; inRun = true }
                pts.append(Point(id: i, bucket: i, value: v, segment: segment))
            } else {
                inRun = false
            }
        }
        return pts
    }

    var body: some View {
        Chart(points) { p in
            LineMark(
                x: .value("bucket", p.bucket),
                y: .value(by == .cpu ? "CPU %" : "bytes", p.value),
                series: .value("segment", p.segment)
            )
            .lineStyle(StrokeStyle(lineWidth: 1.2))
        }
        .chartXScale(domain: 0...max(1, values.count - 1))
        .chartXAxis(.hidden)
        .chartYAxis(.hidden)
        .chartLegend(.hidden)
    }
}

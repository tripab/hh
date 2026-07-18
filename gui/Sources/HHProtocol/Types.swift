// Codable mirrors of the Go wire types (internal/protocol/protocol.go).
// Any change here is a protocol change: bump the version and update Go types,
// fixtures, and both test suites in one commit (PLAN §6).

public let hhProtocolVersion = 1

public struct HHRequest: Codable, Equatable, Sendable {
    public var v: Int
    public var cmd: String
    public var windowS: Int?
    public var by: String?
    public var k: Int?
    public var filter: String?

    public init(cmd: String, windowS: Int? = nil, by: String? = nil,
                k: Int? = nil, filter: String? = nil) {
        self.v = hhProtocolVersion
        self.cmd = cmd
        self.windowS = windowS
        self.by = by
        self.k = k
        self.filter = filter
    }
}

/// Downsampled per-row trend; `nil` buckets had no samples (daemon asleep or
/// process not yet born / already dead) and must render as gaps, not zeros.
public struct HHSpark: Codable, Equatable, Sendable {
    public var bucketS: Double
    public var t0: Double // epoch seconds
    public var cpuPct: [Double?]
    public var memBytes: [Double?]
}

public struct HHTopRow: Codable, Equatable, Identifiable, Sendable {
    public var key: String // opaque "pid:start" identity token
    public var pid: Int32
    public var name: String
    public var path: String
    public var cpuPct: Double
    public var cpuNs: UInt64
    public var memBytes: UInt64
    public var memPeakBytes: UInt64
    public var memAvgBytes: UInt64
    public var spark: HHSpark

    public var id: String { key }
}

public struct HHTopResponse: Codable, Equatable, Sendable {
    public var v: Int
    public var generatedAt: Double // epoch seconds
    public var windowS: Int
    public var epermCount: UInt64
    public var rows: [HHTopRow]
}

public struct HHConfig: Codable, Equatable, Sendable {
    public var windowsS: [Int]
    public var tickS: Double
    public var k: Int
}

public struct HHStatusResponse: Codable, Equatable, Sendable {
    public var v: Int
    public var uptimeS: Double
    public var tickS: Double
    public var ticks: UInt64
    public var gaps: UInt64
    public var ringTicks: Int
    public var procs: Int
    public var epermCount: UInt64
    public var lastTickAt: Double
    public var config: HHConfig
}

/// Config response is the flattened config plus "v" (Go embeds the struct).
public struct HHConfigResponse: Codable, Equatable, Sendable {
    public var v: Int
    public var windowsS: [Int]
    public var tickS: Double
    public var k: Int

    public var config: HHConfig { HHConfig(windowsS: windowsS, tickS: tickS, k: k) }
}

public struct HHErrorResponse: Codable, Equatable, Sendable {
    public var v: Int
    public var error: String
}

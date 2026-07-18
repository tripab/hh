import Foundation
import XCTest
@testable import HHProtocol

/// The Swift half of the cross-language contract (PLAN §6): every fixture in
/// protocol/fixtures decodes into the typed structs and re-encodes to a
/// structurally identical JSON document. A field the Swift types drop or
/// rename shows up as a failure here.
final class FixtureTests: XCTestCase {

    static var fixturesDir: URL {
        // gui/Tests/HHProtocolTests/FixtureTests.swift → repo root → protocol/fixtures
        URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent() // HHProtocolTests
            .deletingLastPathComponent() // Tests
            .deletingLastPathComponent() // gui
            .appendingPathComponent("protocol/fixtures", isDirectory: true)
    }

    func fixtureFiles() throws -> [URL] {
        let files = try FileManager.default
            .contentsOfDirectory(at: Self.fixturesDir, includingPropertiesForKeys: nil)
            .filter { $0.pathExtension == "json" }
            .sorted { $0.lastPathComponent < $1.lastPathComponent }
        XCTAssertFalse(files.isEmpty, "no fixtures at \(Self.fixturesDir.path)")
        return files
    }

    /// Structural JSON equality via Foundation (NSNumber makes 2 == 2.0,
    /// null == NSNull, key order irrelevant).
    func assertJSONEqual(_ a: Data, _ b: Data, _ context: String) throws {
        let va = try JSONSerialization.jsonObject(with: a, options: [.fragmentsAllowed])
        let vb = try JSONSerialization.jsonObject(with: b, options: [.fragmentsAllowed])
        XCTAssertTrue((va as AnyObject).isEqual(vb),
                      "\(context):\n in: \(String(data: a, encoding: .utf8)!)\nout: \(String(data: b, encoding: .utf8)!)")
    }

    struct Pair: Decodable {
        let request: RawJSON
        let response: RawJSON
    }

    /// Captures the raw bytes of a nested JSON value so we can re-serialize
    /// the original for comparison.
    struct RawJSON: Decodable {
        let object: Any
        init(from decoder: Decoder) throws {
            let c = try decoder.singleValueContainer()
            object = try c.decode(AnyJSON.self).value
        }
        var data: Data {
            try! JSONSerialization.data(withJSONObject: object, options: [.fragmentsAllowed])
        }
    }

    enum AnyJSON: Decodable {
        case value(Any)
        var value: Any {
            if case .value(let v) = self { return v }
            fatalError()
        }
        init(from decoder: Decoder) throws {
            let c = try decoder.singleValueContainer()
            if c.decodeNil() { self = .value(NSNull()); return }
            if let b = try? c.decode(Bool.self) { self = .value(b); return }
            if let n = try? c.decode(Double.self) { self = .value(n); return }
            if let s = try? c.decode(String.self) { self = .value(s); return }
            if let a = try? c.decode([AnyJSON].self) { self = .value(a.map(\.value)); return }
            let d = try c.decode([String: AnyJSON].self)
            self = .value(d.mapValues(\.value))
        }
    }

    func testFixturesRoundTrip() throws {
        for file in try fixtureFiles() {
            let pair = try JSONDecoder().decode(Pair.self, from: Data(contentsOf: file))
            let name = file.lastPathComponent

            let req = try JSONDecoder().decode(HHRequest.self, from: pair.request.data)
            try assertJSONEqual(pair.request.data, JSONEncoder().encode(req),
                                "\(name) request round-trip")

            let respData = pair.response.data
            let reencoded: Data
            if let e = try? JSONDecoder().decode(HHErrorResponse.self, from: respData),
               !e.error.isEmpty {
                reencoded = try JSONEncoder().encode(e)
            } else {
                switch req.cmd {
                case "top":
                    reencoded = try JSONEncoder().encode(
                        JSONDecoder().decode(HHTopResponse.self, from: respData))
                case "status":
                    reencoded = try JSONEncoder().encode(
                        JSONDecoder().decode(HHStatusResponse.self, from: respData))
                case "config":
                    reencoded = try JSONEncoder().encode(
                        JSONDecoder().decode(HHConfigResponse.self, from: respData))
                default:
                    XCTFail("\(name): unknown cmd \(req.cmd)")
                    continue
                }
            }
            try assertJSONEqual(respData, reencoded, "\(name) response round-trip")
        }
    }

    func testSparkNullsDecodeAsNil() throws {
        let json = #"{"bucketS":2,"t0":100.5,"cpuPct":[null,1.5],"memBytes":[2.0,null]}"#
        let spark = try JSONDecoder().decode(HHSpark.self, from: Data(json.utf8))
        XCTAssertNil(spark.cpuPct[0])
        XCTAssertEqual(spark.cpuPct[1], 1.5)
        XCTAssertEqual(spark.memBytes[0], 2.0)
        XCTAssertNil(spark.memBytes[1])
    }

    func testRequestOmitsUnsetFields() throws {
        let data = try JSONEncoder().encode(HHRequest(cmd: "status"))
        let obj = try JSONSerialization.jsonObject(with: data) as! [String: Any]
        XCTAssertEqual(Set(obj.keys), ["v", "cmd"], "unset optionals must be omitted, not null")
    }
}

// swift-tools-version:5.9
import PackageDescription

let package = Package(
    name: "hh-gui",
    platforms: [.macOS(.v14)],
    targets: [
        // Socket client + Codable protocol types; the only contact surface
        // with the Go daemon (PLAN §6/§8).
        .target(name: "HHProtocol"),
        // Throwaway CLI to smoke-test the live socket (Phase 6a).
        .executableTarget(name: "HHFetch", dependencies: ["HHProtocol"]),
        // The GUI (Phase 6b). `make app` wraps the built binary into dist/HH.app.
        .executableTarget(name: "HHApp", dependencies: ["HHProtocol"]),
        .testTarget(name: "HHProtocolTests", dependencies: ["HHProtocol"]),
    ]
)

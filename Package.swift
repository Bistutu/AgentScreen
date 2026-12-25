// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "AgentScreen",
    defaultLocalization: "en",
    platforms: [.macOS(.v14)],
    products: [
        .library(name: "DisplayCore", targets: ["DisplayCore"]),
        .library(name: "AgentScreenKit", targets: ["AgentScreenKit"]),
        .executable(name: "agentscreen", targets: ["AgentScreenCLI"]),
    ],
    targets: [
        .target(
            name: "DisplayCore",
            swiftSettings: [.swiftLanguageMode(.v6)]
        ),
        .target(
            name: "VirtualDisplayBridge",
            cSettings: [.unsafeFlags(["-fobjc-arc"])],
            linkerSettings: [.linkedFramework("CoreGraphics")]
        ),
        .target(
            name: "AgentScreenKit",
            dependencies: ["DisplayCore", "VirtualDisplayBridge"],
            path: "Sources/AgentScreen",
            resources: [.process("Resources")],
            swiftSettings: [.swiftLanguageMode(.v6)]
        ),
        .executableTarget(
            name: "AgentScreenCLI",
            dependencies: ["AgentScreenKit"],
            path: "Sources/AgentScreenCLI",
            swiftSettings: [.swiftLanguageMode(.v6)]
        ),
        .executableTarget(
            name: "AgentScreenBenchmarks",
            dependencies: ["DisplayCore", "AgentScreenKit"],
            path: "Tests/AgentScreenBenchmarks",
            swiftSettings: [.swiftLanguageMode(.v6)]
        ),
        .testTarget(
            name: "DisplayCoreTests",
            dependencies: ["DisplayCore"],
            swiftSettings: [.swiftLanguageMode(.v6)]
        ),
        .testTarget(
            name: "AgentScreenTests",
            dependencies: ["DisplayCore", "AgentScreenKit"],
            swiftSettings: [.swiftLanguageMode(.v6)]
        ),
    ],
    swiftLanguageModes: [.v6]
)

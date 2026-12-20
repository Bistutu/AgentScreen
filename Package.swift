// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "AgentScreen",
    defaultLocalization: "en",
    platforms: [.macOS(.v14)],
    products: [.executable(name: "agentscreen", targets: ["AgentScreen"])],
    targets: [
        .target(name: "DisplayCore"),
        .target(
            name: "VirtualDisplayBridge",
            cSettings: [.unsafeFlags(["-fobjc-arc"])],
            linkerSettings: [.linkedFramework("CoreGraphics")]
        ),
        .executableTarget(
            name: "AgentScreen",
            dependencies: ["DisplayCore", "VirtualDisplayBridge"],
            resources: [.process("Resources")]
        ),
        .testTarget(name: "DisplayCoreTests", dependencies: ["DisplayCore"]),
    ],
    swiftLanguageModes: [.v5]
)

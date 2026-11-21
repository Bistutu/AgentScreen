// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Sideframe",
    defaultLocalization: "en",
    platforms: [.macOS(.v14)],
    products: [.executable(name: "sideframe", targets: ["Sideframe"])],
    targets: [
        .target(name: "DisplayCore"),
        .target(
            name: "VirtualDisplayBridge",
            cSettings: [.unsafeFlags(["-fobjc-arc"])],
            linkerSettings: [.linkedFramework("CoreGraphics")]
        ),
        .executableTarget(
            name: "Sideframe",
            dependencies: ["DisplayCore", "VirtualDisplayBridge"],
            resources: [.process("Resources")]
        ),
        .testTarget(name: "DisplayCoreTests", dependencies: ["DisplayCore"]),
    ],
    swiftLanguageModes: [.v5]
)

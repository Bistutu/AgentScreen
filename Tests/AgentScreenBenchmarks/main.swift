import CoreGraphics
import Darwin
import DisplayCore
import Foundation
import AgentScreenKit

struct BenchmarkResult: Codable {
    let name: String
    let iterations: Int
    let baselineMs: Double
    let optimizedMs: Double
    let speedup: Double
    let notes: String
}

struct BenchmarkReport: Codable {
    let generatedAt: String
    let hardwareInvocations: Int
    let results: [BenchmarkResult]
}

@inline(never)
func blackHole<T>(_ value: T) {
    withExtendedLifetime(value) {}
}

func measureMs(warmup: Int = 3, iterations: Int, _ body: () throws -> Void) rethrows -> Double {
    for _ in 0..<warmup { try body() }
    let start = DispatchTime.now().uptimeNanoseconds
    for _ in 0..<iterations { try body() }
    let end = DispatchTime.now().uptimeNanoseconds
    return Double(end - start) / 1_000_000.0
}

// MARK: - Baseline Reference Implementations (Pre-Optimization Patterns)

private func legacyParsePixelSize(_ text: String) -> PixelSize? {
    let parts = text.trimmingCharacters(in: .whitespacesAndNewlines)
        .lowercased()
        .split(separator: "x", omittingEmptySubsequences: false)
    guard parts.count == 2, let w = Int(parts[0]), let h = Int(parts[1]) else { return nil }
    return PixelSize(width: w, height: h)
}

private func legacyNaive1080pFrame(width: Int, height: Int, frameIndex: Int) -> CGImage? {
    let bytesPerRow = width * 4
    var buffer = [UInt8](repeating: 0x1C, count: bytesPerRow * height)
    let colorSpace = CGColorSpaceCreateDeviceRGB()
    guard let ctx = CGContext(
        data: &buffer,
        width: width,
        height: height,
        bitsPerComponent: 8,
        bytesPerRow: bytesPerRow,
        space: colorSpace,
        bitmapInfo: CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue
    ) else { return nil }
    ctx.setFillColor(red: 0.055, green: 0.086, blue: 0.11, alpha: 1)
    ctx.fill(CGRect(x: 0, y: 0, width: width, height: height))
    ctx.setStrokeColor(red: 0.15, green: 0.2, blue: 0.24, alpha: 1)
    ctx.setLineWidth(1)
    for x in stride(from: 0, to: width, by: 64) {
        ctx.move(to: CGPoint(x: x, y: 0))
        ctx.addLine(to: CGPoint(x: x, y: height))
    }
    for y in stride(from: 0, to: height, by: 64) {
        ctx.move(to: CGPoint(x: 0, y: y))
        ctx.addLine(to: CGPoint(x: width, y: y))
    }
    ctx.strokePath()
    let x = 120 + (frameIndex * 14) % max(1, width - 360)
    ctx.setFillColor(red: 0.58, green: 0.94, blue: 0.76, alpha: 1)
    ctx.fill(CGRect(x: x, y: 20, width: 220, height: 6))
    return ctx.makeImage()
}

private func makeSocketPair() throws -> (client: Int32, server: Int32) {
    var fds: [Int32] = [-1, -1]
    guard socketpair(AF_UNIX, SOCK_STREAM, 0, &fds) == 0 else {
        throw DisplayFailure(.transport, "socketpair failed: \(String(cString: strerror(errno)))")
    }
    return (fds[0], fds[1])
}

@MainActor
private final class BenchConnection: DisplayConnection {
    let displayID: UInt32
    let cachesGeometry: Bool
    private let rect: DisplayRect

    init(displayID: UInt32, rect: DisplayRect, cachesGeometry: Bool) {
        self.displayID = displayID
        self.rect = rect
        self.cachesGeometry = cachesGeometry
    }

    var bounds: DisplayRect? { rect }
    var visibleBounds: DisplayRect? {
        DisplayRect(x: rect.x, y: rect.y + 25, width: rect.width, height: rect.height - 25)
    }
    func disconnect() {}
}

@MainActor
private final class BenchBackend: DisplayBackend {
    let cachesGeometry: Bool
    private var nextID: UInt32 = 1

    init(cachesGeometry: Bool) {
        self.cachesGeometry = cachesGeometry
    }

    func connect(name: String, size: PixelSize, hiDPI: Bool) async throws -> any DisplayConnection {
        let id = nextID
        nextID += 1
        return BenchConnection(
            displayID: id,
            rect: DisplayRect(x: Int(id) * 1920, y: 0, width: size.width, height: size.height),
            cachesGeometry: cachesGeometry
        )
    }
}

@main
struct AgentScreenBenchmarksMain {
    static func main() async throws {
        let jsonMode = CommandLine.arguments.contains("--json")
        HardwareSafety.resetHardwareInvocationCountForTesting()

        let baseDate = Date(timeIntervalSince1970: 1_766_659_200)
        var sessions: [DisplaySession] = []
        for i in 1...6 {
            let s = DisplaySession(
                id: UUID(),
                name: "AgentScreen \(i)",
                displayID: MockDisplayEngine.baseDisplayID + UInt32(i),
                size: DisplayPreset.fhd1080.size,
                bounds: DisplayRect(x: 1440 + (i - 1) * 1920, y: 0, width: 1920, height: 1080),
                visibleBounds: DisplayRect(x: 1440 + (i - 1) * 1920, y: 25, width: 1920, height: 1055),
                expiresAt: baseDate.addingTimeInterval(Double(i * 600)),
                state: .online,
                scaleFactor: (i % 2 == 0) ? 2 : 1,
                createdAt: baseDate,
                backend: .mock
            )
            sessions.append(s)
        }
        let sixSessionResponse = DisplayResponse(sessions: sessions, revision: 42)
        var results: [BenchmarkResult] = []

        // 1. 2 MiB PNG Screenshot Framing: v1 JSON+Base64 vs v2 Raw Binary Attachment
        do {
            let png2MB = Data((0..<(2 * 1024 * 1024)).map { UInt8($0 & 0xFF) })
            let resp = DisplayResponse(
                session: sessions[0],
                png: png2MB,
                sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
                width: 1920,
                height: 1080,
                revision: 7
            )
            let iters = 40
            let baseMs = try measureMs(warmup: 2, iterations: iters) {
                let encoded = try DisplayJSON.encode(resp)
                let decoded = try DisplayJSON.decode(DisplayResponse.self, from: encoded)
                blackHole(decoded.png?.count ?? 0)
            }
            let optMs = try measureMs(warmup: 5, iterations: iters) {
                let packet = WireCodec.encodeResponseParts(resp, keepAlive: true)
                let meta = packet.headerAndMeta.subdata(in: WireCodec.headerSize..<packet.headerAndMeta.count)
                let decoded = try WireCodec.decodeResponsePayload(meta: meta, binary: packet.binaryAttachment)
                blackHole(decoded.png?.count ?? 0)
            }
            results.append(BenchmarkResult(
                name: "2 MiB PNG Screenshot Framing (JSON+Base64 vs v2 Binary)",
                iterations: iters,
                baselineMs: baseMs,
                optimizedMs: optMs,
                speedup: baseMs / max(optMs, 0.0001),
                notes: "Zero-Base64 scatter-gather attachment"
            ))
        }

        // 2. 1080p Synthetic Frame Pipeline (60 frames): Naive CGContext redraw vs Pooled Dirty-Rect
        do {
            let iters = 60
            let baseMs = measureMs(warmup: 1, iterations: iters) {
                blackHole(legacyNaive1080pFrame(width: 1920, height: 1080, frameIndex: 1))
            }
            let gen = SyntheticFrameGenerator(width: 1920, height: 1080, title: "Bench 1080p")
            _ = try gen.nextFrame() // Prime initial static backdrop blit
            let optMs = try measureMs(warmup: 5, iterations: iters) {
                let (buf, stats) = try gen.nextFrame()
                blackHole(buf.width + stats.dirtyPixelsWritten)
            }
            results.append(BenchmarkResult(
                name: "1080p Live Frame Pipeline (60 frames)",
                iterations: iters,
                baselineMs: baseMs,
                optimizedMs: optMs,
                speedup: baseMs / max(optMs, 0.0001),
                notes: "CVPixelBufferPool + <2% dirty-rect update"
            ))
        }

        // 3. WireCodec v2 TLV vs JSON+ISO8601 (6-session response encode+decode)
        do {
            let iters = 4_000
            let baseMs = try measureMs(warmup: 20, iterations: iters) {
                let data = try DisplayJSON.encode(sixSessionResponse)
                let decoded = try DisplayJSON.decode(DisplayResponse.self, from: data)
                blackHole(decoded.sessions?.count ?? 0)
            }
            let optMs = try measureMs(warmup: 50, iterations: iters) {
                let data = WireCodec.encodeResponseFrame(sixSessionResponse, keepAlive: true)
                let decoded = try WireCodec.decodeResponseFrame(data)
                blackHole(decoded.sessions?.count ?? 0)
            }
            results.append(BenchmarkResult(
                name: "6-Session RPC Codec (JSON vs WireCodec v2 TLV)",
                iterations: iters,
                baselineMs: baseMs,
                optimizedMs: optMs,
                speedup: baseMs / max(optMs, 0.0001),
                notes: "Stack-first zero-reflection binary TLV"
            ))
        }

        // 4. DisplayRegistry Steady-State list() + session(id:) (10k ops)
        do {
            let iters = 10_000
            let (baseMs, optMs) = try await Task { @MainActor () async throws -> (Double, Double) in
                let uncachedReg = DisplayRegistry(backend: BenchBackend(cachesGeometry: false))
                let cachedReg = DisplayRegistry(backend: BenchBackend(cachesGeometry: true))
                var uIDs: [UUID] = []
                var cIDs: [UUID] = []
                for i in 1...6 {
                    uIDs.append(try await uncachedReg.create(name: "U\(i)", size: DisplayPreset.fhd1080.size, ttl: 1800).id)
                    cIDs.append(try await cachedReg.create(name: "C\(i)", size: DisplayPreset.fhd1080.size, ttl: 1800).id)
                }
                let uTarget = uIDs[5]
                let cTarget = cIDs[5]

                let b = try measureMs(warmup: 20, iterations: iters) {
                    let list = uncachedReg.list()
                    let s = try uncachedReg.session(id: uTarget)
                    blackHole(list.count + Int(s.displayID))
                }
                let o = try measureMs(warmup: 20, iterations: iters) {
                    let list = cachedReg.list()
                    let s = try cachedReg.session(id: cTarget)
                    blackHole(list.count + Int(s.displayID))
                }
                return (b, o)
            }.value
            results.append(BenchmarkResult(
                name: "DisplayRegistry list()+session(id:) (10k ops)",
                iterations: iters,
                baselineMs: baseMs,
                optimizedMs: optMs,
                speedup: baseMs / max(optMs, 0.0001),
                notes: "O(1) cached snapshot + earliestDeadline fast check"
            ))
        }

        // 5. Fast Integer ISO8601 Date Formatting + Parsing (50k ops)
        do {
            let iters = 50_000
            let baseMs = measureMs(warmup: 50, iterations: iters) {
                let fmt = ISO8601DateFormatter()
                let s = fmt.string(from: baseDate)
                let d = fmt.date(from: s)
                blackHole(d?.timeIntervalSince1970 ?? 0)
            }
            let optMs = measureMs(warmup: 50, iterations: iters) {
                let s = DisplayJSON.formatISO8601(baseDate)
                let d = DisplayJSON.parseISO8601(s)
                blackHole(d?.timeIntervalSince1970 ?? 0)
            }
            results.append(BenchmarkResult(
                name: "ISO8601 Date Format + Parse (50k ops)",
                iterations: iters,
                baselineMs: baseMs,
                optimizedMs: optMs,
                speedup: baseMs / max(optMs, 0.0001),
                notes: "Hinnant integer calendar math (zero formatter alloc)"
            ))
        }

        // 6. Kernel Socketpair IPC Round-Trip (.list): Legacy v1 JSON vs v2 Keep-Alive
        // Run blocking client I/O off @MainActor so LocalServer's @MainActor handler never deadlocks against @main.
        do {
            let iters = 1_000
            let server = LocalServer(
                maxConcurrentConnections: 8,
                handle: { _ in sixSessionResponse }
            )
            defer { server.stop() }

            let (baseMs, optMs) = try await Task.detached(priority: .userInitiated) { () throws -> (Double, Double) in
                // Baseline: legacy v1 JSON one-shot per call over real kernel socketpair
                let b = try measureMs(warmup: 5, iterations: iters) {
                    let pair = try makeSocketPair()
                    WireFraming.configure(pair.client)
                    server.serveConnectedSocket(pair.server)
                    defer { Darwin.close(pair.client) }
                    let resp = try LocalClient.callLegacyV1(fd: pair.client, request: DisplayRequest(.list))
                    blackHole(resp.sessions?.count ?? 0)
                }

                // Optimized: v2 persistent keep-alive pool over single kernel socketpair
                let keepPair = try makeSocketPair()
                server.serveConnectedSocket(keepPair.server)
                let pool = LocalClientPool(connectedFD: keepPair.client)
                defer { pool.closeAll() }

                let o = try measureMs(warmup: 10, iterations: iters) {
                    let resp = try pool.call(DisplayRequest(.list))
                    blackHole(resp.sessions?.count ?? 0)
                }
                return (b, o)
            }.value
            results.append(BenchmarkResult(
                name: "Kernel Socketpair IPC Round-Trip (.list x1000)",
                iterations: iters,
                baselineMs: baseMs,
                optimizedMs: optMs,
                speedup: baseMs / max(optMs, 0.0001),
                notes: "Persistent v2 keep-alive vs v1 one-shot JSON"
            ))
        }

        // 7. PixelSize Resolution Parsing + Dashboard Revision Diffing (50k ops)
        do {
            let iters = 50_000
            let baseMs = measureMs(warmup: 50, iterations: iters) {
                let parsed = legacyParsePixelSize(" 1920x1080 ")
                blackHole(parsed?.width ?? 0)
            }
            let optMs = try measureMs(warmup: 50, iterations: iters) {
                let parsed = try PixelSize(parsing: " 1920x1080 ")
                blackHole(parsed.width)
            }
            results.append(BenchmarkResult(
                name: "PixelSize Resolution Parsing (50k ops)",
                iterations: iters,
                baselineMs: baseMs,
                optimizedMs: optMs,
                speedup: baseMs / max(optMs, 0.0001),
                notes: "Zero-allocation UTF-8 scanner"
            ))
        }

        // 8. Dashboard Unchanged-State Diffing (50k unchanged ticks on 6 displays)
        do {
            let iters = 50_000
            let (baseMs, optMs) = await MainActor.run { () -> (Double, Double) in
                let dashboard = Dashboard.fixture(sessions: sessions)
                let unchanged = DisplayEvent(
                    revision: dashboard.lastRevision,
                    kind: .snapshot,
                    sessions: sessions,
                    doctor: nil
                )
                let current = dashboard.sessions ?? []
                let selectedID = dashboard.selectedSessionID
                let b = measureMs(warmup: 50, iterations: iters) {
                    // Baseline: full O(N) structural session comparison + selection resolution + hub reconciliation map
                    let changed = (current != unchanged.sessions)
                    let next = DisplayUXMath.nextSelectedSessionID(current: selectedID, sessions: unchanged.sessions, preferred: nil)
                    let byID = Dictionary(uniqueKeysWithValues: unchanged.sessions.map { ($0.id, $0) })
                    blackHole((changed, next, byID.count))
                }
                let o = measureMs(warmup: 50, iterations: iters) {
                    let changed = dashboard.applyEvent(unchanged)
                    blackHole(changed)
                }
                return (b, o)
            }
            results.append(BenchmarkResult(
                name: "Dashboard Unchanged-State Diff (50k ticks, 6 displays)",
                iterations: iters,
                baselineMs: baseMs,
                optimizedMs: optMs,
                speedup: baseMs / max(optMs, 0.0001),
                notes: "O(1) revision short-circuit before @Published/reconcile"
            ))
        }

        precondition(HardwareSafety.hardwareInvocationCount == 0, "Benchmarks must NEVER invoke CGVirtualDisplay!")

        let report = BenchmarkReport(
            generatedAt: DisplayJSON.formatISO8601(Date()),
            hardwareInvocations: HardwareSafety.hardwareInvocationCount,
            results: results
        )

        if jsonMode {
            let data = try DisplayJSON.encode(report)
            print(String(decoding: data, as: UTF8.self))
        } else {
            print("AgentScreen Performance Benchmarks (Hardware Calls: \(report.hardwareInvocations))")
            print(String(repeating: "-", count: 96))
            for r in results {
                let line = String(
                    format: "%-54s | %8.2f ms -> %7.2f ms | %8.1fx | %@",
                    (r.name as NSString).utf8String!,
                    r.baselineMs,
                    r.optimizedMs,
                    r.speedup,
                    r.notes
                )
                print(line)
            }
        }
    }
}

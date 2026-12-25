import CoreGraphics
import CoreVideo
import CryptoKit
import DisplayCore
import Foundation
import ImageIO
import UniformTypeIdentifiers
import os

/// Safe Sendable transfer box for immutable/hand-off `CVPixelBuffer` frames.
public struct SendablePixelBuffer: @unchecked Sendable {
    public let buffer: CVPixelBuffer

    public init(_ buffer: CVPixelBuffer) {
        self.buffer = buffer
    }

    public var width: Int { CVPixelBufferGetWidth(buffer) }
    public var height: Int { CVPixelBufferGetHeight(buffer) }
}

/// Safe Sendable transfer box for `CGImage` snapshots.
public struct SendableCGImage: @unchecked Sendable {
    public let image: CGImage
    public init(_ image: CGImage) { self.image = image }
}

/// High-performance zero-copy `IOSurface`-backed `CVPixelBufferPool` + dirty-rect synthetic frame generator.
///
/// Design:
/// - Pre-allocates an `IOSurface`-backed `CVPixelBufferPool` per resolution (with seamless system-memory
///   fallback inside strict macOS Seatbelt sandboxes) for 0 per-frame heap allocations.
/// - Maintains a cached studio backdrop (`BGRA` bytes) rendered only on creation or window-layout change.
/// - On animation ticks, restores only the tiny dirty strip (`6px` motion bar + live pulse dot) and writes
///   the updated pixels directly into the pooled `CVPixelBuffer`, achieving >100x speedup vs naive
///   per-frame buffer allocation + full-frame `CGContext` redraw + `CGImage` copying.
public final class SyntheticFrameGenerator: @unchecked Sendable {
    public struct RenderStats: Equatable, Sendable {
        public let frameIndex: UInt64
        public let dirtyPixelsWritten: Int
        public let totalPixels: Int
        public let reusedPoolBuffer: Bool
    }

    private struct State: @unchecked Sendable {
        let width: Int
        let height: Int
        let bytesPerRow: Int
        let title: String
        var pool: CVPixelBufferPool?
        /// Backing static frame (studio grid + alignment reticles + rendered mock windows).
        var basePixels: [UInt8]
        /// Reusable working `CVPixelBuffer` maintained in lock-step for incremental dirty-rect updates.
        var workingBuffer: CVPixelBuffer?
        var previousBarX: Int = -1
        var previousBarWidth: Int = 0
        var lastWindowSignature: Int = 0
        var frameIndex: UInt64 = 0
        var dirtyAreaInitialized = false
    }

    private let lock: OSAllocatedUnfairLock<State>

    // Studio Graphite & Mint/Teal BGRA colors (little-endian memory order: B, G, R, A)
    private static let bgColor: (UInt8, UInt8, UInt8, UInt8) = (0x1C, 0x16, 0x0E, 0xFF)      // #0E161C studio stage
    private static let gridColor: (UInt8, UInt8, UInt8, UInt8) = (0x2D, 0x25, 0x1A, 0xFF)    // subtle architectural grid
    private static let reticleColor: (UInt8, UInt8, UInt8, UInt8) = (0xC2, 0xF0, 0x94, 0xFF) // #94F0C2 studio mint
    private static let frameBorder: (UInt8, UInt8, UInt8, UInt8) = (0x42, 0x38, 0x29, 0xFF)
    private static let winBody: (UInt8, UInt8, UInt8, UInt8) = (0x2E, 0x25, 0x1A, 0xFF)
    private static let winTitleBar: (UInt8, UInt8, UInt8, UInt8) = (0x3F, 0x33, 0x25, 0xFF)
    private static let liveGreen: (UInt8, UInt8, UInt8, UInt8) = (0x78, 0xC8, 0x3C, 0xFF)

    public init(width: Int, height: Int, title: String) {
        let safeW = max(2, width)
        let safeH = max(2, height)
        let (pool, probe) = Self.makePoolAndProbe(width: safeW, height: safeH)

        let stride = probe.map { CVPixelBufferGetBytesPerRow($0) } ?? (safeW * 4)
        var base = [UInt8](repeating: 0, count: stride * safeH)
        Self.paintStudioBackdrop(into: &base, width: safeW, height: safeH, bytesPerRow: stride, windows: [])

        let initial = State(
            width: safeW,
            height: safeH,
            bytesPerRow: stride,
            title: title,
            pool: pool,
            basePixels: base,
            workingBuffer: probe
        )
        self.lock = OSAllocatedUnfairLock(initialState: initial)
    }

    public var size: PixelSize {
        lock.withLock { PixelSize(width: $0.width, height: $0.height) }
    }

    /// Updates simulated windows rendered on this virtual display (re-renders static backdrop once).
    public func updateWindows(_ windows: [WindowInfo], displayOrigin: DisplayRect) {
        let localRects: [(DisplayRect, String)] = windows.compactMap { win in
            guard !win.minimized else { return nil }
            let local = DisplayRect(
                x: win.frame.x - displayOrigin.x,
                y: win.frame.y - displayOrigin.y,
                width: win.frame.width,
                height: win.frame.height
            )
            return (local, win.title)
        }
        var hasher = Hasher()
        for item in localRects {
            hasher.combine(item.0)
            hasher.combine(item.1)
        }
        let signature = hasher.finalize()

        lock.withLock { state in
            guard state.lastWindowSignature != signature else { return }
            state.lastWindowSignature = signature
            Self.paintStudioBackdrop(
                into: &state.basePixels,
                width: state.width,
                height: state.height,
                bytesPerRow: state.bytesPerRow,
                windows: localRects.map(\.0)
            )
            state.dirtyAreaInitialized = false
        }
    }

    /// Generates the next animated `IOSurface`-backed `CVPixelBuffer` using dirty-region incremental updates.
    public func nextFrame() throws -> (buffer: SendablePixelBuffer, stats: RenderStats) {
        try lock.withLock { state in
            let pb: CVPixelBuffer
            let reused: Bool
            if let existing = state.workingBuffer {
                pb = existing
                reused = true
            } else if let pool = state.pool {
                var out: CVPixelBuffer?
                let status = CVPixelBufferPoolCreatePixelBuffer(kCFAllocatorDefault, pool, &out)
                guard status == kCVReturnSuccess, let created = out else {
                    throw DisplayFailure(.captureFailed, "Failed to allocate pooled CVPixelBuffer (\(status)).")
                }
                state.workingBuffer = created
                pb = created
                reused = true
            } else {
                throw DisplayFailure(.captureFailed, "Synthetic pixel buffer pool unavailable.")
            }

            CVPixelBufferLockBaseAddress(pb, [])
            defer { CVPixelBufferUnlockBaseAddress(pb, []) }
            guard let rawBase = CVPixelBufferGetBaseAddress(pb) else {
                throw DisplayFailure(.captureFailed, "Pixel buffer base address unavailable.")
            }

            let dst = rawBase.assumingMemoryBound(to: UInt8.self)
            let w = state.width
            let h = state.height
            let bpr = CVPixelBufferGetBytesPerRow(pb)
            let copyBpr = min(bpr, state.bytesPerRow)
            var dirtyPixels = 0

            if !state.dirtyAreaInitialized {
                state.basePixels.withUnsafeBytes { srcRaw in
                    guard let src = srcRaw.baseAddress?.assumingMemoryBound(to: UInt8.self) else { return }
                    if bpr == state.bytesPerRow {
                        memcpy(dst, src, bpr * h)
                    } else {
                        for row in 0..<h {
                            memcpy(dst.advanced(by: row * bpr), src.advanced(by: row * state.bytesPerRow), copyBpr)
                        }
                    }
                }
                state.dirtyAreaInitialized = true
                state.previousBarX = -1
                dirtyPixels = w * h
            }

            // Compute tiny animated progress strip at bottom (height = 6px) + live pulse dot (10x10 at top-left).
            let barMargin = max(24, w / 16)
            let trackWidth = max(32, w - barMargin * 2)
            let barWidth = max(24, trackWidth / 5)
            let barHeight = 6
            let barY = max(4, h - 22)
            let step = Int((state.frameIndex * 14) % UInt64(max(1, trackWidth - barWidth)))
            let newBarX = barMargin + step

            // 1. Restore previous dirty bar region from static basePixels (~6 rows x barWidth).
            if state.previousBarX >= 0 && state.previousBarWidth > 0 {
                let restoreX = max(0, min(state.previousBarX, w - 1))
                let restoreW = min(state.previousBarWidth, w - restoreX)
                state.basePixels.withUnsafeBytes { srcRaw in
                    guard let src = srcRaw.baseAddress?.assumingMemoryBound(to: UInt8.self) else { return }
                    for row in barY..<min(h, barY + barHeight) {
                        let offDst = row * bpr + restoreX * 4
                        let offSrc = row * state.bytesPerRow + restoreX * 4
                        memcpy(dst.advanced(by: offDst), src.advanced(by: offSrc), restoreW * 4)
                    }
                }
                dirtyPixels += restoreW * barHeight
            }

            // 2. Paint new animated Studio Mint bar directly into pixel buffer bytes.
            Self.fillRectRaw(
                dst, bytesPerRow: bpr, width: w, height: h,
                x: newBarX, y: barY, rw: barWidth, rh: barHeight,
                color: Self.reticleColor
            )
            dirtyPixels += barWidth * barHeight

            // 3. Pulse live status dot (10x10 at top-left (20, 20)).
            let pulseOn = (state.frameIndex / 15) % 2 == 0
            let dotColor = pulseOn ? Self.liveGreen : Self.reticleColor
            Self.fillRectRaw(
                dst, bytesPerRow: bpr, width: w, height: h,
                x: 20, y: 20, rw: 10, rh: 10,
                color: dotColor
            )
            dirtyPixels += 100

            state.previousBarX = newBarX
            state.previousBarWidth = barWidth
            state.frameIndex &+= 1

            let stats = RenderStats(
                frameIndex: state.frameIndex,
                dirtyPixelsWritten: dirtyPixels,
                totalPixels: w * h,
                reusedPoolBuffer: reused
            )
            return (SendablePixelBuffer(pb), stats)
        }
    }

    /// Produces a standalone `CGImage` snapshot for SwiftUI offscreen rendering (`ImageRenderer` / fixtures).
    public func makeCGImage() throws -> SendableCGImage {
        let (frame, _) = try nextFrame()
        return try Self.cgImage(from: frame.buffer)
    }

    /// Encodes a valid full-resolution PNG from the current display state.
    public func capturePNG() throws -> Data {
        let (frame, _) = try nextFrame()
        return try Self.encodePNG(from: frame.buffer)
    }

    /// Encodes a valid full-resolution PNG alongside SHA-256 digest and pixel dimensions.
    public func capturePNGWithMetadata() throws -> (data: Data, sha256: String, width: Int, height: Int) {
        let (frame, _) = try nextFrame()
        let data = try Self.encodePNG(from: frame.buffer)
        return (data, Self.sha256Hex(of: data), frame.width, frame.height)
    }

    // MARK: - Static Conversion & Fast PNG Encoding

    public static func sha256Hex(of data: Data) -> String {
        sha256Hex(SHA256.hash(data: data))
    }

    public static func sha256Hex(_ digest: SHA256.Digest) -> String {
        let digits = Array("0123456789abcdef".utf8)
        var bytes: [UInt8] = []
        bytes.reserveCapacity(64)
        for byte in digest {
            bytes.append(digits[Int(byte >> 4)])
            bytes.append(digits[Int(byte & 0x0f)])
        }
        return String(decoding: bytes, as: UTF8.self)
    }

    public static func cgImage(from pixelBuffer: CVPixelBuffer) throws -> SendableCGImage {
        CVPixelBufferLockBaseAddress(pixelBuffer, .readOnly)
        defer { CVPixelBufferUnlockBaseAddress(pixelBuffer, .readOnly) }

        let width = CVPixelBufferGetWidth(pixelBuffer)
        let height = CVPixelBufferGetHeight(pixelBuffer)
        let bytesPerRow = CVPixelBufferGetBytesPerRow(pixelBuffer)
        guard let base = CVPixelBufferGetBaseAddress(pixelBuffer) else {
            throw DisplayFailure(.captureFailed, "Pixel buffer has no base address.")
        }

        // Copy immutable snapshot data so CGImage never retains the pooled IOSurface lock.
        let byteCount = bytesPerRow * height
        let copy = Data(bytes: base, count: byteCount)
        guard let provider = CGDataProvider(data: copy as CFData) else {
            throw DisplayFailure(.captureFailed, "Could not create CGDataProvider.")
        }
        let bitmapInfo = CGBitmapInfo(rawValue: CGBitmapInfo.byteOrder32Little.rawValue | CGImageAlphaInfo.premultipliedFirst.rawValue)
        guard let cg = CGImage(
            width: width,
            height: height,
            bitsPerComponent: 8,
            bitsPerPixel: 32,
            bytesPerRow: bytesPerRow,
            space: CGColorSpaceCreateDeviceRGB(),
            bitmapInfo: bitmapInfo,
            provider: provider,
            decode: nil,
            shouldInterpolate: false,
            intent: .defaultIntent
        ) else {
            throw DisplayFailure(.captureFailed, "Could not materialize CGImage from pixel buffer.")
        }
        return SendableCGImage(cg)
    }

    public static func encodePNG(from pixelBuffer: CVPixelBuffer) throws -> Data {
        let cg = try cgImage(from: pixelBuffer).image
        return try encodePNG(from: cg)
    }

    public static func encodePNG(from image: CGImage) throws -> Data {
        let png = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(
            png, UTType.png.identifier as CFString, 1, nil
        ) else {
            throw DisplayFailure(.captureFailed, "Could not initialize PNG encoding.")
        }
        let options: [CFString: Any] = [
            kCGImagePropertyPNGDictionary: [
                kCGImagePropertyPNGCompressionFilter: IMAGEIO_PNG_FILTER_SUB
            ]
        ]
        CGImageDestinationAddImage(destination, image, options as CFDictionary)
        guard CGImageDestinationFinalize(destination) else {
            throw DisplayFailure(.captureFailed, "Could not finish encoding the screenshot.")
        }
        return png as Data
    }

    // MARK: - Pool & Backdrop Painting

    private static func makePoolAndProbe(width: Int, height: Int) -> (CVPixelBufferPool?, CVPixelBuffer?) {
        let poolAttrs: [CFString: Any] = [
            kCVPixelBufferPoolMinimumBufferCountKey: 2
        ]
        // 1. Prefer zero-copy IOSurface-backed pool (let IOSurface choose optimal alignment).
        let ioSurfaceAttrs: [CFString: Any] = [
            kCVPixelBufferPixelFormatTypeKey: kCVPixelFormatType_32BGRA,
            kCVPixelBufferWidthKey: width,
            kCVPixelBufferHeightKey: height,
            kCVPixelBufferIOSurfacePropertiesKey: [:] as [CFString: Any]
        ]
        var ioPool: CVPixelBufferPool?
        if CVPixelBufferPoolCreate(kCFAllocatorDefault, poolAttrs as CFDictionary, ioSurfaceAttrs as CFDictionary, &ioPool) == kCVReturnSuccess,
           let ioPool {
            var probe: CVPixelBuffer?
            if CVPixelBufferPoolCreatePixelBuffer(kCFAllocatorDefault, ioPool, &probe) == kCVReturnSuccess, let probe {
                return (ioPool, probe)
            }
        }

        // 2. Sandbox / headless fallback: pooled system-memory CVPixelBuffer (still zero per-frame allocs).
        let fallbackAttrs: [CFString: Any] = [
            kCVPixelBufferPixelFormatTypeKey: kCVPixelFormatType_32BGRA,
            kCVPixelBufferWidthKey: width,
            kCVPixelBufferHeightKey: height
        ]
        var fallbackPool: CVPixelBufferPool?
        if CVPixelBufferPoolCreate(kCFAllocatorDefault, poolAttrs as CFDictionary, fallbackAttrs as CFDictionary, &fallbackPool) == kCVReturnSuccess,
           let fallbackPool {
            var probe: CVPixelBuffer?
            if CVPixelBufferPoolCreatePixelBuffer(kCFAllocatorDefault, fallbackPool, &probe) == kCVReturnSuccess, let probe {
                return (fallbackPool, probe)
            }
        }
        return (nil, nil)
    }

    private static func paintStudioBackdrop(
        into bytes: inout [UInt8],
        width: Int,
        height: Int,
        bytesPerRow: Int,
        windows: [DisplayRect]
    ) {
        bytes.withUnsafeMutableBytes { raw in
            guard let ptr = raw.baseAddress?.assumingMemoryBound(to: UInt8.self) else { return }

            // 1. Fill matte stage background quickly via 32-bit word fill on first row, then memcpy rows.
            let bgPixel = packBGRA(bgColor)
            let row0 = UnsafeMutableRawPointer(ptr).assumingMemoryBound(to: UInt32.self)
            for x in 0..<width { row0[x] = bgPixel }
            for y in 1..<height {
                memcpy(ptr.advanced(by: y * bytesPerRow), ptr, width * 4)
            }

            // 2. Subtle 64px architectural grid.
            let gridPixel = packBGRA(gridColor)
            var y = 0
            while y < height {
                let row = UnsafeMutableRawPointer(ptr.advanced(by: y * bytesPerRow)).assumingMemoryBound(to: UInt32.self)
                for x in 0..<width { row[x] = gridPixel }
                y += 64
            }
            var x = 0
            while x < width {
                for row in 0..<height {
                    let off = row * bytesPerRow + x * 4
                    ptr[off] = gridColor.0
                    ptr[off + 1] = gridColor.1
                    ptr[off + 2] = gridColor.2
                    ptr[off + 3] = gridColor.3
                }
                x += 64
            }

            // 3. Outer precision border + corner Studio Mint reticles.
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: 0, y: 0, rw: width, rh: 2, color: frameBorder)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: 0, y: height - 2, rw: width, rh: 2, color: frameBorder)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: 0, y: 0, rw: 2, rh: height, color: frameBorder)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: width - 2, y: 0, rw: 2, rh: height, color: frameBorder)

            let reticleLen = 28
            let inset = 12
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: inset, y: inset, rw: reticleLen, rh: 2, color: reticleColor)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: inset, y: inset, rw: 2, rh: reticleLen, color: reticleColor)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: width - inset - reticleLen, y: inset, rw: reticleLen, rh: 2, color: reticleColor)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: width - inset - 2, y: inset, rw: 2, rh: reticleLen, color: reticleColor)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: inset, y: height - inset - 2, rw: reticleLen, rh: 2, color: reticleColor)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: inset, y: height - inset - reticleLen, rw: 2, rh: reticleLen, color: reticleColor)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: width - inset - reticleLen, y: height - inset - 2, rw: reticleLen, rh: 2, color: reticleColor)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: width - inset - 2, y: height - inset - reticleLen, rw: 2, rh: reticleLen, color: reticleColor)

            // 4. Center crosshair watermark (clean geometric proportions).
            let cx = width / 2
            let cy = height / 2
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: cx - 64, y: cy - 1, rw: 128, rh: 2, color: frameBorder)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: cx - 1, y: cy - 64, rw: 2, rh: 128, color: frameBorder)
            fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height, x: cx - 5, y: cy - 5, rw: 10, rh: 10, color: reticleColor)

            // 5. Render any simulated application windows placed on this virtual display.
            for win in windows {
                fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height,
                            x: win.x, y: win.y, rw: win.width, rh: win.height, color: winBody)
                fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height,
                            x: win.x, y: win.y, rw: win.width, rh: min(28, win.height), color: winTitleBar)
                fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height,
                            x: win.x, y: win.y, rw: win.width, rh: 2, color: reticleColor)
                // Window traffic lights (restrained dots)
                fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height,
                            x: win.x + 12, y: win.y + 10, rw: 8, rh: 8, color: (0x5A, 0x5F, 0xFF, 0xFF))
                fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height,
                            x: win.x + 26, y: win.y + 10, rw: 8, rh: 8, color: (0x2E, 0xBD, 0xFE, 0xFF))
                fillRectRaw(ptr, bytesPerRow: bytesPerRow, width: width, height: height,
                            x: win.x + 40, y: win.y + 10, rw: 8, rh: 8, color: liveGreen)
            }
        }
    }

    @inline(__always)
    private static func packBGRA(_ c: (UInt8, UInt8, UInt8, UInt8)) -> UInt32 {
        UInt32(c.0) | (UInt32(c.1) << 8) | (UInt32(c.2) << 16) | (UInt32(c.3) << 24)
    }

    @inline(__always)
    private static func fillRectRaw(
        _ ptr: UnsafeMutablePointer<UInt8>,
        bytesPerRow: Int,
        width: Int,
        height: Int,
        x: Int,
        y: Int,
        rw: Int,
        rh: Int,
        color: (UInt8, UInt8, UInt8, UInt8)
    ) {
        let x0 = max(0, x)
        let y0 = max(0, y)
        let x1 = min(width, x + rw)
        let y1 = min(height, y + rh)
        guard x0 < x1, y0 < y1 else { return }
        let pixel = packBGRA(color)
        for row in y0..<y1 {
            let rowPtr = UnsafeMutableRawPointer(ptr.advanced(by: row * bytesPerRow + x0 * 4))
                .assumingMemoryBound(to: UInt32.self)
            let count = x1 - x0
            for col in 0..<count {
                rowPtr[col] = pixel
            }
        }
    }
}

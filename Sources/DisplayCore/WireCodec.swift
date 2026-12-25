import Foundation

/// Compact zero-reflection binary wire codec (Protocol v2) with raw binary attachment framing.
///
/// Frame layout (12-byte fixed big-endian header):
/// - Byte 0:      `0x41` ('A') magic (disjoint from v1 big-endian length header whose byte 0 is <= 0x03)
/// - Byte 1:      `0x02` wire version
/// - Byte 2:      Message kind (`1` = request, `2` = response, `3` = event)
/// - Byte 3:      Flags (`bit 0` = keepAlive, `bit 1` = hasBinaryAttachment)
/// - Bytes 4..7:  `metaLength` (`UInt32` big-endian)
/// - Bytes 8..11: `binaryLength` (`UInt32` big-endian)
/// - Followed by `metaLength` bytes of compact fixed-width little-endian TLV metadata
/// - Followed by `binaryLength` bytes of raw binary payload (e.g., PNG with zero Base64 overhead)
public struct WirePacket: Sendable {
    public let headerAndMeta: Data
    public let binaryAttachment: Data?

    public init(headerAndMeta: Data, binaryAttachment: Data? = nil) {
        self.headerAndMeta = headerAndMeta
        self.binaryAttachment = binaryAttachment
    }

    public var totalByteCount: Int {
        headerAndMeta.count + (binaryAttachment?.count ?? 0)
    }

    /// Materializes a single contiguous frame (useful for in-memory tests or single-buffer writes).
    public func combined() -> Data {
        guard let binaryAttachment, !binaryAttachment.isEmpty else { return headerAndMeta }
        var out = Data()
        out.reserveCapacity(headerAndMeta.count + binaryAttachment.count)
        out.append(headerAndMeta)
        out.append(binaryAttachment)
        return out
    }
}

public enum WireCodec {
    public static let magic: UInt8 = 0x41 // 'A' (AgentScreen v2; disjoint from v1 4-byte length <= 0x03000000)
    public static let version: UInt8 = 0x02
    public static let headerSize = 12
    private static let smallStackLimit = 1024
    private static let mediumStackLimit = 4096

    public enum MessageKind: UInt8, Sendable {
        case request = 1
        case response = 2
        case event = 3
    }

    public struct Flags: OptionSet, Sendable {
        public let rawValue: UInt8
        public init(rawValue: UInt8) { self.rawValue = rawValue }
        public static let keepAlive = Flags(rawValue: 1 << 0)
        public static let hasBinary = Flags(rawValue: 1 << 1)
    }

    // MARK: - Public Encode/Decode Entry Points

    public static func encodeRequestFrame(_ request: DisplayRequest, keepAlive: Bool = true) -> Data {
        let flags: Flags = keepAlive ? [.keepAlive] : []
        // Ultra-fast path for parameterless requests (e.g., `.list`, `.doctor`, `.closeAll`, `.subscribe`).
        if request.id == nil && request.name == nil && request.size == nil && request.ttl == nil
            && request.pid == nil && request.window == nil && request.outputPath == nil
            && request.hiDPI == nil && request.persist == nil && request.fitIfNeeded == nil
            && request.force == nil {
            var raw: (UInt8, UInt8, UInt8, UInt8, UInt8, UInt8, UInt8, UInt8,
                      UInt8, UInt8, UInt8, UInt8, UInt8, UInt8, UInt8, UInt8) = (
                magic, version, MessageKind.request.rawValue, flags.rawValue,
                0, 0, 0, 4,
                0, 0, 0, 0,
                UInt8(clamping: request.version), operationByte(request.operation), 0, 0
            )
            return withUnsafeBytes(of: &raw) { Data(bytes: $0.baseAddress!, count: 16) }
        }
        return withUnsafeTemporaryAllocation(byteCount: 256, alignment: 8) { raw in
            let base = raw.baseAddress!.assumingMemoryBound(to: UInt8.self)
            var w = StackWriter(base: base, capacity: 256)
            writeRequest(request, into: &w)
            w.writeHeader(kind: .request, flags: flags, binaryLength: 0)
            return w.finishData()
        }
    }

    public static func decodeRequestFrame(_ frame: Data) throws -> DisplayRequest {
        try frame.withUnsafeBytes { raw in
            let header = try parseHeader(raw, expectedKind: .request)
            let base = raw.baseAddress!.advanced(by: headerSize)
            var reader = BinaryReader(ptr: base, count: header.metaLen)
            return try readRequest(from: &reader)
        }
    }

    public static func decodeRequestPayload(_ meta: Data) throws -> DisplayRequest {
        try meta.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else {
                throw DisplayFailure(.transport, "Empty request payload.")
            }
            var reader = BinaryReader(ptr: base, count: raw.count)
            return try readRequest(from: &reader)
        }
    }

    /// Encodes response metadata + header on stack (zero malloc/memset) while keeping
    /// `response.png` as a zero-copy attachment slice.
    public static func encodeResponseParts(_ response: DisplayResponse, keepAlive: Bool = true) -> WirePacket {
        let binLen = UInt32(response.png?.count ?? 0)
        var flags: Flags = keepAlive ? [.keepAlive] : []
        if binLen > 0 { flags.insert(.hasBinary) }
        let headerAndMeta = encodeResponseHeaderAndMeta(response, flags: flags, binaryLength: binLen)
        return WirePacket(headerAndMeta: headerAndMeta, binaryAttachment: binLen > 0 ? response.png : nil)
    }

    public static func encodeResponseFrame(_ response: DisplayResponse, keepAlive: Bool = true) -> Data {
        let binLen = UInt32(response.png?.count ?? 0)
        var flags: Flags = keepAlive ? [.keepAlive] : []
        if binLen > 0 { flags.insert(.hasBinary) }
        let headerAndMeta = encodeResponseHeaderAndMeta(response, flags: flags, binaryLength: binLen)
        guard binLen > 0, let attachment = response.png else {
            return headerAndMeta
        }
        var out = Data()
        out.reserveCapacity(headerAndMeta.count + attachment.count)
        out.append(headerAndMeta)
        out.append(attachment)
        return out
    }

    @inline(__always)
    private static func encodeResponseHeaderAndMeta(
        _ response: DisplayResponse,
        flags: Flags,
        binaryLength: UInt32
    ) -> Data {
        let sessionCount = (response.sessions?.count ?? 0) + (response.session != nil ? 1 : 0)
        let eventSessions = response.event?.sessions.count ?? 0
        let totalSessions = sessionCount + eventSessions

        if totalSessions <= 8 && response.error == nil && response.path == nil {
            return withUnsafeTemporaryAllocation(byteCount: smallStackLimit, alignment: 8) { raw in
                let base = raw.baseAddress!.assumingMemoryBound(to: UInt8.self)
                var w = StackWriter(base: base, capacity: smallStackLimit)
                writeResponseMeta(response, into: &w)
                w.writeHeader(kind: .response, flags: flags, binaryLength: binaryLength)
                return w.finishData()
            }
        }
        if totalSessions <= 24 && response.error == nil {
            return withUnsafeTemporaryAllocation(byteCount: mediumStackLimit, alignment: 8) { raw in
                let base = raw.baseAddress!.assumingMemoryBound(to: UInt8.self)
                var w = StackWriter(base: base, capacity: mediumStackLimit)
                writeResponseMeta(response, into: &w)
                w.writeHeader(kind: .response, flags: flags, binaryLength: binaryLength)
                return w.finishData()
            }
        }
        let est = headerSize + 192 + totalSessions * 128
        return encodeGrowing(initialCapacity: est, kind: .response, flags: flags, binaryLength: binaryLength) { w in
            writeResponseMeta(response, into: &w)
        }
    }

    public static func decodeResponseFrame(_ frame: Data) throws -> DisplayResponse {
        try frame.withUnsafeBytes { raw in
            let header = try parseHeader(raw, expectedKind: .response)
            let base = raw.baseAddress!.advanced(by: headerSize)
            var reader = BinaryReader(ptr: base, count: header.metaLen)
            var response = try readResponseMeta(from: &reader)
            if header.binLen > 0 {
                let start = frame.startIndex + headerSize + header.metaLen
                response.png = frame[start..<(start + header.binLen)]
            }
            return response
        }
    }

    public static func decodeResponsePayload(meta: Data, binary: Data?) throws -> DisplayResponse {
        try meta.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else {
                throw DisplayFailure(.transport, "Empty response payload.")
            }
            var reader = BinaryReader(ptr: base, count: raw.count)
            var response = try readResponseMeta(from: &reader)
            if let binary, !binary.isEmpty {
                response.png = binary
            }
            return response
        }
    }

    public static func encodeEventFrame(_ event: DisplayEvent) -> Data {
        if event.sessions.count <= 8 {
            return withUnsafeTemporaryAllocation(byteCount: smallStackLimit, alignment: 8) { raw in
                let base = raw.baseAddress!.assumingMemoryBound(to: UInt8.self)
                var w = StackWriter(base: base, capacity: smallStackLimit)
                writeEvent(event, into: &w)
                w.writeHeader(kind: .event, flags: [.keepAlive], binaryLength: 0)
                return w.finishData()
            }
        }
        if event.sessions.count <= 24 {
            return withUnsafeTemporaryAllocation(byteCount: mediumStackLimit, alignment: 8) { raw in
                let base = raw.baseAddress!.assumingMemoryBound(to: UInt8.self)
                var w = StackWriter(base: base, capacity: mediumStackLimit)
                writeEvent(event, into: &w)
                w.writeHeader(kind: .event, flags: [.keepAlive], binaryLength: 0)
                return w.finishData()
            }
        }
        let est = headerSize + 64 + event.sessions.count * 128
        return encodeGrowing(initialCapacity: est, kind: .event, flags: [.keepAlive], binaryLength: 0) { w in
            writeEvent(event, into: &w)
        }
    }

    public static func decodeEventFrame(_ frame: Data) throws -> DisplayEvent {
        try frame.withUnsafeBytes { raw in
            let header = try parseHeader(raw, expectedKind: .event)
            let base = raw.baseAddress!.advanced(by: headerSize)
            var reader = BinaryReader(ptr: base, count: header.metaLen)
            return try readEvent(from: &reader)
        }
    }

    public static func decodeEventPayload(_ meta: Data) throws -> DisplayEvent {
        try meta.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else {
                throw DisplayFailure(.transport, "Empty event payload.")
            }
            var reader = BinaryReader(ptr: base, count: raw.count)
            return try readEvent(from: &reader)
        }
    }

    private static func encodeGrowing(
        initialCapacity: Int,
        kind: MessageKind,
        flags: Flags,
        binaryLength: UInt32,
        body: (inout StackWriter) -> Void
    ) -> Data {
        let cap = max(256, initialCapacity)
        let buf = malloc(cap)!.assumingMemoryBound(to: UInt8.self)
        var w = StackWriter(heapBase: buf, capacity: cap)
        body(&w)
        w.writeHeader(kind: kind, flags: flags, binaryLength: binaryLength)
        return w.finishData()
    }

    @inline(__always)
    private static func parseHeader(_ raw: UnsafeRawBufferPointer, expectedKind: MessageKind) throws -> (metaLen: Int, binLen: Int) {
        guard _fastPath(raw.count >= headerSize) else {
            throw DisplayFailure(.transport, "Truncated AgentScreen wire frame.")
        }
        let m = raw.loadUnaligned(fromByteOffset: 0, as: UInt8.self)
        let v = raw.loadUnaligned(fromByteOffset: 1, as: UInt8.self)
        let k = raw.loadUnaligned(fromByteOffset: 2, as: UInt8.self)
        let ml = Int(UInt32(bigEndian: raw.loadUnaligned(fromByteOffset: 4, as: UInt32.self)))
        let bl = Int(UInt32(bigEndian: raw.loadUnaligned(fromByteOffset: 8, as: UInt32.self)))
        guard _fastPath(m == magic && v == version && k == expectedKind.rawValue) else {
            throw DisplayFailure(.transport, "Invalid AgentScreen v2 frame header.")
        }
        guard _fastPath(raw.count == headerSize + ml + bl) else {
            throw DisplayFailure(.transport, "AgentScreen v2 frame length mismatch.")
        }
        return (ml, bl)
    }

    public static func splitFrame(_ frame: Data, expectedKind: MessageKind) throws -> (meta: Data, binary: Data?) {
        let header = try frame.withUnsafeBytes { try parseHeader($0, expectedKind: expectedKind) }
        let metaStart = frame.startIndex + headerSize
        let metaEnd = metaStart + header.metaLen
        let meta = frame[metaStart..<metaEnd]
        let binary: Data? = header.binLen > 0 ? frame[metaEnd..<(metaEnd + header.binLen)] : nil
        return (meta, binary)
    }

    // MARK: - Enum Byte Mappings

    @inline(__always) private static func operationByte(_ op: Operation) -> UInt8 {
        switch op {
        case .doctor: 1
        case .list: 2
        case .create: 3
        case .close: 4
        case .closeAll: 5
        case .renew: 6
        case .screenshot: 7
        case .move: 8
        case .stop: 9
        case .subscribe: 10
        }
    }

    @inline(__always) private static func byteToOperation(_ byte: UInt8) throws -> Operation {
        switch byte {
        case 1: return .doctor
        case 2: return .list
        case 3: return .create
        case 4: return .close
        case 5: return .closeAll
        case 6: return .renew
        case 7: return .screenshot
        case 8: return .move
        case 9: return .stop
        case 10: return .subscribe
        default: throw DisplayFailure(.invalidInput, "Unknown wire operation \(byte).")
        }
    }

    @inline(__always) private static func failureCodeByte(_ code: DisplayFailure.Code) -> UInt8 {
        switch code {
        case .invalidInput: 1
        case .nameInUse: 2
        case .busy: 3
        case .capacity: 4
        case .notFound: 5
        case .offline: 6
        case .unavailable: 7
        case .recordingPermission: 8
        case .accessibilityPermission: 9
        case .windowUnavailable: 10
        case .captureFailed: 11
        case .transport: 12
        case .timeout: 13
        case .cancelled: 14
        }
    }

    @inline(__always) private static func byteToFailureCode(_ byte: UInt8) throws -> DisplayFailure.Code {
        switch byte {
        case 1: return .invalidInput
        case 2: return .nameInUse
        case 3: return .busy
        case 4: return .capacity
        case 5: return .notFound
        case 6: return .offline
        case 7: return .unavailable
        case 8: return .recordingPermission
        case 9: return .accessibilityPermission
        case 10: return .windowUnavailable
        case 11: return .captureFailed
        case 12: return .transport
        case 13: return .timeout
        case 14: return .cancelled
        default: throw DisplayFailure(.invalidInput, "Unknown failure code \(byte).")
        }
    }

    @inline(__always) private static func stateByte(_ state: DisplayState) -> UInt8 {
        switch state {
        case .creating: 1
        case .online: 2
        case .offline: 3
        case .expiring: 4
        case .closing: 5
        }
    }

    @inline(__always) private static func byteToState(_ byte: UInt8) -> DisplayState? {
        switch byte {
        case 1: .creating
        case 2: .online
        case 3: .offline
        case 4: .expiring
        case 5: .closing
        default: nil
        }
    }

    @inline(__always) private static func backendByte(_ backend: BackendKind) -> UInt8 {
        switch backend {
        case .macos: 1
        case .mock: 2
        }
    }

    @inline(__always) private static func byteToBackend(_ byte: UInt8) -> BackendKind? {
        switch byte {
        case 1: .macos
        case 2: .mock
        default: nil
        }
    }

    @inline(__always) private static func permissionByte(_ status: PermissionStatus) -> UInt8 {
        switch status {
        case .granted: 1
        case .denied: 2
        case .needsRestart: 3
        case .simulated: 4
        }
    }

    @inline(__always) private static func byteToPermission(_ byte: UInt8) -> PermissionStatus? {
        switch byte {
        case 1: .granted
        case 2: .denied
        case 3: .needsRestart
        case 4: .simulated
        default: nil
        }
    }

    @inline(__always) private static func eventKindByte(_ kind: DisplayEvent.Kind) -> UInt8 {
        switch kind {
        case .snapshot: 1
        case .created: 2
        case .updated: 3
        case .removed: 4
        case .expired: 5
        case .stopping: 6
        }
    }

    @inline(__always) private static func byteToEventKind(_ byte: UInt8) throws -> DisplayEvent.Kind {
        switch byte {
        case 1: return .snapshot
        case 2: return .created
        case 3: return .updated
        case 4: return .removed
        case 5: return .expired
        case 6: return .stopping
        default: throw DisplayFailure(.invalidInput, "Unknown event kind \(byte).")
        }
    }

    // MARK: - Struct Encoders/Decoders

    @inline(__always) private static func writeRequest(_ req: DisplayRequest, into w: inout StackWriter) {
        w.ensure(4)
        w.uncheckedUInt8(UInt8(clamping: req.version))
        w.uncheckedUInt8(operationByte(req.operation))
        var mask: UInt16 = 0
        if req.id != nil { mask |= 1 << 0 }
        if req.name != nil { mask |= 1 << 1 }
        if req.size != nil { mask |= 1 << 2 }
        if req.ttl != nil { mask |= 1 << 3 }
        if req.pid != nil { mask |= 1 << 4 }
        if req.window != nil { mask |= 1 << 5 }
        if req.hiDPI != nil { mask |= 1 << 6 }
        if req.persist != nil { mask |= 1 << 7 }
        if req.fitIfNeeded != nil { mask |= 1 << 8 }
        if req.force != nil { mask |= 1 << 9 }
        if req.outputPath != nil { mask |= 1 << 10 }
        w.uncheckedUInt16(mask)
        if mask == 0 { return }
        if let id = req.id {
            w.ensure(16)
            w.uncheckedUUID(id)
        }
        if let name = req.name { w.writeString(name) }
        w.ensure(24)
        if let size = req.size {
            w.uncheckedInt32(Int32(clamping: size.width))
            w.uncheckedInt32(Int32(clamping: size.height))
        }
        if let ttl = req.ttl { w.uncheckedInt32(Int32(clamping: ttl)) }
        if let pid = req.pid { w.uncheckedInt32(pid) }
        if let window = req.window { w.uncheckedInt32(Int32(clamping: window)) }
        if let hiDPI = req.hiDPI { w.uncheckedBool(hiDPI) }
        if let persist = req.persist { w.uncheckedBool(persist) }
        if let fit = req.fitIfNeeded { w.uncheckedBool(fit) }
        if let force = req.force { w.uncheckedBool(force) }
        if let outputPath = req.outputPath { w.writeString(outputPath) }
    }

    @inline(__always) private static func readRequest(from r: inout BinaryReader) throws -> DisplayRequest {
        try r.ensure(4)
        let version = Int(r.uncheckedUInt8())
        let operation = try byteToOperation(r.uncheckedUInt8())
        let mask = r.uncheckedUInt16()
        var req = DisplayRequest(operation)
        req.version = version
        if _fastPath(mask == 0) { return req }
        if (mask & (1 << 0)) != 0 {
            try r.ensure(16)
            req.id = r.uncheckedUUID()
        }
        if (mask & (1 << 1)) != 0 { req.name = try r.readString() }
        let tailBytes =
            ((mask & (1 << 2)) != 0 ? 8 : 0) +
            ((mask & (1 << 3)) != 0 ? 4 : 0) +
            ((mask & (1 << 4)) != 0 ? 4 : 0) +
            ((mask & (1 << 5)) != 0 ? 4 : 0) +
            ((mask & (1 << 6)) != 0 ? 1 : 0) +
            ((mask & (1 << 7)) != 0 ? 1 : 0) +
            ((mask & (1 << 8)) != 0 ? 1 : 0) +
            ((mask & (1 << 9)) != 0 ? 1 : 0)
        if tailBytes > 0 {
            try r.ensure(tailBytes)
            if (mask & (1 << 2)) != 0 {
                let width = Int(r.uncheckedInt32())
                let height = Int(r.uncheckedInt32())
                req.size = PixelSize(width: width, height: height)
            }
            if (mask & (1 << 3)) != 0 { req.ttl = Int(r.uncheckedInt32()) }
            if (mask & (1 << 4)) != 0 { req.pid = r.uncheckedInt32() }
            if (mask & (1 << 5)) != 0 { req.window = Int(r.uncheckedInt32()) }
            if (mask & (1 << 6)) != 0 { req.hiDPI = r.uncheckedBool() }
            if (mask & (1 << 7)) != 0 { req.persist = r.uncheckedBool() }
            if (mask & (1 << 8)) != 0 { req.fitIfNeeded = r.uncheckedBool() }
            if (mask & (1 << 9)) != 0 { req.force = r.uncheckedBool() }
        }
        if (mask & (1 << 10)) != 0 { req.outputPath = try r.readString() }
        return req
    }

    @inline(__always) private static func writeResponseMeta(_ res: DisplayResponse, into w: inout StackWriter) {
        var mask: UInt16 = 0
        if res.error != nil { mask |= 1 << 0 }
        if res.sessions != nil { mask |= 1 << 1 }
        if res.session != nil { mask |= 1 << 2 }
        if res.doctor != nil { mask |= 1 << 3 }
        if res.path != nil { mask |= 1 << 4 }
        if res.revision != nil { mask |= 1 << 5 }
        if res.event != nil { mask |= 1 << 6 }
        if res.sha256 != nil { mask |= 1 << 7 }
        if res.width != nil { mask |= 1 << 8 }
        if res.height != nil { mask |= 1 << 9 }
        w.writeUInt16(mask)
        if let err = res.error { writeFailure(err, into: &w) }
        if let sessions = res.sessions {
            w.writeUInt32(UInt32(sessions.count))
            sessions.withUnsafeBufferPointer { buf in
                guard let ptr = buf.baseAddress else { return }
                for i in 0..<buf.count {
                    writeSession(ptr.advanced(by: i), into: &w)
                }
            }
        }
        if var session = res.session {
            withUnsafePointer(to: &session) { writeSession($0, into: &w) }
        }
        if let doctor = res.doctor { writeDoctor(doctor, into: &w) }
        if let path = res.path { w.writeString(path) }
        if let revision = res.revision { w.writeUInt64(revision) }
        if let event = res.event { writeEvent(event, into: &w) }
        if let sha256 = res.sha256 { w.writeString(sha256) }
        if let width = res.width { w.writeInt32(Int32(clamping: width)) }
        if let height = res.height { w.writeInt32(Int32(clamping: height)) }
    }

    @inline(__always) private static func readResponseMeta(from r: inout BinaryReader) throws -> DisplayResponse {
        let mask = try r.readUInt16()
        let error: DisplayFailure? = (mask & (1 << 0)) != 0 ? try readFailure(from: &r) : nil
        var sessions: [DisplaySession]?
        if (mask & (1 << 1)) != 0 {
            let count = Int(try r.readUInt32())
            guard _fastPath(count <= 100_000) else { throw DisplayFailure(.transport, "Session array too large.") }
            sessions = try [DisplaySession](unsafeUninitializedCapacity: count) { buf, initializedCount in
                for i in 0..<count {
                    buf.initializeElement(at: i, to: try readSession(from: &r))
                    initializedCount = i + 1
                }
            }
        }
        let session: DisplaySession? = (mask & (1 << 2)) != 0 ? try readSession(from: &r) : nil
        let doctor: DisplayDoctor? = (mask & (1 << 3)) != 0 ? try readDoctor(from: &r) : nil
        let path: String? = (mask & (1 << 4)) != 0 ? try r.readString() : nil
        let revision: UInt64? = (mask & (1 << 5)) != 0 ? try r.readUInt64() : nil
        let event: DisplayEvent? = (mask & (1 << 6)) != 0 ? try readEvent(from: &r) : nil
        let sha256: String? = (mask & (1 << 7)) != 0 ? try r.readString() : nil
        let width: Int? = (mask & (1 << 8)) != 0 ? Int(try r.readInt32()) : nil
        let height: Int? = (mask & (1 << 9)) != 0 ? Int(try r.readInt32()) : nil
        return DisplayResponse(
            error: error,
            sessions: sessions,
            session: session,
            doctor: doctor,
            png: nil,
            path: path,
            sha256: sha256,
            width: width,
            height: height,
            revision: revision,
            event: event
        )
    }

    @inline(__always) private static func writeSession(_ sp: UnsafePointer<DisplaySession>, into w: inout StackWriter) {
        w.ensure(16)
        w.uncheckedUUID(sp.pointee.id)
        w.writeString(sp.pointee.name)
        w.ensure(64)
        w.uncheckedUInt32(sp.pointee.displayID)
        w.uncheckedInt32(Int32(clamping: sp.pointee.size.width))
        w.uncheckedInt32(Int32(clamping: sp.pointee.size.height))
        var mask: UInt8 = 0
        if sp.pointee.bounds != nil { mask |= 1 << 0 }
        if sp.pointee.visibleBounds != nil { mask |= 1 << 1 }
        if sp.pointee.expiresAt != nil { mask |= 1 << 2 }
        if sp.pointee.state != nil { mask |= 1 << 3 }
        if sp.pointee.scaleFactor != nil { mask |= 1 << 4 }
        if sp.pointee.createdAt != nil { mask |= 1 << 5 }
        if sp.pointee.backend != nil { mask |= 1 << 6 }
        w.uncheckedUInt8(mask)
        if let b = sp.pointee.bounds { writeRectUnchecked(b, into: &w) }
        if let vb = sp.pointee.visibleBounds { writeRectUnchecked(vb, into: &w) }
        if let exp = sp.pointee.expiresAt { w.uncheckedDate(exp) }
        if let st = sp.pointee.state { w.uncheckedUInt8(stateByte(st)) }
        if let sf = sp.pointee.scaleFactor { w.uncheckedUInt8(UInt8(clamping: sf)) }
        if let created = sp.pointee.createdAt { w.uncheckedDate(created) }
        if let backend = sp.pointee.backend { w.uncheckedUInt8(backendByte(backend)) }
    }

    @inline(__always) private static func readSession(from r: inout BinaryReader) throws -> DisplaySession {
        try r.ensure(16)
        let id = r.uncheckedUUID()
        let name = try r.readString()

        try r.ensure(13)
        let displayID = r.uncheckedUInt32()
        let width = Int(r.uncheckedInt32())
        let height = Int(r.uncheckedInt32())
        let mask = r.uncheckedUInt8()

        let optBytes =
            ((mask & (1 << 0)) != 0 ? 16 : 0) +
            ((mask & (1 << 1)) != 0 ? 16 : 0) +
            ((mask & (1 << 2)) != 0 ? 8 : 0) +
            ((mask & (1 << 3)) != 0 ? 1 : 0) +
            ((mask & (1 << 4)) != 0 ? 1 : 0) +
            ((mask & (1 << 5)) != 0 ? 8 : 0) +
            ((mask & (1 << 6)) != 0 ? 1 : 0)
        try r.ensure(optBytes)

        let bounds: DisplayRect? = (mask & (1 << 0)) != 0 ? readRectUnchecked(from: &r) : nil
        let visibleBounds: DisplayRect? = (mask & (1 << 1)) != 0 ? readRectUnchecked(from: &r) : nil
        let expiresAt: Date? = (mask & (1 << 2)) != 0 ? r.uncheckedDate() : nil
        let state: DisplayState? = (mask & (1 << 3)) != 0 ? byteToState(r.uncheckedUInt8()) : nil
        let scaleFactor: Int? = (mask & (1 << 4)) != 0 ? Int(r.uncheckedUInt8()) : nil
        let createdAt: Date? = (mask & (1 << 5)) != 0 ? r.uncheckedDate() : nil
        let backend: BackendKind? = (mask & (1 << 6)) != 0 ? byteToBackend(r.uncheckedUInt8()) : nil
        return DisplaySession(
            id: id,
            name: name,
            displayID: displayID,
            size: PixelSize(width: width, height: height),
            bounds: bounds,
            visibleBounds: visibleBounds,
            expiresAt: expiresAt,
            state: state,
            scaleFactor: scaleFactor,
            createdAt: createdAt,
            backend: backend
        )
    }

    @inline(__always) private static func writeRectUnchecked(_ rect: DisplayRect, into w: inout StackWriter) {
        w.uncheckedInt32(Int32(clamping: rect.x))
        w.uncheckedInt32(Int32(clamping: rect.y))
        w.uncheckedInt32(Int32(clamping: rect.width))
        w.uncheckedInt32(Int32(clamping: rect.height))
    }

    @inline(__always) private static func readRectUnchecked(from r: inout BinaryReader) -> DisplayRect {
        let x = Int(r.uncheckedInt32())
        let y = Int(r.uncheckedInt32())
        let width = Int(r.uncheckedInt32())
        let height = Int(r.uncheckedInt32())
        return DisplayRect(x: x, y: y, width: width, height: height)
    }

    @inline(__always) private static func writeFailure(_ failure: DisplayFailure, into w: inout StackWriter) {
        w.writeUInt8(failureCodeByte(failure.code))
        w.writeString(failure.message)
        var mask: UInt8 = 0
        if failure.recoverySuggestion != nil { mask |= 1 << 0 }
        if failure.retryable != nil { mask |= 1 << 1 }
        w.writeUInt8(mask)
        if let rec = failure.recoverySuggestion { w.writeString(rec) }
        if let retryable = failure.retryable { w.writeBool(retryable) }
    }

    @inline(__always) private static func readFailure(from r: inout BinaryReader) throws -> DisplayFailure {
        let code = try byteToFailureCode(try r.readUInt8())
        let message = try r.readString()
        let mask = try r.readUInt8()
        let recovery: String? = (mask & (1 << 0)) != 0 ? try r.readString() : nil
        let retryable: Bool? = (mask & (1 << 1)) != 0 ? try r.readBool() : nil
        return DisplayFailure(code, message, recoverySuggestion: recovery, retryable: retryable)
    }

    @inline(__always) private static func writeDoctor(_ doctor: DisplayDoctor, into w: inout StackWriter) {
        w.ensure(7)
        w.uncheckedInt32(doctor.pid)
        var boolBits: UInt8 = 0
        if doctor.virtualDisplayAvailable { boolBits |= 1 << 0 }
        if doctor.screenRecordingGranted { boolBits |= 1 << 1 }
        if doctor.accessibilityGranted { boolBits |= 1 << 2 }
        w.uncheckedUInt8(boolBits)
        var optMask: UInt8 = 0
        if doctor.backend != nil { optMask |= 1 << 0 }
        if doctor.version != nil { optMask |= 1 << 1 }
        if doctor.screenRecordingStatus != nil { optMask |= 1 << 2 }
        if doctor.accessibilityStatus != nil { optMask |= 1 << 3 }
        if doctor.activeDisplayCount != nil { optMask |= 1 << 4 }
        w.uncheckedUInt8(optMask)
        if let b = doctor.backend { w.uncheckedUInt8(backendByte(b)) }
        if let v = doctor.version { w.writeString(v) }
        w.ensure(6)
        if let sr = doctor.screenRecordingStatus { w.uncheckedUInt8(permissionByte(sr)) }
        if let ax = doctor.accessibilityStatus { w.uncheckedUInt8(permissionByte(ax)) }
        if let count = doctor.activeDisplayCount { w.uncheckedInt32(Int32(clamping: count)) }
    }

    @inline(__always) private static func readDoctor(from r: inout BinaryReader) throws -> DisplayDoctor {
        try r.ensure(6)
        let pid = r.uncheckedInt32()
        let boolBits = r.uncheckedUInt8()
        let optMask = r.uncheckedUInt8()
        let backend: BackendKind? = (optMask & (1 << 0)) != 0 ? byteToBackend(try r.readUInt8()) : nil
        let version: String? = (optMask & (1 << 1)) != 0 ? try r.readString() : nil
        let tailBytes =
            ((optMask & (1 << 2)) != 0 ? 1 : 0) +
            ((optMask & (1 << 3)) != 0 ? 1 : 0) +
            ((optMask & (1 << 4)) != 0 ? 4 : 0)
        try r.ensure(tailBytes)
        let srStatus: PermissionStatus? = (optMask & (1 << 2)) != 0 ? byteToPermission(r.uncheckedUInt8()) : nil
        let axStatus: PermissionStatus? = (optMask & (1 << 3)) != 0 ? byteToPermission(r.uncheckedUInt8()) : nil
        let activeCount: Int? = (optMask & (1 << 4)) != 0 ? Int(r.uncheckedInt32()) : nil
        return DisplayDoctor(
            pid: pid,
            virtualDisplayAvailable: (boolBits & (1 << 0)) != 0,
            screenRecordingGranted: (boolBits & (1 << 1)) != 0,
            accessibilityGranted: (boolBits & (1 << 2)) != 0,
            backend: backend,
            version: version,
            screenRecordingStatus: srStatus,
            accessibilityStatus: axStatus,
            activeDisplayCount: activeCount
        )
    }

    @inline(__always) private static func writeEvent(_ event: DisplayEvent, into w: inout StackWriter) {
        w.ensure(13)
        w.uncheckedUInt64(event.revision)
        w.uncheckedUInt8(eventKindByte(event.kind))
        w.uncheckedUInt32(UInt32(event.sessions.count))
        event.sessions.withUnsafeBufferPointer { buf in
            guard let ptr = buf.baseAddress else { return }
            for i in 0..<buf.count {
                writeSession(ptr.advanced(by: i), into: &w)
            }
        }
        var mask: UInt8 = 0
        if event.affectedID != nil { mask |= 1 << 0 }
        if event.doctor != nil { mask |= 1 << 1 }
        w.writeUInt8(mask)
        if let id = event.affectedID {
            w.ensure(16)
            w.uncheckedUUID(id)
        }
        if let doctor = event.doctor { writeDoctor(doctor, into: &w) }
    }

    @inline(__always) private static func readEvent(from r: inout BinaryReader) throws -> DisplayEvent {
        try r.ensure(13)
        let revision = r.uncheckedUInt64()
        let kind = try byteToEventKind(r.uncheckedUInt8())
        let count = Int(r.uncheckedUInt32())
        guard _fastPath(count <= 100_000) else { throw DisplayFailure(.transport, "Event session array too large.") }
        let sessions = try [DisplaySession](unsafeUninitializedCapacity: count) { buf, initializedCount in
            for i in 0..<count {
                buf.initializeElement(at: i, to: try readSession(from: &r))
                initializedCount = i + 1
            }
        }
        let mask = try r.readUInt8()
        let affectedID: UUID?
        if (mask & (1 << 0)) != 0 {
            try r.ensure(16)
            affectedID = r.uncheckedUUID()
        } else {
            affectedID = nil
        }
        let doctor: DisplayDoctor? = (mask & (1 << 1)) != 0 ? try readDoctor(from: &r) : nil
        return DisplayEvent(revision: revision, kind: kind, sessions: sessions, affectedID: affectedID, doctor: doctor)
    }
}

// MARK: - Stack-First Zero-Memset Binary Writer & SWAR-Accelerated Reader

private struct StackWriter {
    private var base: UnsafeMutablePointer<UInt8>
    private var capacity: Int
    private var isHeap: Bool
    var count: Int = WireCodec.headerSize

    @inline(__always) init(base: UnsafeMutablePointer<UInt8>, capacity: Int) {
        self.base = base
        self.capacity = capacity
        self.isHeap = false
    }

    @inline(__always) init(heapBase: UnsafeMutablePointer<UInt8>, capacity: Int) {
        self.base = heapBase
        self.capacity = capacity
        self.isHeap = true
    }

    @inline(__always) mutating func ensure(_ extra: Int) {
        let needed = count + extra
        guard _slowPath(needed > capacity) else { return }
        grow(needed: needed)
    }

    @inline(never) private mutating func grow(needed: Int) {
        var newCap = max(capacity * 2, 512)
        while newCap < needed { newCap *= 2 }
        if isHeap {
            base = realloc(base, newCap)!.assumingMemoryBound(to: UInt8.self)
        } else {
            let heapBuf = malloc(newCap)!.assumingMemoryBound(to: UInt8.self)
            memcpy(heapBuf, base, count)
            base = heapBuf
            isHeap = true
        }
        capacity = newCap
    }

    @inline(__always) mutating func writeHeader(kind: WireCodec.MessageKind, flags: WireCodec.Flags, binaryLength: UInt32) {
        let metaLength = UInt32(count - WireCodec.headerSize)
        base[0] = WireCodec.magic
        base[1] = WireCodec.version
        base[2] = kind.rawValue
        base[3] = flags.rawValue
        var mlBE = metaLength.bigEndian
        var blBE = binaryLength.bigEndian
        memcpy(base.advanced(by: 4), &mlBE, 4)
        memcpy(base.advanced(by: 8), &blBE, 4)
    }

    @inline(__always) func finishData() -> Data {
        if isHeap {
            return Data(bytesNoCopy: base, count: count, deallocator: .free)
        }
        return Data(bytes: base, count: count)
    }

    @inline(__always) mutating func writeUInt8(_ value: UInt8) {
        ensure(1)
        uncheckedUInt8(value)
    }

    @inline(__always) mutating func writeBool(_ value: Bool) {
        ensure(1)
        uncheckedBool(value)
    }

    @inline(__always) mutating func writeUInt16(_ value: UInt16) {
        ensure(2)
        uncheckedUInt16(value)
    }

    @inline(__always) mutating func writeUInt32(_ value: UInt32) {
        ensure(4)
        uncheckedUInt32(value)
    }

    @inline(__always) mutating func writeInt32(_ value: Int32) {
        ensure(4)
        uncheckedInt32(value)
    }

    @inline(__always) mutating func writeUInt64(_ value: UInt64) {
        ensure(8)
        uncheckedUInt64(value)
    }

    @inline(__always) mutating func uncheckedUInt8(_ value: UInt8) {
        base[count] = value
        count += 1
    }

    @inline(__always) mutating func uncheckedBool(_ value: Bool) {
        base[count] = value ? 1 : 0
        count += 1
    }

    @inline(__always) mutating func uncheckedUInt16(_ value: UInt16) {
        var le = value.littleEndian
        memcpy(base.advanced(by: count), &le, 2)
        count += 2
    }

    @inline(__always) mutating func uncheckedUInt32(_ value: UInt32) {
        var le = value.littleEndian
        memcpy(base.advanced(by: count), &le, 4)
        count += 4
    }

    @inline(__always) mutating func uncheckedInt32(_ value: Int32) {
        var le = UInt32(bitPattern: value).littleEndian
        memcpy(base.advanced(by: count), &le, 4)
        count += 4
    }

    @inline(__always) mutating func uncheckedUInt64(_ value: UInt64) {
        var le = value.littleEndian
        memcpy(base.advanced(by: count), &le, 8)
        count += 8
    }

    @inline(__always) mutating func uncheckedDate(_ date: Date) {
        var le = date.timeIntervalSinceReferenceDate.bitPattern.littleEndian
        memcpy(base.advanced(by: count), &le, 8)
        count += 8
    }

    @inline(__always) mutating func uncheckedUUID(_ uuid: UUID) {
        _ = withUnsafeBytes(of: uuid) { src in
            memcpy(base.advanced(by: count), src.baseAddress!, 16)
        }
        count += 16
    }

    @inline(__always) mutating func writeString(_ string: String) {
        let utf8 = string.utf8
        let len = utf8.count
        ensure(4 + len)
        var lenLE = UInt32(len).littleEndian
        memcpy(base.advanced(by: count), &lenLE, 4)
        count += 4
        guard len > 0 else { return }

        if _fastPath(len <= 15) {
            let dst = base.advanced(by: count)
            var idx = 0
            for b in utf8 {
                dst[idx] = b
                idx += 1
            }
            count += len
            return
        }

        let copied = utf8.withContiguousStorageIfAvailable { src -> Bool in
            if let srcBase = src.baseAddress {
                memcpy(base.advanced(by: count), srcBase, len)
            }
            return true
        }
        if copied == nil {
            let dst = base.advanced(by: count)
            var idx = 0
            for b in utf8 {
                dst[idx] = b
                idx += 1
            }
        }
        count += len
    }
}

private struct BinaryReader {
    private var ptr: UnsafeRawPointer
    private let end: UnsafeRawPointer

    @inline(__always) init(ptr: UnsafeRawPointer, count: Int) {
        self.ptr = ptr
        self.end = ptr.advanced(by: count)
    }

    @inline(__always) func ensure(_ count: Int) throws {
        guard _fastPath(count >= 0 && ptr.distance(to: end) >= count) else {
            throw DisplayFailure(.transport, "Unexpected end of AgentScreen wire message.")
        }
    }

    @inline(__always) mutating func uncheckedUInt8() -> UInt8 {
        let v = ptr.load(as: UInt8.self)
        ptr = ptr.advanced(by: 1)
        return v
    }

    @inline(__always) mutating func uncheckedBool() -> Bool {
        uncheckedUInt8() != 0
    }

    @inline(__always) mutating func uncheckedUInt16() -> UInt16 {
        let v = UInt16(littleEndian: ptr.loadUnaligned(as: UInt16.self))
        ptr = ptr.advanced(by: 2)
        return v
    }

    @inline(__always) mutating func uncheckedUInt32() -> UInt32 {
        let v = UInt32(littleEndian: ptr.loadUnaligned(as: UInt32.self))
        ptr = ptr.advanced(by: 4)
        return v
    }

    @inline(__always) mutating func uncheckedInt32() -> Int32 {
        Int32(bitPattern: uncheckedUInt32())
    }

    @inline(__always) mutating func uncheckedUInt64() -> UInt64 {
        let v = UInt64(littleEndian: ptr.loadUnaligned(as: UInt64.self))
        ptr = ptr.advanced(by: 8)
        return v
    }

    @inline(__always) mutating func uncheckedDate() -> Date {
        Date(timeIntervalSinceReferenceDate: Double(bitPattern: uncheckedUInt64()))
    }

    @inline(__always) mutating func uncheckedUUID() -> UUID {
        let raw = ptr.loadUnaligned(as: uuid_t.self)
        ptr = ptr.advanced(by: 16)
        return UUID(uuid: raw)
    }

    @inline(__always) mutating func readUInt8() throws -> UInt8 {
        try ensure(1)
        return uncheckedUInt8()
    }

    @inline(__always) mutating func readBool() throws -> Bool {
        try ensure(1)
        return uncheckedBool()
    }

    @inline(__always) mutating func readUInt16() throws -> UInt16 {
        try ensure(2)
        return uncheckedUInt16()
    }

    @inline(__always) mutating func readUInt32() throws -> UInt32 {
        try ensure(4)
        return uncheckedUInt32()
    }

    @inline(__always) mutating func readInt32() throws -> Int32 {
        try ensure(4)
        return uncheckedInt32()
    }

    @inline(__always) mutating func readUInt64() throws -> UInt64 {
        try ensure(8)
        return uncheckedUInt64()
    }

    @inline(__always) mutating func readString() throws -> String {
        try ensure(4)
        let length = Int(uncheckedUInt32())
        guard _fastPath(length <= 1_048_576) else {
            throw DisplayFailure(.transport, "Wire string exceeded limit.")
        }
        try ensure(length)
        let start = ptr
        ptr = ptr.advanced(by: length)
        guard length > 0 else { return "" }

        var isASCII = true
        var i = 0
        while i + 8 <= length {
            if (start.loadUnaligned(fromByteOffset: i, as: UInt64.self) & 0x8080_8080_8080_8080) != 0 {
                isASCII = false
                break
            }
            i += 8
        }
        if isASCII {
            while i < length {
                if (start.load(fromByteOffset: i, as: UInt8.self) & 0x80) != 0 {
                    isASCII = false
                    break
                }
                i += 1
            }
        }
        if _fastPath(isASCII) {
            return String(unsafeUninitializedCapacity: length) { dst in
                memcpy(dst.baseAddress!, start, length)
                return length
            }
        }
        let slice = UnsafeBufferPointer(
            start: start.assumingMemoryBound(to: UInt8.self),
            count: length
        )
        return String(decoding: slice, as: UTF8.self)
    }
}

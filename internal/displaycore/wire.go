package displaycore

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"sync"
	"time"
)

const (
	WireMagic      byte = 0x41 // 'A' (disjoint from v1 4-byte BE JSON length <= 0x03000000)
	WireVersion    byte = 0x02
	WireHeaderSize      = 12

	// Cocoa reference date offset (2001-01-01T00:00:00Z relative to Unix epoch 1970-01-01T00:00:00Z).
	CocoaEpochOffset      = 978307200.0
	cocoaEpochOffsetSec   = int64(978307200)
	maxPooledWireBufCap   = 64 * 1024
	wireReaderBufferBytes = 4096

	RequestMetaLimit        = 16 * 1024
	ResponseMetaLimit       = 4 * 1024 * 1024
	BinaryAttachmentLimit   = 48 * 1024 * 1024
	LegacyJSONResponseLimit = 48 * 1024 * 1024
	MaxWireStringLen        = 1 << 20
	MaxWireSessionCount     = 100_000
)

// MessageKind identifies the type of a WireCodec v2 frame.
type MessageKind byte

const (
	MsgRequest  MessageKind = 1
	MsgResponse MessageKind = 2
	MsgEvent    MessageKind = 3
)

// WireFlags holds WireCodec v2 header flag bits.
type WireFlags byte

const (
	FlagKeepAlive WireFlags = 1 << 0
	FlagHasBinary WireFlags = 1 << 1
)

// WirePacket separates header+metadata from an optional zero-copy binary payload attachment.
type WirePacket struct {
	HeaderAndMeta    []byte
	BinaryAttachment []byte
}

// TotalByteCount returns HeaderAndMeta + BinaryAttachment length.
func (p WirePacket) TotalByteCount() int {
	return len(p.HeaderAndMeta) + len(p.BinaryAttachment)
}

// Combined materializes a single contiguous frame slice.
func (p WirePacket) Combined() []byte {
	if len(p.BinaryAttachment) == 0 {
		return p.HeaderAndMeta
	}
	out := make([]byte, len(p.HeaderAndMeta)+len(p.BinaryAttachment))
	copy(out, p.HeaderAndMeta)
	copy(out[len(p.HeaderAndMeta):], p.BinaryAttachment)
	return out
}

// IncomingFrame represents either a decoded v2 frame envelope or a legacy v1 JSON payload.
type IncomingFrame struct {
	IsV2   bool
	Kind   MessageKind
	Flags  WireFlags
	Meta   []byte
	Binary []byte
	JSON   []byte // populated when !IsV2
}

var (
	wireBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, WireHeaderSize, WireHeaderSize+256)
			return &b
		},
	}
	bufioReaderPool = sync.Pool{
		New: func() any {
			return bufio.NewReaderSize(nil, wireReaderBufferBytes)
		},
	}
)

func getWireBuf(capHint int) *[]byte {
	bp := wireBufPool.Get().(*[]byte)
	if cap(*bp) < WireHeaderSize+capHint {
		b := make([]byte, WireHeaderSize, WireHeaderSize+capHint)
		*bp = b
	} else {
		*bp = (*bp)[:WireHeaderSize]
	}
	return bp
}

func putWireBuf(bp *[]byte) {
	if bp == nil || cap(*bp) > maxPooledWireBufCap {
		return
	}
	*bp = (*bp)[:WireHeaderSize]
	wireBufPool.Put(bp)
}

func getBufioReader(r io.Reader) *bufio.Reader {
	br := bufioReaderPool.Get().(*bufio.Reader)
	br.Reset(r)
	return br
}

func putBufioReader(br *bufio.Reader) {
	if br == nil {
		return
	}
	br.Reset(nil)
	bufioReaderPool.Put(br)
}

// --- Public Encode/Decode Entry Points ---

// EncodeRequestFrameChecked encodes a DisplayRequest into a WireCodec v2 frame,
// returning an error if req.ID is non-empty and not a valid UUID.
func EncodeRequestFrameChecked(req DisplayRequest, keepAlive bool) ([]byte, error) {
	var flags WireFlags
	if keepAlive {
		flags |= FlagKeepAlive
	}
	w := newWireWriter(64)
	if err := writeRequest(&w, req); err != nil {
		return nil, err
	}
	return w.finish(MsgRequest, flags, 0), nil
}

// encodeRequestFrameBuf encodes a DisplayRequest into a pooled buffer; caller must call putWireBuf(bp).
func encodeRequestFrameBuf(req DisplayRequest, keepAlive bool) (*[]byte, error) {
	var flags WireFlags
	if keepAlive {
		flags |= FlagKeepAlive
	}
	bp := getWireBuf(64)
	w := wireWriter{buf: *bp}
	if err := writeRequest(&w, req); err != nil {
		putWireBuf(bp)
		return nil, err
	}
	*bp = w.finish(MsgRequest, flags, 0)
	return bp, nil
}

// EncodeRequestFrame encodes a DisplayRequest into a complete WireCodec v2 frame.
// Returns nil if req.ID is non-empty and invalid; prefer EncodeRequestFrameChecked to receive the error.
func EncodeRequestFrame(req DisplayRequest, keepAlive bool) []byte {
	frame, err := EncodeRequestFrameChecked(req, keepAlive)
	if err != nil {
		return nil
	}
	return frame
}

// DecodeRequestFrame parses and decodes a complete WireCodec v2 request frame.
func DecodeRequestFrame(frame []byte) (DisplayRequest, error) {
	metaLen, _, err := parseWireHeader(frame, MsgRequest)
	if err != nil {
		return DisplayRequest{}, err
	}
	r := wireReader{data: frame[WireHeaderSize : WireHeaderSize+metaLen]}
	return readRequest(&r)
}

// DecodeRequestPayload decodes the metadata portion of a WireCodec v2 request frame.
func DecodeRequestPayload(meta []byte) (DisplayRequest, error) {
	if len(meta) == 0 {
		return DisplayRequest{}, NewFailure(CodeTransport, "Empty request payload.")
	}
	r := wireReader{data: meta}
	return readRequest(&r)
}

// EncodeResponseParts encodes a DisplayResponse with PNG kept as a separate binary attachment slice.
func EncodeResponseParts(res DisplayResponse, keepAlive bool) WirePacket {
	var flags WireFlags
	if keepAlive {
		flags |= FlagKeepAlive
	}
	binLen := uint32(len(res.PNG))
	if binLen > 0 {
		flags |= FlagHasBinary
	}
	w := newWireWriter(256)
	writeResponseMeta(&w, res)
	hdrAndMeta := w.finish(MsgResponse, flags, binLen)
	var bin []byte
	if binLen > 0 {
		bin = res.PNG
	}
	return WirePacket{HeaderAndMeta: hdrAndMeta, BinaryAttachment: bin}
}

// EncodeResponseFrame encodes a DisplayResponse into a single contiguous WireCodec v2 frame.
func EncodeResponseFrame(res DisplayResponse, keepAlive bool) []byte {
	return EncodeResponseParts(res, keepAlive).Combined()
}

// DecodeResponseFrame parses and decodes a complete WireCodec v2 response frame.
func DecodeResponseFrame(frame []byte) (DisplayResponse, error) {
	metaLen, binLen, err := parseWireHeader(frame, MsgResponse)
	if err != nil {
		return DisplayResponse{}, err
	}
	meta := frame[WireHeaderSize : WireHeaderSize+metaLen]
	var bin []byte
	if binLen > 0 {
		start := WireHeaderSize + metaLen
		bin = make([]byte, binLen)
		copy(bin, frame[start:start+binLen])
	}
	return DecodeResponsePayload(meta, bin)
}

// DecodeResponsePayload decodes response metadata and attaches optional raw binary PNG bytes.
func DecodeResponsePayload(meta, bin []byte) (DisplayResponse, error) {
	if len(meta) == 0 {
		return DisplayResponse{}, NewFailure(CodeTransport, "Empty response payload.")
	}
	r := wireReader{data: meta}
	res, err := readResponseMeta(&r)
	if err != nil {
		return DisplayResponse{}, err
	}
	if len(bin) > 0 {
		res.PNG = bin
	}
	return res, nil
}

// EncodeEventFrame encodes a DisplayEvent into a WireCodec v2 event frame.
func EncodeEventFrame(ev DisplayEvent) []byte {
	w := newWireWriter(256)
	writeEvent(&w, ev)
	return w.finish(MsgEvent, FlagKeepAlive, 0)
}

// DecodeEventFrame parses and decodes a complete WireCodec v2 event frame.
func DecodeEventFrame(frame []byte) (DisplayEvent, error) {
	metaLen, _, err := parseWireHeader(frame, MsgEvent)
	if err != nil {
		return DisplayEvent{}, err
	}
	r := wireReader{data: frame[WireHeaderSize : WireHeaderSize+metaLen]}
	return readEvent(&r)
}

// DecodeEventPayload decodes the metadata portion of a WireCodec v2 event frame.
func DecodeEventPayload(meta []byte) (DisplayEvent, error) {
	if len(meta) == 0 {
		return DisplayEvent{}, NewFailure(CodeTransport, "Empty event payload.")
	}
	r := wireReader{data: meta}
	return readEvent(&r)
}

// SplitFrame validates a WireCodec v2 frame header and slices metadata and optional binary payload.
func SplitFrame(frame []byte, expected MessageKind) (meta, binaryData []byte, err error) {
	metaLen, binLen, err := parseWireHeader(frame, expected)
	if err != nil {
		return nil, nil, err
	}
	meta = frame[WireHeaderSize : WireHeaderSize+metaLen]
	if binLen > 0 {
		start := WireHeaderSize + metaLen
		binaryData = frame[start : start+binLen]
	}
	return meta, binaryData, nil
}

// --- Stream Framing (v2 binary + v1 length-prefixed JSON auto-detect) ---

// encodeResponsePartsBuf encodes a DisplayResponse into a pooled metadata buffer;
// caller must call putWireBuf(bp) after writing pkt.
func encodeResponsePartsBuf(res DisplayResponse, keepAlive bool) (*[]byte, WirePacket) {
	var flags WireFlags
	if keepAlive {
		flags |= FlagKeepAlive
	}
	binLen := uint32(len(res.PNG))
	if binLen > 0 {
		flags |= FlagHasBinary
	}
	bp := getWireBuf(256)
	w := wireWriter{buf: *bp}
	writeResponseMeta(&w, res)
	*bp = w.finish(MsgResponse, flags, binLen)
	var bin []byte
	if binLen > 0 {
		bin = res.PNG
	}
	return bp, WirePacket{HeaderAndMeta: *bp, BinaryAttachment: bin}
}

// encodeEventFrameBuf encodes a DisplayEvent into a pooled buffer; caller must call putWireBuf(bp).
func encodeEventFrameBuf(ev DisplayEvent) *[]byte {
	bp := getWireBuf(256)
	w := wireWriter{buf: *bp}
	writeEvent(&w, ev)
	*bp = w.finish(MsgEvent, FlagKeepAlive, 0)
	return bp
}

// ReadFrameOrEOF reads either a v2 frame or a legacy v1 4-byte BE length-prefixed JSON frame.
// Returns (nil, nil) on clean EOF at a frame boundary.
func ReadFrameOrEOF(r io.Reader, metaLimit, binaryLimit int) (*IncomingFrame, error) {
	frame, ok, err := readFrameInto(r, metaLimit, binaryLimit, nil)
	if err != nil || !ok {
		return nil, err
	}
	f := frame
	return &f, nil
}

// readFrameInto decodes a v2 or legacy v1 frame by value without heap-allocating IncomingFrame.
// When metaScratch is non-nil and large enough for a v2 frame's metadata, it is reused.
func readFrameInto(r io.Reader, metaLimit, binaryLimit int, metaScratch []byte) (IncomingFrame, bool, error) {
	var prefix [4]byte
	n, err := io.ReadFull(r, prefix[:])
	if err == io.EOF && n == 0 {
		return IncomingFrame{}, false, nil
	}
	if err != nil {
		return IncomingFrame{}, false, readFrameErr(err)
	}

	if prefix[0] == WireMagic && prefix[1] == WireVersion {
		kind := MessageKind(prefix[2])
		if kind != MsgRequest && kind != MsgResponse && kind != MsgEvent {
			return IncomingFrame{}, false, NewFailure(CodeTransport, "Unknown AgentScreen v2 message kind.")
		}
		flags := WireFlags(prefix[3])
		var lengths [8]byte
		if _, err := io.ReadFull(r, lengths[:]); err != nil {
			return IncomingFrame{}, false, readFrameErr(err)
		}
		metaLen := int(binary.BigEndian.Uint32(lengths[0:4]))
		binLen := int(binary.BigEndian.Uint32(lengths[4:8]))
		if metaLen < 0 || metaLen > metaLimit || binLen < 0 || binLen > binaryLimit {
			return IncomingFrame{}, false, NewFailure(CodeTransport, "The AgentScreen message exceeded its size limit.")
		}
		var meta []byte
		if metaLen > 0 {
			if cap(metaScratch) >= metaLen {
				meta = metaScratch[:metaLen]
			} else {
				meta = make([]byte, metaLen)
			}
			if _, err := io.ReadFull(r, meta); err != nil {
				return IncomingFrame{}, false, readFrameErr(err)
			}
		}
		var bin []byte
		if binLen > 0 {
			bin = make([]byte, binLen)
			if _, err := io.ReadFull(r, bin); err != nil {
				return IncomingFrame{}, false, readFrameErr(err)
			}
		}
		return IncomingFrame{
			IsV2:   true,
			Kind:   kind,
			Flags:  flags,
			Meta:   meta,
			Binary: bin,
		}, true, nil
	}

	// Legacy v1: 4-byte BE length prefix followed by UTF-8 JSON.
	length := int(binary.BigEndian.Uint32(prefix[:]))
	limit := metaLimit
	if binaryLimit > limit {
		limit = binaryLimit
	}
	if length <= 0 || length > limit {
		return IncomingFrame{}, false, NewFailure(CodeTransport, "The AgentScreen message exceeded its size limit.")
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return IncomingFrame{}, false, readFrameErr(err)
	}
	return IncomingFrame{
		IsV2: false,
		JSON: payload,
	}, true, nil
}

func readFrameErr(err error) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return NewFailureWithOptions(CodeTransport, "AgentScreen closed the connection.", "", true)
	}
	var ne net.Error
	if (errors.As(err, &ne) && ne.Timeout()) || errors.Is(err, os.ErrDeadlineExceeded) {
		return NewFailureWithOptions(CodeTimeout, fmt.Sprintf("Read AgentScreen reply timed out: %v", err), "", true)
	}
	return NewFailureWithOptions(CodeTransport, fmt.Sprintf("Read AgentScreen reply failed: %v", err), "", true)
}

func writeFrameErr(err error) error {
	var ne net.Error
	if (errors.As(err, &ne) && ne.Timeout()) || errors.Is(err, os.ErrDeadlineExceeded) {
		return NewFailureWithOptions(CodeTimeout, fmt.Sprintf("Write AgentScreen frame timed out: %v", err), "", true)
	}
	return NewFailure(CodeTransport, fmt.Sprintf("Write AgentScreen frame failed: %v", err))
}

// ReadFrame reads a frame and treats EOF as a retryable transport error.
func ReadFrame(r io.Reader, metaLimit, binaryLimit int) (*IncomingFrame, error) {
	f, err := ReadFrameOrEOF(r, metaLimit, binaryLimit)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, NewFailureWithOptions(CodeTransport, "AgentScreen closed the connection.", "", true)
	}
	return f, nil
}

// WritePacket writes a v2 WirePacket using scatter-gather writev semantics when supported.
func WritePacket(w io.Writer, pkt WirePacket) error {
	if len(pkt.BinaryAttachment) == 0 {
		return WriteRawFrame(w, pkt.HeaderAndMeta)
	}
	bufs := net.Buffers{pkt.HeaderAndMeta, pkt.BinaryAttachment}
	if _, err := bufs.WriteTo(w); err != nil {
		return writeFrameErr(err)
	}
	return nil
}

// WriteRawFrame writes an encoded frame buffer completely.
func WriteRawFrame(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return writeFrameErr(err)
		}
		data = data[n:]
	}
	return nil
}

// WriteLegacyJSON writes a legacy v1 4-byte BE length-prefixed JSON payload.
func WriteLegacyJSON(w io.Writer, data []byte, limit int) error {
	if len(data) == 0 || len(data) > limit {
		return NewFailure(CodeTransport, "The AgentScreen message exceeded its size limit.")
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(data)))
	bufs := net.Buffers{hdr[:], data}
	if _, err := bufs.WriteTo(w); err != nil {
		return writeFrameErr(err)
	}
	return nil
}

// --- Internal Header & Enum Mappings ---

func parseWireHeader(frame []byte, expected MessageKind) (metaLen, binLen int, err error) {
	if len(frame) < WireHeaderSize {
		return 0, 0, NewFailure(CodeTransport, "Truncated AgentScreen wire frame.")
	}
	if frame[0] != WireMagic || frame[1] != WireVersion || MessageKind(frame[2]) != expected {
		return 0, 0, NewFailure(CodeTransport, "Invalid AgentScreen v2 frame header.")
	}
	metaLen = int(binary.BigEndian.Uint32(frame[4:8]))
	binLen = int(binary.BigEndian.Uint32(frame[8:12]))
	if len(frame) != WireHeaderSize+metaLen+binLen {
		return 0, 0, NewFailure(CodeTransport, "AgentScreen v2 frame length mismatch.")
	}
	return metaLen, binLen, nil
}

func operationByte(op Operation) byte {
	switch op {
	case OpDoctor:
		return 1
	case OpList:
		return 2
	case OpCreate:
		return 3
	case OpClose:
		return 4
	case OpCloseAll:
		return 5
	case OpRenew:
		return 6
	case OpScreenshot:
		return 7
	case OpMove:
		return 8
	case OpStop:
		return 9
	case OpSubscribe:
		return 10
	default:
		return 0
	}
}

func byteToOperation(b byte) (Operation, error) {
	switch b {
	case 1:
		return OpDoctor, nil
	case 2:
		return OpList, nil
	case 3:
		return OpCreate, nil
	case 4:
		return OpClose, nil
	case 5:
		return OpCloseAll, nil
	case 6:
		return OpRenew, nil
	case 7:
		return OpScreenshot, nil
	case 8:
		return OpMove, nil
	case 9:
		return OpStop, nil
	case 10:
		return OpSubscribe, nil
	default:
		return "", NewFailure(CodeInvalidInput, fmt.Sprintf("Unknown wire operation %d.", b))
	}
}

func failureCodeByte(code FailureCode) byte {
	switch code {
	case CodeInvalidInput:
		return 1
	case CodeNameInUse:
		return 2
	case CodeBusy:
		return 3
	case CodeCapacity:
		return 4
	case CodeNotFound:
		return 5
	case CodeOffline:
		return 6
	case CodeUnavailable:
		return 7
	case CodeRecordingPermission:
		return 8
	case CodeAccessibilityPermission:
		return 9
	case CodeWindowUnavailable:
		return 10
	case CodeCaptureFailed:
		return 11
	case CodeTransport:
		return 12
	case CodeTimeout:
		return 13
	case CodeCancelled:
		return 14
	default:
		return 7 // unavailable fallback
	}
}

func byteToFailureCode(b byte) (FailureCode, error) {
	switch b {
	case 1:
		return CodeInvalidInput, nil
	case 2:
		return CodeNameInUse, nil
	case 3:
		return CodeBusy, nil
	case 4:
		return CodeCapacity, nil
	case 5:
		return CodeNotFound, nil
	case 6:
		return CodeOffline, nil
	case 7:
		return CodeUnavailable, nil
	case 8:
		return CodeRecordingPermission, nil
	case 9:
		return CodeAccessibilityPermission, nil
	case 10:
		return CodeWindowUnavailable, nil
	case 11:
		return CodeCaptureFailed, nil
	case 12:
		return CodeTransport, nil
	case 13:
		return CodeTimeout, nil
	case 14:
		return CodeCancelled, nil
	default:
		return "", NewFailure(CodeInvalidInput, fmt.Sprintf("Unknown failure code %d.", b))
	}
}

func stateByte(st DisplayState) byte {
	switch st {
	case StateCreating:
		return 1
	case StateOnline:
		return 2
	case StateOffline:
		return 3
	case StateExpiring:
		return 4
	case StateClosing:
		return 5
	default:
		return 0
	}
}

func byteToState(b byte) DisplayState {
	switch b {
	case 1:
		return StateCreating
	case 2:
		return StateOnline
	case 3:
		return StateOffline
	case 4:
		return StateExpiring
	case 5:
		return StateClosing
	default:
		return ""
	}
}

func backendByte(bk BackendKind) byte {
	switch bk {
	case BackendMacOS:
		return 1
	case BackendMock:
		return 2
	default:
		return 0
	}
}

func byteToBackend(b byte) BackendKind {
	switch b {
	case 1:
		return BackendMacOS
	case 2:
		return BackendMock
	default:
		return ""
	}
}

func permissionByte(ps PermissionStatus) byte {
	switch ps {
	case PermissionGranted:
		return 1
	case PermissionDenied:
		return 2
	case PermissionNeedsRestart:
		return 3
	case PermissionSimulated:
		return 4
	default:
		return 0
	}
}

func byteToPermission(b byte) PermissionStatus {
	switch b {
	case 1:
		return PermissionGranted
	case 2:
		return PermissionDenied
	case 3:
		return PermissionNeedsRestart
	case 4:
		return PermissionSimulated
	default:
		return ""
	}
}

func eventKindByte(k EventKind) byte {
	switch k {
	case EventSnapshot:
		return 1
	case EventCreated:
		return 2
	case EventUpdated:
		return 3
	case EventRemoved:
		return 4
	case EventExpired:
		return 5
	case EventStopping:
		return 6
	default:
		return 0
	}
}

func byteToEventKind(b byte) (EventKind, error) {
	switch b {
	case 1:
		return EventSnapshot, nil
	case 2:
		return EventCreated, nil
	case 3:
		return EventUpdated, nil
	case 4:
		return EventRemoved, nil
	case 5:
		return EventExpired, nil
	case 6:
		return EventStopping, nil
	default:
		return "", NewFailure(CodeInvalidInput, fmt.Sprintf("Unknown event kind %d.", b))
	}
}

// --- Struct Serializers ---

func writeRequest(w *wireWriter, req DisplayRequest) error {
	ver := req.Version
	if ver < 0 {
		ver = 0
	} else if ver > 255 {
		ver = 255
	}
	w.writeByte(byte(ver))
	w.writeByte(operationByte(req.Operation))

	var mask uint16
	if req.ID != "" {
		mask |= 1 << 0
	}
	if req.Name != nil {
		mask |= 1 << 1
	}
	if req.Size != nil {
		mask |= 1 << 2
	}
	if req.TTL != nil {
		mask |= 1 << 3
	}
	if req.PID != nil {
		mask |= 1 << 4
	}
	if req.Window != nil {
		mask |= 1 << 5
	}
	if req.HiDPI != nil {
		mask |= 1 << 6
	}
	if req.Persist != nil {
		mask |= 1 << 7
	}
	if req.FitIfNeeded != nil {
		mask |= 1 << 8
	}
	if req.Force != nil {
		mask |= 1 << 9
	}
	if req.OutputPath != nil {
		mask |= 1 << 10
	}
	w.writeUInt16(mask)
	if mask == 0 {
		return nil
	}
	if req.ID != "" {
		uuidBytes, err := ParseUUID(req.ID)
		if err != nil {
			return NewFailure(CodeInvalidInput, "Supply the session UUID from list or create.")
		}
		w.writeBytes(uuidBytes[:])
	}
	if req.Name != nil {
		w.writeString(*req.Name)
	}
	if req.Size != nil {
		w.writeInt32(int32(req.Size.Width))
		w.writeInt32(int32(req.Size.Height))
	}
	if req.TTL != nil {
		w.writeInt32(int32(*req.TTL))
	}
	if req.PID != nil {
		w.writeInt32(*req.PID)
	}
	if req.Window != nil {
		w.writeInt32(int32(*req.Window))
	}
	if req.HiDPI != nil {
		w.writeBool(*req.HiDPI)
	}
	if req.Persist != nil {
		w.writeBool(*req.Persist)
	}
	if req.FitIfNeeded != nil {
		w.writeBool(*req.FitIfNeeded)
	}
	if req.Force != nil {
		w.writeBool(*req.Force)
	}
	if req.OutputPath != nil {
		w.writeString(*req.OutputPath)
	}
	return nil
}

func readRequest(r *wireReader) (DisplayRequest, error) {
	ver, err := r.readByte()
	if err != nil {
		return DisplayRequest{}, err
	}
	opByte, err := r.readByte()
	if err != nil {
		return DisplayRequest{}, err
	}
	op, err := byteToOperation(opByte)
	if err != nil {
		return DisplayRequest{}, err
	}
	mask, err := r.readUInt16()
	if err != nil {
		return DisplayRequest{}, err
	}
	req := DisplayRequest{Version: int(ver), Operation: op}
	if mask == 0 {
		return req, nil
	}
	if mask&(1<<0) != 0 {
		id, err := r.readUUID()
		if err != nil {
			return DisplayRequest{}, err
		}
		req.ID = id
	}
	if mask&(1<<1) != 0 {
		s, err := r.readString()
		if err != nil {
			return DisplayRequest{}, err
		}
		req.Name = &s
	}
	if mask&(1<<2) != 0 {
		w, err := r.readInt32()
		if err != nil {
			return DisplayRequest{}, err
		}
		h, err := r.readInt32()
		if err != nil {
			return DisplayRequest{}, err
		}
		sz := PixelSize{Width: int(w), Height: int(h)}
		req.Size = &sz
	}
	if mask&(1<<3) != 0 {
		v, err := r.readInt32()
		if err != nil {
			return DisplayRequest{}, err
		}
		ttl := int(v)
		req.TTL = &ttl
	}
	if mask&(1<<4) != 0 {
		v, err := r.readInt32()
		if err != nil {
			return DisplayRequest{}, err
		}
		req.PID = &v
	}
	if mask&(1<<5) != 0 {
		v, err := r.readInt32()
		if err != nil {
			return DisplayRequest{}, err
		}
		win := int(v)
		req.Window = &win
	}
	if mask&(1<<6) != 0 {
		b, err := r.readBool()
		if err != nil {
			return DisplayRequest{}, err
		}
		req.HiDPI = &b
	}
	if mask&(1<<7) != 0 {
		b, err := r.readBool()
		if err != nil {
			return DisplayRequest{}, err
		}
		req.Persist = &b
	}
	if mask&(1<<8) != 0 {
		b, err := r.readBool()
		if err != nil {
			return DisplayRequest{}, err
		}
		req.FitIfNeeded = &b
	}
	if mask&(1<<9) != 0 {
		b, err := r.readBool()
		if err != nil {
			return DisplayRequest{}, err
		}
		req.Force = &b
	}
	if mask&(1<<10) != 0 {
		s, err := r.readString()
		if err != nil {
			return DisplayRequest{}, err
		}
		req.OutputPath = &s
	}
	return req, nil
}

func writeResponseMeta(w *wireWriter, res DisplayResponse) {
	var mask uint16
	if res.Error != nil {
		mask |= 1 << 0
	}
	if res.Sessions != nil {
		mask |= 1 << 1
	}
	if res.Session != nil {
		mask |= 1 << 2
	}
	if res.Doctor != nil {
		mask |= 1 << 3
	}
	if res.Path != "" {
		mask |= 1 << 4
	}
	if res.Revision != nil {
		mask |= 1 << 5
	}
	if res.Event != nil {
		mask |= 1 << 6
	}
	if res.SHA256 != "" {
		mask |= 1 << 7
	}
	if res.Width != nil {
		mask |= 1 << 8
	}
	if res.Height != nil {
		mask |= 1 << 9
	}
	if res.NonUniformPixels != nil {
		mask |= 1 << 10
	}
	w.writeUInt16(mask)
	if res.Error != nil {
		writeFailure(w, *res.Error)
	}
	if res.Sessions != nil {
		w.writeUInt32(uint32(len(res.Sessions)))
		for i := range res.Sessions {
			writeSession(w, res.Sessions[i])
		}
	}
	if res.Session != nil {
		writeSession(w, *res.Session)
	}
	if res.Doctor != nil {
		writeDoctor(w, *res.Doctor)
	}
	if res.Path != "" {
		w.writeString(res.Path)
	}
	if res.Revision != nil {
		w.writeUInt64(*res.Revision)
	}
	if res.Event != nil {
		writeEvent(w, *res.Event)
	}
	if res.SHA256 != "" {
		w.writeString(res.SHA256)
	}
	if res.Width != nil {
		w.writeInt32(int32(*res.Width))
	}
	if res.Height != nil {
		w.writeInt32(int32(*res.Height))
	}
	if res.NonUniformPixels != nil {
		w.writeBool(*res.NonUniformPixels)
	}
}

func readResponseMeta(r *wireReader) (DisplayResponse, error) {
	mask, err := r.readUInt16()
	if err != nil {
		return DisplayResponse{}, err
	}
	var res DisplayResponse
	if mask&(1<<0) != 0 {
		f, err := readFailure(r)
		if err != nil {
			return DisplayResponse{}, err
		}
		res.Error = f
	}
	if mask&(1<<1) != 0 {
		countU, err := r.readUInt32()
		if err != nil {
			return DisplayResponse{}, err
		}
		count := int(countU)
		if count < 0 || count > MaxWireSessionCount {
			return DisplayResponse{}, NewFailure(CodeTransport, "Session array too large.")
		}
		sessions := make([]DisplaySession, count)
		for i := 0; i < count; i++ {
			s, err := readSession(r)
			if err != nil {
				return DisplayResponse{}, err
			}
			sessions[i] = s
		}
		res.Sessions = sessions
	}
	if mask&(1<<2) != 0 {
		s, err := readSession(r)
		if err != nil {
			return DisplayResponse{}, err
		}
		res.Session = &s
	}
	if mask&(1<<3) != 0 {
		d, err := readDoctor(r)
		if err != nil {
			return DisplayResponse{}, err
		}
		res.Doctor = d
	}
	if mask&(1<<4) != 0 {
		p, err := r.readString()
		if err != nil {
			return DisplayResponse{}, err
		}
		res.Path = p
	}
	if mask&(1<<5) != 0 {
		rev, err := r.readUInt64()
		if err != nil {
			return DisplayResponse{}, err
		}
		res.Revision = &rev
	}
	if mask&(1<<6) != 0 {
		ev, err := readEvent(r)
		if err != nil {
			return DisplayResponse{}, err
		}
		res.Event = &ev
	}
	if mask&(1<<7) != 0 {
		s, err := r.readString()
		if err != nil {
			return DisplayResponse{}, err
		}
		res.SHA256 = s
	}
	if mask&(1<<8) != 0 {
		v, err := r.readInt32()
		if err != nil {
			return DisplayResponse{}, err
		}
		iv := int(v)
		res.Width = &iv
	}
	if mask&(1<<9) != 0 {
		v, err := r.readInt32()
		if err != nil {
			return DisplayResponse{}, err
		}
		iv := int(v)
		res.Height = &iv
	}
	if mask&(1<<10) != 0 {
		b, err := r.readBool()
		if err != nil {
			return DisplayResponse{}, err
		}
		res.NonUniformPixels = &b
	}
	return res, nil
}

func writeSession(w *wireWriter, s DisplaySession) {
	if uuidBytes, err := ParseUUID(s.ID); err == nil {
		w.writeBytes(uuidBytes[:])
	} else {
		var zero [16]byte
		w.writeBytes(zero[:])
	}
	w.writeString(s.Name)
	w.writeUInt32(s.DisplayID)
	w.writeInt32(int32(s.Size.Width))
	w.writeInt32(int32(s.Size.Height))
	var mask byte
	if s.Bounds != nil {
		mask |= 1 << 0
	}
	if s.VisibleBounds != nil {
		mask |= 1 << 1
	}
	if s.ExpiresAt != nil {
		mask |= 1 << 2
	}
	if s.State != "" {
		mask |= 1 << 3
	}
	if s.ScaleFactor != nil {
		mask |= 1 << 4
	}
	if s.CreatedAt != nil {
		mask |= 1 << 5
	}
	if s.Backend != "" {
		mask |= 1 << 6
	}
	w.writeByte(mask)
	if s.Bounds != nil {
		writeRect(w, *s.Bounds)
	}
	if s.VisibleBounds != nil {
		writeRect(w, *s.VisibleBounds)
	}
	if s.ExpiresAt != nil {
		w.writeDate(*s.ExpiresAt)
	}
	if s.State != "" {
		w.writeByte(stateByte(s.State))
	}
	if s.ScaleFactor != nil {
		sf := *s.ScaleFactor
		if sf < 0 {
			sf = 0
		} else if sf > 255 {
			sf = 255
		}
		w.writeByte(byte(sf))
	}
	if s.CreatedAt != nil {
		w.writeDate(*s.CreatedAt)
	}
	if s.Backend != "" {
		w.writeByte(backendByte(s.Backend))
	}
}

func readSession(r *wireReader) (DisplaySession, error) {
	id, err := r.readUUID()
	if err != nil {
		return DisplaySession{}, err
	}
	name, err := r.readString()
	if err != nil {
		return DisplaySession{}, err
	}
	displayID, err := r.readUInt32()
	if err != nil {
		return DisplaySession{}, err
	}
	width, err := r.readInt32()
	if err != nil {
		return DisplaySession{}, err
	}
	height, err := r.readInt32()
	if err != nil {
		return DisplaySession{}, err
	}
	mask, err := r.readByte()
	if err != nil {
		return DisplaySession{}, err
	}
	s := DisplaySession{
		ID:        id,
		Name:      name,
		DisplayID: displayID,
		Size:      PixelSize{Width: int(width), Height: int(height)},
	}
	if mask&(1<<0) != 0 {
		rc, err := readRect(r)
		if err != nil {
			return DisplaySession{}, err
		}
		s.Bounds = &rc
	}
	if mask&(1<<1) != 0 {
		rc, err := readRect(r)
		if err != nil {
			return DisplaySession{}, err
		}
		s.VisibleBounds = &rc
	}
	if mask&(1<<2) != 0 {
		t, err := r.readDate()
		if err != nil {
			return DisplaySession{}, err
		}
		s.ExpiresAt = &t
	}
	if mask&(1<<3) != 0 {
		b, err := r.readByte()
		if err != nil {
			return DisplaySession{}, err
		}
		s.State = byteToState(b)
	}
	if mask&(1<<4) != 0 {
		b, err := r.readByte()
		if err != nil {
			return DisplaySession{}, err
		}
		sf := int(b)
		s.ScaleFactor = &sf
	}
	if mask&(1<<5) != 0 {
		t, err := r.readDate()
		if err != nil {
			return DisplaySession{}, err
		}
		s.CreatedAt = &t
	}
	if mask&(1<<6) != 0 {
		b, err := r.readByte()
		if err != nil {
			return DisplaySession{}, err
		}
		s.Backend = byteToBackend(b)
	}
	return s, nil
}

func writeRect(w *wireWriter, r DisplayRect) {
	w.writeInt32(int32(r.X))
	w.writeInt32(int32(r.Y))
	w.writeInt32(int32(r.Width))
	w.writeInt32(int32(r.Height))
}

func readRect(r *wireReader) (DisplayRect, error) {
	x, err := r.readInt32()
	if err != nil {
		return DisplayRect{}, err
	}
	y, err := r.readInt32()
	if err != nil {
		return DisplayRect{}, err
	}
	w, err := r.readInt32()
	if err != nil {
		return DisplayRect{}, err
	}
	h, err := r.readInt32()
	if err != nil {
		return DisplayRect{}, err
	}
	return DisplayRect{X: int(x), Y: int(y), Width: int(w), Height: int(h)}, nil
}

func writeFailure(w *wireWriter, f DisplayFailure) {
	w.writeByte(failureCodeByte(f.Code))
	w.writeString(f.Message)
	var mask byte
	if f.RecoverySuggestion != "" {
		mask |= 1 << 0
	}
	if f.Retryable != nil {
		mask |= 1 << 1
	}
	w.writeByte(mask)
	if f.RecoverySuggestion != "" {
		w.writeString(f.RecoverySuggestion)
	}
	if f.Retryable != nil {
		w.writeBool(*f.Retryable)
	}
}

func readFailure(r *wireReader) (*DisplayFailure, error) {
	cb, err := r.readByte()
	if err != nil {
		return nil, err
	}
	code, err := byteToFailureCode(cb)
	if err != nil {
		return nil, err
	}
	msg, err := r.readString()
	if err != nil {
		return nil, err
	}
	mask, err := r.readByte()
	if err != nil {
		return nil, err
	}
	f := &DisplayFailure{Code: code, Message: msg}
	if mask&(1<<0) != 0 {
		rec, err := r.readString()
		if err != nil {
			return nil, err
		}
		f.RecoverySuggestion = rec
	}
	if mask&(1<<1) != 0 {
		b, err := r.readBool()
		if err != nil {
			return nil, err
		}
		f.Retryable = &b
	}
	return f, nil
}

func writeDoctor(w *wireWriter, d DisplayDoctor) {
	w.writeInt32(d.PID)
	var boolBits byte
	if d.VirtualDisplayAvailable {
		boolBits |= 1 << 0
	}
	if d.ScreenRecordingGranted {
		boolBits |= 1 << 1
	}
	if d.AccessibilityGranted {
		boolBits |= 1 << 2
	}
	w.writeByte(boolBits)
	var optMask byte
	if d.Backend != "" {
		optMask |= 1 << 0
	}
	if d.Version != "" {
		optMask |= 1 << 1
	}
	if d.ScreenRecordingStatus != "" {
		optMask |= 1 << 2
	}
	if d.AccessibilityStatus != "" {
		optMask |= 1 << 3
	}
	if d.ActiveDisplayCount != nil {
		optMask |= 1 << 4
	}
	w.writeByte(optMask)
	if d.Backend != "" {
		w.writeByte(backendByte(d.Backend))
	}
	if d.Version != "" {
		w.writeString(d.Version)
	}
	if d.ScreenRecordingStatus != "" {
		w.writeByte(permissionByte(d.ScreenRecordingStatus))
	}
	if d.AccessibilityStatus != "" {
		w.writeByte(permissionByte(d.AccessibilityStatus))
	}
	if d.ActiveDisplayCount != nil {
		w.writeInt32(int32(*d.ActiveDisplayCount))
	}
}

func readDoctor(r *wireReader) (*DisplayDoctor, error) {
	pid, err := r.readInt32()
	if err != nil {
		return nil, err
	}
	boolBits, err := r.readByte()
	if err != nil {
		return nil, err
	}
	optMask, err := r.readByte()
	if err != nil {
		return nil, err
	}
	d := &DisplayDoctor{
		PID:                     pid,
		VirtualDisplayAvailable: boolBits&(1<<0) != 0,
		ScreenRecordingGranted:  boolBits&(1<<1) != 0,
		AccessibilityGranted:    boolBits&(1<<2) != 0,
	}
	if optMask&(1<<0) != 0 {
		b, err := r.readByte()
		if err != nil {
			return nil, err
		}
		d.Backend = byteToBackend(b)
	}
	if optMask&(1<<1) != 0 {
		v, err := r.readString()
		if err != nil {
			return nil, err
		}
		d.Version = v
	}
	if optMask&(1<<2) != 0 {
		b, err := r.readByte()
		if err != nil {
			return nil, err
		}
		d.ScreenRecordingStatus = byteToPermission(b)
	}
	if optMask&(1<<3) != 0 {
		b, err := r.readByte()
		if err != nil {
			return nil, err
		}
		d.AccessibilityStatus = byteToPermission(b)
	}
	if optMask&(1<<4) != 0 {
		c, err := r.readInt32()
		if err != nil {
			return nil, err
		}
		ic := int(c)
		d.ActiveDisplayCount = &ic
	}
	return d, nil
}

func writeEvent(w *wireWriter, ev DisplayEvent) {
	w.writeUInt64(ev.Revision)
	w.writeByte(eventKindByte(ev.Kind))
	w.writeUInt32(uint32(len(ev.Sessions)))
	for i := range ev.Sessions {
		writeSession(w, ev.Sessions[i])
	}
	var mask byte
	if ev.AffectedID != "" {
		mask |= 1 << 0
	}
	if ev.Doctor != nil {
		mask |= 1 << 1
	}
	w.writeByte(mask)
	if ev.AffectedID != "" {
		if uuidBytes, err := ParseUUID(ev.AffectedID); err == nil {
			w.writeBytes(uuidBytes[:])
		} else {
			var zero [16]byte
			w.writeBytes(zero[:])
		}
	}
	if ev.Doctor != nil {
		writeDoctor(w, *ev.Doctor)
	}
}

func readEvent(r *wireReader) (DisplayEvent, error) {
	rev, err := r.readUInt64()
	if err != nil {
		return DisplayEvent{}, err
	}
	kb, err := r.readByte()
	if err != nil {
		return DisplayEvent{}, err
	}
	kind, err := byteToEventKind(kb)
	if err != nil {
		return DisplayEvent{}, err
	}
	countU, err := r.readUInt32()
	if err != nil {
		return DisplayEvent{}, err
	}
	count := int(countU)
	if count < 0 || count > MaxWireSessionCount {
		return DisplayEvent{}, NewFailure(CodeTransport, "Event session array too large.")
	}
	sessions := make([]DisplaySession, count)
	for i := 0; i < count; i++ {
		s, err := readSession(r)
		if err != nil {
			return DisplayEvent{}, err
		}
		sessions[i] = s
	}
	mask, err := r.readByte()
	if err != nil {
		return DisplayEvent{}, err
	}
	ev := DisplayEvent{
		Revision: rev,
		Kind:     kind,
		Sessions: sessions,
	}
	if mask&(1<<0) != 0 {
		id, err := r.readUUID()
		if err != nil {
			return DisplayEvent{}, err
		}
		ev.AffectedID = id
	}
	if mask&(1<<1) != 0 {
		d, err := readDoctor(r)
		if err != nil {
			return DisplayEvent{}, err
		}
		ev.Doctor = d
	}
	return ev, nil
}

// --- Compact Binary Writer/Reader ---

type wireWriter struct {
	buf []byte
}

func newWireWriter(capHint int) wireWriter {
	b := make([]byte, WireHeaderSize, WireHeaderSize+capHint)
	return wireWriter{buf: b}
}

func (w *wireWriter) finish(kind MessageKind, flags WireFlags, binaryLen uint32) []byte {
	metaLen := uint32(len(w.buf) - WireHeaderSize)
	w.buf[0] = WireMagic
	w.buf[1] = WireVersion
	w.buf[2] = byte(kind)
	w.buf[3] = byte(flags)
	binary.BigEndian.PutUint32(w.buf[4:8], metaLen)
	binary.BigEndian.PutUint32(w.buf[8:12], binaryLen)
	return w.buf
}

func (w *wireWriter) writeByte(v byte) { w.buf = append(w.buf, v) }
func (w *wireWriter) writeBool(v bool) {
	if v {
		w.buf = append(w.buf, 1)
	} else {
		w.buf = append(w.buf, 0)
	}
}
func (w *wireWriter) writeBytes(b []byte) { w.buf = append(w.buf, b...) }
func (w *wireWriter) writeUInt16(v uint16) {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	w.buf = append(w.buf, b[:]...)
}
func (w *wireWriter) writeUInt32(v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	w.buf = append(w.buf, b[:]...)
}
func (w *wireWriter) writeInt32(v int32) { w.writeUInt32(uint32(v)) }
func (w *wireWriter) writeUInt64(v uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	w.buf = append(w.buf, b[:]...)
}
func (w *wireWriter) writeDate(t time.Time) {
	cocoaSec := float64(t.Unix()-cocoaEpochOffsetSec) + float64(t.Nanosecond())/1e9
	w.writeUInt64(math.Float64bits(cocoaSec))
}
func (w *wireWriter) writeString(s string) {
	w.writeUInt32(uint32(len(s)))
	w.buf = append(w.buf, s...)
}

type wireReader struct {
	data []byte
	pos  int
}

func (r *wireReader) need(n int) error {
	if n < 0 || r.pos+n > len(r.data) {
		return NewFailure(CodeTransport, "Unexpected end of AgentScreen wire message.")
	}
	return nil
}

func (r *wireReader) readByte() (byte, error) {
	if err := r.need(1); err != nil {
		return 0, err
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}

func (r *wireReader) readBool() (bool, error) {
	b, err := r.readByte()
	return b != 0, err
}

func (r *wireReader) readUInt16() (uint16, error) {
	if err := r.need(2); err != nil {
		return 0, err
	}
	v := binary.LittleEndian.Uint16(r.data[r.pos : r.pos+2])
	r.pos += 2
	return v, nil
}

func (r *wireReader) readUInt32() (uint32, error) {
	if err := r.need(4); err != nil {
		return 0, err
	}
	v := binary.LittleEndian.Uint32(r.data[r.pos : r.pos+4])
	r.pos += 4
	return v, nil
}

func (r *wireReader) readInt32() (int32, error) {
	v, err := r.readUInt32()
	return int32(v), err
}

func (r *wireReader) readUInt64() (uint64, error) {
	if err := r.need(8); err != nil {
		return 0, err
	}
	v := binary.LittleEndian.Uint64(r.data[r.pos : r.pos+8])
	r.pos += 8
	return v, nil
}

func (r *wireReader) readDate() (time.Time, error) {
	bits, err := r.readUInt64()
	if err != nil {
		return time.Time{}, err
	}
	cocoaSec := math.Float64frombits(bits)
	if math.IsNaN(cocoaSec) || math.IsInf(cocoaSec, 0) {
		return time.Time{}, NewFailure(CodeTransport, "Invalid wire timestamp.")
	}
	unixSec := cocoaSec + CocoaEpochOffset
	if math.IsNaN(unixSec) || math.IsInf(unixSec, 0) || math.Abs(unixSec) > 1e15 {
		return time.Time{}, NewFailure(CodeTransport, "Invalid wire timestamp.")
	}
	sec, frac := math.Modf(unixSec)
	nsec := int64(math.Round(frac * 1e9))
	if nsec >= 1e9 {
		sec++
		nsec -= 1e9
	} else if nsec <= -1e9 {
		sec--
		nsec += 1e9
	}
	return time.Unix(int64(sec), nsec).UTC(), nil
}

func (r *wireReader) readUUID() (string, error) {
	if err := r.need(16); err != nil {
		return "", err
	}
	var b [16]byte
	copy(b[:], r.data[r.pos:r.pos+16])
	r.pos += 16
	return FormatUUID(b), nil
}

func (r *wireReader) readString() (string, error) {
	nU, err := r.readUInt32()
	if err != nil {
		return "", err
	}
	n := int(nU)
	if n < 0 || n > MaxWireStringLen {
		return "", NewFailure(CodeTransport, "Wire string exceeded limit.")
	}
	if err := r.need(n); err != nil {
		return "", err
	}
	s := string(r.data[r.pos : r.pos+n])
	r.pos += n
	return s, nil
}

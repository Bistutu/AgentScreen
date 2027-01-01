package displaycore

import (
	"context"
	"fmt"
	"testing"
	"time"
)

var (
	benchReqSink      DisplayRequest
	benchResSink      DisplayResponse
	benchBytesSink    []byte
	benchSessionsSink []DisplaySession
)

type benchConn struct {
	id     uint32
	bounds DisplayRect
	vis    DisplayRect
	scale  int
}

func (c *benchConn) DisplayID() uint32 { return c.id }
func (c *benchConn) Bounds() *DisplayRect {
	b := c.bounds
	return &b
}
func (c *benchConn) VisibleBounds() *DisplayRect {
	v := c.vis
	return &v
}
func (c *benchConn) ScaleFactor() int            { return c.scale }
func (c *benchConn) CachesGeometry() bool        { return true }
func (c *benchConn) SetOnStateChange(func(bool)) {}
func (c *benchConn) InvalidateGeometry()         {}
func (c *benchConn) Disconnect()                 {}

type benchBackend struct {
	nextID uint32
}

func (b *benchBackend) Kind() BackendKind { return BackendMock }
func (b *benchBackend) IsAvailable() bool { return true }
func (b *benchBackend) Connect(_ context.Context, _ string, size PixelSize, hiDPI bool) (DisplayConnection, error) {
	b.nextID++
	scale := 1
	if hiDPI {
		scale = 2
	}
	x := 1440 + int(b.nextID-1)*size.Width
	return &benchConn{
		id:     0x5F00_0000 + b.nextID,
		bounds: DisplayRect{X: x, Y: 0, Width: size.Width, Height: size.Height},
		vis:    DisplayRect{X: x, Y: 25, Width: size.Width, Height: size.Height - 25},
		scale:  scale,
	}, nil
}

func makeRichBenchSession(i int) DisplaySession {
	base := time.Unix(1_700_000_000, 0).UTC()
	exp := base.Add(30 * time.Minute)
	scale := 2
	bounds := DisplayRect{X: 1440 + i*1920, Y: 0, Width: 1920, Height: 1080}
	vis := DisplayRect{X: 1440 + i*1920, Y: 25, Width: 1920, Height: 1055}
	return DisplaySession{
		ID:            fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1),
		Name:          fmt.Sprintf("QA Display %d", i+1),
		DisplayID:     0x5F00_0001 + uint32(i),
		Size:          PixelSize{Width: 1920, Height: 1080},
		Bounds:        &bounds,
		VisibleBounds: &vis,
		ExpiresAt:     &exp,
		State:         StateOnline,
		ScaleFactor:   &scale,
		CreatedAt:     &base,
		Backend:       BackendMock,
	}
}

func BenchmarkWireCodec_RequestResponse_RoundTrip(b *testing.B) {
	session := makeRichBenchSession(0)
	ttl := 1800
	sz := PixelSize{Width: 1920, Height: 1080}
	req := DisplayRequest{
		Version:   SupportedProtocol,
		Operation: OpCreate,
		ID:        session.ID,
		Name:      StringPtr("QA Display 1"),
		Size:      &sz,
		TTL:       &ttl,
		HiDPI:     BoolPtr(true),
	}
	rev := uint64(42)
	res := DisplayResponse{
		Session:  &session,
		Revision: &rev,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reqFrame := EncodeRequestFrame(req, true)
		decReq, err := DecodeRequestFrame(reqFrame)
		if err != nil {
			b.Fatalf("DecodeRequestFrame: %v", err)
		}
		resFrame := EncodeResponseFrame(res, true)
		decRes, err := DecodeResponseFrame(resFrame)
		if err != nil {
			b.Fatalf("DecodeResponseFrame: %v", err)
		}
		benchReqSink = decReq
		benchResSink = decRes
	}
}

func BenchmarkMarshalJSONCompact_LargeResponse(b *testing.B) {
	b.Run("PNG_1MB", func(b *testing.B) {
		pngBytes := make([]byte, 1024*1024)
		for i := range pngBytes {
			pngBytes[i] = byte(i)
		}
		session := makeRichBenchSession(0)
		w, h := 1920, 1080
		rev := uint64(7)
		res := DisplayResponse{
			Session:  &session,
			PNG:      pngBytes,
			SHA256:   SHA256Hex(pngBytes),
			Width:    &w,
			Height:   &h,
			Revision: &rev,
		}
		b.ReportAllocs()
		b.SetBytes(int64(len(pngBytes)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			out, err := MarshalJSONCompact(res)
			if err != nil {
				b.Fatalf("MarshalJSONCompact: %v", err)
			}
			benchBytesSink = out
		}
	})

	b.Run("Sessions_6Rich", func(b *testing.B) {
		sessions := make([]DisplaySession, 6)
		for i := range sessions {
			sessions[i] = makeRichBenchSession(i)
		}
		rev := uint64(99)
		res := DisplayResponse{
			Sessions: sessions,
			Revision: &rev,
		}
		sample, err := MarshalJSONCompact(res)
		if err != nil {
			b.Fatalf("MarshalJSONCompact warmup: %v", err)
		}
		b.ReportAllocs()
		b.SetBytes(int64(len(sample)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			out, err := MarshalJSONCompact(res)
			if err != nil {
				b.Fatalf("MarshalJSONCompact: %v", err)
			}
			benchBytesSink = out
		}
	})
}

func BenchmarkDisplayRegistry_List_6Displays(b *testing.B) {
	clock := NewManualClock(time.Unix(1_700_000_000, 0).UTC())
	reg := NewDisplayRegistry(&benchBackend{}, clock, 6)
	ttl := 1800
	for i := 0; i < 6; i++ {
		if _, err := reg.Create(context.Background(), StringPtr(fmt.Sprintf("Display %d", i+1)), PixelSize{Width: 1920, Height: 1080}, &ttl, false); err != nil {
			b.Fatalf("Create %d: %v", i, err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		list := reg.List()
		if len(list) != 6 {
			b.Fatalf("expected 6 displays, got %d", len(list))
		}
		benchSessionsSink = list
	}
}

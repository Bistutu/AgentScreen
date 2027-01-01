package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Bistutu/AgentScreen/internal/displaycore"
)

var benchListRespSink displaycore.DisplayResponse

func BenchmarkService_ReadRPC_List_WithActiveLeases(b *testing.B) {
	clock := displaycore.NewManualClock(time.Unix(1_700_000_000, 0).UTC())
	svc := NewDisplayServiceForBackend(displaycore.BackendMock, clock, 6, nil)
	defer svc.Shutdown()

	ctx := context.Background()
	ttl := 1800 // 30 minutes
	for i := 0; i < 6; i++ {
		req := displaycore.NewRequest(displaycore.OpCreate)
		req.Name = displaycore.StringPtr(fmt.Sprintf("Lease Display %d", i+1))
		req.Size = displaycore.SizePtr(displaycore.PixelSize{Width: 1920, Height: 1080})
		req.TTL = &ttl
		res := svc.Respond(ctx, req)
		if res.Error != nil {
			b.Fatalf("Create %d: %v", i, res.Error)
		}
	}

	listReq := displaycore.NewRequest(displaycore.OpList)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := svc.Respond(ctx, listReq)
		if res.Error != nil {
			b.Fatalf("OpList: %v", res.Error)
		}
		if len(res.Sessions) != 6 {
			b.Fatalf("expected 6 sessions, got %d", len(res.Sessions))
		}
		benchListRespSink = res
	}
}

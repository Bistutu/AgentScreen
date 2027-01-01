package protocol

import (
	"encoding/json"
	"testing"
)

func TestExitCodeMapping(t *testing.T) {
	cases := map[ErrorCode]int{
		ErrInvalidInput:            ExitInvalidInput,
		ErrProtocolMismatch:        ExitInvalidInput,
		ErrRecordingPermission:     ExitPermissionDeny,
		ErrAccessibilityPermission: ExitPermissionDeny,
		ErrInputLeaseDenied:        ExitPermissionDeny,
		ErrDriverSigningBlocked:    ExitPermissionDeny,
		ErrBusy:                    ExitConflict,
		ErrCapacity:                ExitConflict,
		ErrNameInUse:               ExitConflict,
		ErrDisplayMirrored:         ExitConflict,
		ErrNotFound:                ExitNotFound,
		ErrOffline:                 ExitNotFound,
		ErrWindowUnavailable:       ExitNotFound,
		ErrStaleCheckpoint:         ExitNotFound,
		ErrUnsupportedPlatform:     ExitNotFound,
		ErrTimeout:                 ExitTimeout,
		ErrCancelled:               ExitSIGINT,
		ErrCaptureFailed:           ExitRuntimeError,
		ErrTransport:               ExitRuntimeError,
		ErrUnavailable:             ExitRuntimeError,
		ErrInternal:                ExitRuntimeError,
	}
	for code, want := range cases {
		if got := ExitCodeFor(code); got != want {
			t.Errorf("ExitCodeFor(%q) = %d, want %d", code, got, want)
		}
	}
}

func TestEnvelopeJSON(t *testing.T) {
	okEnv := Success("list", map[string]int{"count": 2})
	if !okEnv.OK || okEnv.Schema != SchemaVersion || okEnv.Error != nil {
		t.Fatalf("unexpected success envelope: %+v", okEnv)
	}
	raw, err := json.Marshal(Failure("screenshot", ErrCaptureFailed, "no lease"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded Envelope
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Schema != SchemaVersion || decoded.OK || decoded.Error == nil || decoded.Error.Code != ErrCaptureFailed {
		t.Fatalf("unexpected decoded envelope: %+v", decoded)
	}
}

func BenchmarkExitCodeFor(b *testing.B) {
	codes := []ErrorCode{ErrInvalidInput, ErrRecordingPermission, ErrCapacity, ErrNotFound, ErrTimeout, ErrInternal}
	for i := 0; i < b.N; i++ {
		_ = ExitCodeFor(codes[i%len(codes)])
	}
}

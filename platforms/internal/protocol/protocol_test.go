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
		ErrInternal:                ExitRuntimeError,
	}
	for code, want := range cases {
		if got := ExitCodeFor(code); got != want {
			t.Errorf("ExitCodeFor(%q) = %d, want %d", code, got, want)
		}
	}
}

func TestEnvelopeJSON(t *testing.T) {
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

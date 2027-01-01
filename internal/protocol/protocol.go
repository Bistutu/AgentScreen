package protocol

const (
	// SchemaVersion identifies the unified AgentScreen CLI/IPC JSON envelope.
	SchemaVersion = "agentscreen/v1"
	// EvidenceSchemaVersion identifies structured QA evidence manifests.
	EvidenceSchemaVersion = "agentscreen.evidence/v1"
)

// Canonical process exit codes shared across macOS, Linux, and Windows.
const (
	ExitOK             = 0
	ExitRuntimeError   = 1
	ExitInvalidInput   = 2
	ExitPermissionDeny = 3
	ExitConflict       = 4
	ExitNotFound       = 5
	ExitTimeout        = 124
	ExitSIGINT         = 130
	ExitSIGTERM        = 143
)

// ErrorCode is the closed set of machine-readable error codes in agentscreen/v1.
type ErrorCode string

const (
	ErrInvalidInput            ErrorCode = "invalid_input"
	ErrNotFound                ErrorCode = "not_found"
	ErrOffline                 ErrorCode = "offline"
	ErrBusy                    ErrorCode = "busy"
	ErrCapacity                ErrorCode = "capacity"
	ErrNameInUse               ErrorCode = "name_in_use"
	ErrRecordingPermission     ErrorCode = "recording_permission"
	ErrAccessibilityPermission ErrorCode = "accessibility_permission"
	ErrInputLeaseDenied        ErrorCode = "input_lease_denied"
	ErrDriverSigningBlocked    ErrorCode = "driver_signing_blocked"
	ErrDisplayMirrored         ErrorCode = "display_mirrored"
	ErrWindowUnavailable       ErrorCode = "window_unavailable"
	ErrStaleCheckpoint         ErrorCode = "stale_checkpoint"
	ErrCaptureFailed           ErrorCode = "capture_failed"
	ErrTransport               ErrorCode = "transport"
	ErrUnavailable             ErrorCode = "unavailable"
	ErrUnsupportedPlatform     ErrorCode = "unsupported_platform"
	ErrProtocolMismatch        ErrorCode = "protocol_mismatch"
	ErrTimeout                 ErrorCode = "timeout"
	ErrCancelled               ErrorCode = "cancelled"
	ErrInternal                ErrorCode = "internal"
)

// ExitCodeFor maps a machine-readable ErrorCode to its canonical CLI exit code.
func ExitCodeFor(code ErrorCode) int {
	switch code {
	case ErrInvalidInput, ErrProtocolMismatch:
		return ExitInvalidInput
	case ErrRecordingPermission, ErrAccessibilityPermission, ErrInputLeaseDenied, ErrDriverSigningBlocked:
		return ExitPermissionDeny
	case ErrBusy, ErrCapacity, ErrNameInUse, ErrDisplayMirrored:
		return ExitConflict
	case ErrNotFound, ErrOffline, ErrWindowUnavailable, ErrStaleCheckpoint, ErrUnsupportedPlatform:
		return ExitNotFound
	case ErrTimeout:
		return ExitTimeout
	case ErrCancelled:
		return ExitSIGINT
	default:
		return ExitRuntimeError
	}
}

// APIError is the structured error object emitted inside Envelope.
type APIError struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

// Error implements the Go error interface.
func (e APIError) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return string(e.Code) + ": " + e.Message
}

// Rect is the canonical display/window rectangle across all platforms.
type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Envelope wraps every agentscreen/v1 --json stdout response.
type Envelope struct {
	Schema  string    `json:"schema"`
	OK      bool      `json:"ok"`
	Command string    `json:"command,omitempty"`
	Data    any       `json:"data,omitempty"`
	Error   *APIError `json:"error,omitempty"`
}

// Success builds an ok Envelope for command and payload.
func Success(command string, data any) Envelope {
	return Envelope{
		Schema:  SchemaVersion,
		OK:      true,
		Command: command,
		Data:    data,
	}
}

// Failure builds an error Envelope for command, code, and message.
func Failure(command string, code ErrorCode, message string) Envelope {
	return Envelope{
		Schema:  SchemaVersion,
		OK:      false,
		Command: command,
		Error:   &APIError{Code: code, Message: message},
	}
}

package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bistutu/AgentScreen/platforms/internal/protocol"
)

// Artifact records a single captured screenshot, trace, or recording inside a manifest.
type Artifact struct {
	Kind             string `json:"kind"`
	Path             string `json:"path"`
	SHA256           string `json:"sha256"`
	Bytes            int64  `json:"bytes"`
	Width            int    `json:"width,omitempty"`
	Height           int    `json:"height,omitempty"`
	Backend          string `json:"backend,omitempty"`
	NonUniformPixels *bool  `json:"nonUniformPixels,omitempty"`
	CapturedAt       string `json:"capturedAt"`
}

// FocusAudit captures whether the host foreground app or cursor changed unexpectedly.
type FocusAudit struct {
	FrontmostUnchanged bool `json:"frontmostUnchanged"`
	Violations         int  `json:"violations"`
}

// CleanupReport records deterministic teardown state at session close.
type CleanupReport struct {
	SessionsRemaining int  `json:"sessionsRemaining"`
	TempDirsRemoved   bool `json:"tempDirsRemoved"`
	SHMSegmentsLeaked int  `json:"shmSegmentsLeaked"`
}

// Manifest is the agentscreen.evidence/v1 JSON record stored at agentscreen-manifest.json.
type Manifest struct {
	Schema     string        `json:"schema"`
	SessionID  string        `json:"sessionId"`
	Platform   string        `json:"platform"`
	Backend    string        `json:"backend"`
	StartedAt  string        `json:"startedAt"`
	EndedAt    string        `json:"endedAt,omitempty"`
	Artifacts  []Artifact    `json:"artifacts"`
	FocusAudit FocusAudit    `json:"focusAudit"`
	Cleanup    CleanupReport `json:"cleanup"`
}

// NewManifest creates a baseline manifest with UTC timestamp.
func NewManifest(sessionID, platform, backend string) Manifest {
	return Manifest{
		Schema:     protocol.EvidenceSchemaVersion,
		SessionID:  sessionID,
		Platform:   platform,
		Backend:    backend,
		StartedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		Artifacts:  []Artifact{},
		FocusAudit: FocusAudit{FrontmostUnchanged: true, Violations: 0},
	}
}

// AddFile hashes filePath inside evidenceDir (rejecting path traversal/symlinks escaping dir)
// and appends it as a verified artifact.
func (m *Manifest) AddFile(evidenceDir, filePath, kind, backend string, width, height int, nonUniform *bool) error {
	cleanDir, err := filepath.EvalSymlinks(evidenceDir)
	if err != nil {
		return fmt.Errorf("resolve evidence directory: %w", err)
	}
	cleanFile, err := filepath.EvalSymlinks(filePath)
	if err != nil {
		return fmt.Errorf("resolve artifact file: %w", err)
	}
	rel, err := filepath.Rel(cleanDir, cleanFile)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("artifact %q escapes evidence directory", filePath)
	}
	f, err := os.Open(cleanFile)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("artifact %q must be a regular file", filePath)
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return err
	}
	m.Artifacts = append(m.Artifacts, Artifact{
		Kind:             kind,
		Path:             filepath.ToSlash(rel),
		SHA256:           hex.EncodeToString(hasher.Sum(nil)),
		Bytes:            info.Size(),
		Width:            width,
		Height:           height,
		Backend:          backend,
		NonUniformPixels: nonUniform,
		CapturedAt:       time.Now().UTC().Format(time.RFC3339Nano),
	})
	return nil
}

// WriteAtomically writes agentscreen-manifest.json with 0600 temp + atomic rename.
func (m *Manifest) WriteAtomically(evidenceDir string) (string, error) {
	if err := os.MkdirAll(evidenceDir, 0o700); err != nil {
		return "", err
	}
	if m.EndedAt == "" {
		m.EndedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	dest := filepath.Join(evidenceDir, "agentscreen-manifest.json")
	tmp, err := os.CreateTemp(evidenceDir, ".agentscreen-manifest-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return "", err
	}
	return dest, nil
}

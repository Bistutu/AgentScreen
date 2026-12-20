package evidence

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Bistutu/AgentScreen/platforms/internal/protocol"
)

func TestManifestAddFileAndWriteAtomically(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(imgPath, []byte("fake-png-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(dir, "escape.png")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatal(err)
	}

	m := NewManifest("sf_test", "linux", "xvfb")
	nonUniform := true
	if err := m.AddFile(dir, imgPath, "screenshot", "mit-shm", 1280, 720, &nonUniform); err != nil {
		t.Fatalf("AddFile valid artifact failed: %v", err)
	}
	if err := m.AddFile(dir, outsideFile, "screenshot", "mit-shm", 1, 1, nil); err == nil {
		t.Fatal("AddFile allowed file outside evidence dir")
	}
	if err := m.AddFile(dir, escapeLink, "screenshot", "mit-shm", 1, 1, nil); err == nil {
		t.Fatal("AddFile allowed symlink escaping evidence dir")
	}

	dest, err := m.WriteAtomically(dir)
	if err != nil {
		t.Fatalf("WriteAtomically failed: %v", err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	var got Manifest
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Schema != protocol.EvidenceSchemaVersion || len(got.Artifacts) != 1 || got.Artifacts[0].Path != "shot.png" || len(got.Artifacts[0].SHA256) != 64 {
		t.Fatalf("unexpected manifest: %+v", got)
	}
}

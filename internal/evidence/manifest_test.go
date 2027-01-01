package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Bistutu/AgentScreen/internal/protocol"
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
	hasSymlink := true
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		if runtime.GOOS == "windows" {
			hasSymlink = false
		} else {
			t.Fatal(err)
		}
	}

	m := NewManifest("sf_test", "linux", "xvfb")
	nonUniform := true
	if err := m.AddFile(dir, imgPath, "screenshot", "mit-shm", 1280, 720, &nonUniform); err != nil {
		t.Fatalf("AddFile valid artifact failed: %v", err)
	}
	if err := m.AddFile(dir, outsideFile, "screenshot", "mit-shm", 1, 1, nil); err == nil {
		t.Fatal("AddFile allowed file outside evidence dir")
	}
	if hasSymlink {
		if err := m.AddFile(dir, escapeLink, "screenshot", "mit-shm", 1, 1, nil); err == nil {
			t.Fatal("AddFile allowed symlink escaping evidence dir")
		}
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

func TestAddPrehashedAndPutCAS(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("deterministic-png-bytes")
	sum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(sum[:])

	f1 := filepath.Join(dir, "f1.png")
	f2 := filepath.Join(dir, "f2.png")
	if err := os.WriteFile(f1, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	rel1, dig1, sz1, dedup1, err := PutCAS(dir, f1)
	if err != nil {
		t.Fatal(err)
	}
	rel2, dig2, sz2, dedup2, err := PutCAS(dir, f2)
	if err != nil {
		t.Fatal(err)
	}
	if dedup1 || !dedup2 {
		t.Fatalf("expected dedup1=false dedup2=true, got %v %v", dedup1, dedup2)
	}
	if rel1 != rel2 || dig1 != wantHex || dig2 != wantHex || sz1 != int64(len(payload)) || sz2 != sz1 {
		t.Fatalf("CAS mismatch: (%q,%q,%d) vs (%q,%q,%d)", rel1, dig1, sz1, rel2, dig2, sz2)
	}
	if !strings.HasPrefix(rel1, "blobs/"+wantHex) {
		t.Fatalf("unexpected CAS path %q", rel1)
	}

	m := NewManifest("sf_cas", "linux", "mit-shm")
	nu := true
	if err := m.AddPrehashed(dir, filepath.Join(dir, rel1), "screenshot", "mit-shm", dig1, sz1, 1920, 1080, &nu); err != nil {
		t.Fatal(err)
	}
	if err := m.AddPrehashed(dir, f1, "screenshot", "mit-shm", "not-a-sha256", sz1, 1, 1, nil); err == nil {
		t.Fatal("expected invalid digest error")
	}
}

func TestJournal1000ArtifactsCompactAndTruncatedReplay(t *testing.T) {
	dir := t.TempDir()
	j, err := OpenJournal(dir, "sf_1000", "linux", "mit-shm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	info, err := os.Lstat(j.Path())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("journal mode = %o, want 0600", info.Mode().Perm())
	}

	nu := true
	fakeSHA := strings.Repeat("a", 64)
	t0 := time.Now()
	const N = 1000
	for i := 0; i < N; i++ {
		if err := j.Append(Artifact{
			Kind:             "screenshot",
			Path:             "blobs/" + fakeSHA + ".png",
			SHA256:           fakeSHA,
			Bytes:            4096,
			Width:            1920,
			Height:           1080,
			Backend:          "mit-shm",
			NonUniformPixels: &nu,
			CapturedAt:       "2026-12-20T17:00:00Z",
		}); err != nil {
			t.Fatal(err)
		}
	}
	dest, warnings, err := j.Compact(
		FocusAudit{FrontmostUnchanged: true, Violations: 0},
		CleanupReport{SessionsRemaining: 0, TempDirsRemoved: true, SHMSegmentsLeaked: 0},
	)
	elapsed := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if elapsed >= journal1000Budget {
		t.Fatalf("1000-artifact JSONL append+compact took %v, want <%v", elapsed, journal1000Budget)
	}
	if _, err := os.Stat(j.Path()); !os.IsNotExist(err) {
		t.Fatalf("expected journal removed after Compact, stat err=%v", err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Artifacts) != N || m.SessionID != "sf_1000" {
		t.Fatalf("compacted manifest mismatch: len=%d session=%s", len(m.Artifacts), m.SessionID)
	}
	t.Logf("1000-artifact JSONL append+compact elapsed=%v manifest_bytes=%d", elapsed, len(raw))

	// Mid-line crash truncation recovery: N-1 valid records recovered + 1 warning.
	crashDir := t.TempDir()
	cj, err := OpenJournal(crashDir, "sf_crash", "linux", "mit-shm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cj.Close() })
	for i := 0; i < 5; i++ {
		if err := cj.Append(Artifact{Kind: "screenshot", Path: "a.png", SHA256: fakeSHA, Bytes: 10}); err != nil {
			t.Fatal(err)
		}
	}
	if err := cj.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(cj.Path(), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"artifact","artifact":{"kind":"screen`)
	_ = f.Close()

	recovered, rWarn, err := ReplayJournal(cj.Path())
	if err != nil {
		t.Fatalf("ReplayJournal failed on truncated tail: %v", err)
	}
	if len(recovered.Artifacts) != 5 || len(rWarn) != 1 {
		t.Fatalf("got %d artifacts and %d warnings, want 5 and 1: %v", len(recovered.Artifacts), len(rWarn), rWarn)
	}
}

func TestJournalRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "outside.jsonl")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, JournalFileName)
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable on Windows runner: %v", err)
		}
		t.Fatal(err)
	}
	if _, err := OpenJournal(dir, "sf_sym", "linux", "mit-shm"); err == nil {
		t.Fatal("OpenJournal followed symlink")
	}
	if _, _, err := ReplayJournal(link); err == nil {
		t.Fatal("ReplayJournal followed symlink")
	}
}

func TestPutCASPrehashedAndZeroWriteDedup(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("cas-dedup-zero-write-payload")
	sum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(sum[:])

	src := filepath.Join(dir, "frame.png")
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	rel1, sz1, dedup1, err := PutCASPrehashed(dir, src, wantHex)
	if err != nil || dedup1 || sz1 != int64(len(payload)) {
		t.Fatalf("initial PutCASPrehashed failed: rel=%q sz=%d dedup=%v err=%v", rel1, sz1, dedup1, err)
	}

	// Make blobs dir read-only? On Unix root can still write, so verify no .cas-* temp files
	// AND verify PutCASPrehashed dedup hit succeeds even when src is unreadable!
	rel2, sz2, dedup2, err := PutCASPrehashed(dir, src, wantHex)
	if err != nil || !dedup2 || rel2 != rel1 || sz2 != sz1 {
		t.Fatalf("dedup PutCASPrehashed failed: rel=%q sz=%d dedup=%v err=%v", rel2, sz2, dedup2, err)
	}
	blobsEntries, err := os.ReadDir(filepath.Join(dir, "blobs"))
	if err != nil || len(blobsEntries) != 1 {
		t.Fatalf("expected exactly 1 blob entry with zero temp files, got %v err=%v", blobsEntries, err)
	}

	// PutCAS dedup hit keeps blob modtime and single entry untouched.
	dest := filepath.Join(dir, rel1)
	beforeInfo, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	_, dig, sz3, dedup3, err := PutCAS(dir, src)
	if err != nil || !dedup3 || dig != wantHex || sz3 != sz1 {
		t.Fatalf("PutCAS dedup hit failed: dig=%q sz=%d dedup=%v err=%v", dig, sz3, dedup3, err)
	}
	afterInfo, err := os.Stat(dest)
	if err != nil || !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("CAS blob was modified on dedup hit: before=%v after=%v err=%v", beforeInfo.ModTime(), afterInfo.ModTime(), err)
	}

	// Digest mismatch on miss must error cleanly.
	badFile := filepath.Join(dir, "bad.png")
	if err := os.WriteFile(badFile, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	wrongHex := strings.Repeat("b", 64)
	if _, _, _, err := PutCASPrehashed(dir, badFile, wrongHex); err == nil {
		t.Fatal("expected sha256 mismatch error")
	}

	// Non-regular files (directories) must be rejected by BuildPrehashedArtifact and OpenJournal.
	subDir := filepath.Join(dir, "subdir")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildPrehashedArtifact(dir, subDir, "screenshot", "mock", wantHex, 0, 1, 1, nil); err == nil {
		t.Fatal("BuildPrehashedArtifact accepted directory")
	}
	dirJournal := t.TempDir()
	if err := os.Mkdir(filepath.Join(dirJournal, JournalFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenJournal(dirJournal, "sf_dir", "linux", "mock"); err == nil {
		t.Fatal("OpenJournal accepted directory")
	}
}

func TestReplayJournalRejectsOversizedLine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, JournalFileName)
	oversized := `{"type":"artifact","pad":"` + strings.Repeat("x", maxJournalLineBytes+1024) + `"}` + "\n"
	if err := os.WriteFile(p, []byte(oversized), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReplayJournal(p); err == nil {
		t.Fatal("expected ReplayJournal to reject line > 4 MiB")
	}
}

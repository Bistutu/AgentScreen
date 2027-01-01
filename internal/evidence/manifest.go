package evidence

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Bistutu/AgentScreen/internal/protocol"
)

// JournalFileName is the append-only NDJSON journal written during a session before compaction.
const JournalFileName = "agentscreen-events.jsonl"

// ManifestFileName is the compacted agentscreen.evidence/v1 JSON manifest.
const ManifestFileName = "agentscreen-manifest.json"

// maxJournalLineBytes caps a single JSONL line during ReplayJournal to prevent OOM on corrupt files.
const maxJournalLineBytes = 4 * 1024 * 1024

var casHashBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 64*1024)
		return &b
	},
}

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

type journalEntry struct {
	Type     string    `json:"type"`
	Schema   string    `json:"schema,omitempty"`
	Session  string    `json:"sessionId,omitempty"`
	Platform string    `json:"platform,omitempty"`
	Backend  string    `json:"backend,omitempty"`
	Started  string    `json:"startedAt,omitempty"`
	Artifact *Artifact `json:"artifact,omitempty"`
}

// Journal appends artifact records in O(1) per entry using direct O_APPEND | O_NOFOLLOW JSONL writes,
// compacting once into agentscreen-manifest.json via fsync + atomic rename.
type Journal struct {
	mu          sync.Mutex
	evidenceDir string
	path        string
	file        *os.File
	scratch     bytes.Buffer
	enc         *json.Encoder
	closed      bool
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

// resolveInsideDir verifies filePath resolves strictly inside evidenceDir (rejecting traversal/escaping symlinks).
func resolveInsideDir(evidenceDir, filePath string) (string, string, error) {
	cleanDir, err := filepath.EvalSymlinks(evidenceDir)
	if err != nil {
		return "", "", fmt.Errorf("resolve evidence directory: %w", err)
	}
	cleanFile, err := filepath.EvalSymlinks(filePath)
	if err != nil {
		return "", "", fmt.Errorf("resolve artifact file: %w", err)
	}
	rel, err := filepath.Rel(cleanDir, cleanFile)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", "", fmt.Errorf("artifact %q escapes evidence directory", filePath)
	}
	return cleanFile, filepath.ToSlash(rel), nil
}

// AddFile hashes filePath inside evidenceDir (rejecting path traversal/symlinks escaping dir)
// and appends it as a verified artifact.
func (m *Manifest) AddFile(evidenceDir, filePath, kind, backend string, width, height int, nonUniform *bool) error {
	cleanFile, relSlash, err := resolveInsideDir(evidenceDir, filePath)
	if err != nil {
		return err
	}
	f, err := openNoFollow(cleanFile, os.O_RDONLY, 0)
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
		Path:             relSlash,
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

// AddPrehashed appends an artifact whose true SHA-256 and byte length were computed during write,
// avoiding any redundant disk re-read.
func (m *Manifest) AddPrehashed(evidenceDir, filePath, kind, backend, sha256Hex string, sizeBytes int64, width, height int, nonUniform *bool) error {
	art, err := BuildPrehashedArtifact(evidenceDir, filePath, kind, backend, sha256Hex, sizeBytes, width, height, nonUniform)
	if err != nil {
		return err
	}
	m.Artifacts = append(m.Artifacts, art)
	return nil
}

// BuildPrehashedArtifact validates containment, regular file mode, and digest format without re-reading file contents.
func BuildPrehashedArtifact(evidenceDir, filePath, kind, backend, sha256Hex string, sizeBytes int64, width, height int, nonUniform *bool) (Artifact, error) {
	cleanFile, relSlash, err := resolveInsideDir(evidenceDir, filePath)
	if err != nil {
		return Artifact{}, err
	}
	info, err := os.Lstat(cleanFile)
	if err != nil {
		return Artifact{}, err
	}
	if !info.Mode().IsRegular() {
		return Artifact{}, fmt.Errorf("artifact %q must be a regular file", filePath)
	}
	sum := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !isValidSHA256Hex(sum) {
		return Artifact{}, fmt.Errorf("invalid sha256 digest %q", sha256Hex)
	}
	if sizeBytes < 0 {
		return Artifact{}, fmt.Errorf("artifact size must be non-negative: %d", sizeBytes)
	}
	return Artifact{
		Kind:             kind,
		Path:             relSlash,
		SHA256:           sum,
		Bytes:            sizeBytes,
		Width:            width,
		Height:           height,
		Backend:          backend,
		NonUniformPixels: nonUniform,
		CapturedAt:       time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// PutCAS stores unique artifact bytes under blobs/<sha256><ext> inside evidenceDir (defaulting to .png
// when extension is empty or non-alphanumeric) and returns the relative blob path so identical frames
// are stored once without relying on hardlinks across CI artifact uploaders.
// It hashes before creating any temp file so dedup hits perform zero writes, zero temp files, and zero unlinks.
func PutCAS(evidenceDir, filePath string) (relPath string, sha256Hex string, sizeBytes int64, deduped bool, err error) {
	cleanFile, _, err := resolveInsideDir(evidenceDir, filePath)
	if err != nil {
		return "", "", 0, false, err
	}
	src, err := openNoFollow(cleanFile, os.O_RDONLY, 0)
	if err != nil {
		return "", "", 0, false, err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return "", "", 0, false, err
	}
	if !info.Mode().IsRegular() {
		return "", "", 0, false, fmt.Errorf("artifact %q must be a regular file", filePath)
	}

	bp := casHashBufPool.Get().(*[]byte)
	buf := *bp
	defer casHashBufPool.Put(bp)

	h := sha256.New()
	if _, err := io.CopyBuffer(h, src, buf); err != nil {
		return "", "", 0, false, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	ext := sanitizeExt(filepath.Ext(cleanFile))
	name := sum + ext
	blobsDir := filepath.Join(evidenceDir, "blobs")
	dest := filepath.Join(blobsDir, name)
	relPath = filepath.ToSlash(filepath.Join("blobs", name))

	if existing, statErr := os.Lstat(dest); statErr == nil {
		if !existing.Mode().IsRegular() {
			return "", "", 0, false, fmt.Errorf("CAS blob %q is not a regular file", dest)
		}
		return relPath, sum, info.Size(), true, nil
	} else if !os.IsNotExist(statErr) {
		return "", "", 0, false, statErr
	}

	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return "", "", 0, false, err
	}
	if err := os.MkdirAll(blobsDir, 0o700); err != nil {
		return "", "", 0, false, err
	}
	tmp, err := os.CreateTemp(blobsDir, ".cas-*")
	if err != nil {
		return "", "", 0, false, err
	}
	tmpName := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()

	h.Reset()
	written, err := io.CopyBuffer(io.MultiWriter(tmp, h), src, buf)
	if err != nil {
		_ = tmp.Close()
		return "", "", 0, false, err
	}
	if err := tmp.Close(); err != nil {
		return "", "", 0, false, err
	}
	actualSum := hex.EncodeToString(h.Sum(nil))
	if actualSum != sum {
		name = actualSum + ext
		dest = filepath.Join(blobsDir, name)
		relPath = filepath.ToSlash(filepath.Join("blobs", name))
		if existing, statErr := os.Lstat(dest); statErr == nil {
			if !existing.Mode().IsRegular() {
				return "", "", 0, false, fmt.Errorf("CAS blob %q is not a regular file", dest)
			}
			return relPath, actualSum, written, true, nil
		}
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return "", "", 0, false, err
	}
	renamed = true
	return relPath, actualSum, written, false, nil
}

// PutCASPrehashed stores filePath in the CAS using a caller-computed SHA-256 digest.
// On dedup hits it only stats the destination blob without opening or copying filePath.
func PutCASPrehashed(evidenceDir, filePath, sha256Hex string) (relPath string, sizeBytes int64, deduped bool, err error) {
	sum := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !isValidSHA256Hex(sum) {
		return "", 0, false, fmt.Errorf("invalid sha256 digest %q", sha256Hex)
	}
	cleanFile, _, err := resolveInsideDir(evidenceDir, filePath)
	if err != nil {
		return "", 0, false, err
	}
	info, err := os.Lstat(cleanFile)
	if err != nil {
		return "", 0, false, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, false, fmt.Errorf("artifact %q must be a regular file", filePath)
	}
	ext := sanitizeExt(filepath.Ext(cleanFile))
	name := sum + ext
	blobsDir := filepath.Join(evidenceDir, "blobs")
	dest := filepath.Join(blobsDir, name)
	relPath = filepath.ToSlash(filepath.Join("blobs", name))

	if existing, statErr := os.Lstat(dest); statErr == nil {
		if !existing.Mode().IsRegular() {
			return "", 0, false, fmt.Errorf("CAS blob %q is not a regular file", dest)
		}
		return relPath, existing.Size(), true, nil
	} else if !os.IsNotExist(statErr) {
		return "", 0, false, statErr
	}

	src, err := openNoFollow(cleanFile, os.O_RDONLY, 0)
	if err != nil {
		return "", 0, false, err
	}
	defer src.Close()
	srcInfo, err := src.Stat()
	if err != nil {
		return "", 0, false, err
	}
	if !srcInfo.Mode().IsRegular() {
		return "", 0, false, fmt.Errorf("artifact %q must be a regular file", filePath)
	}
	if err := os.MkdirAll(blobsDir, 0o700); err != nil {
		return "", 0, false, err
	}
	tmp, err := os.CreateTemp(blobsDir, ".cas-*")
	if err != nil {
		return "", 0, false, err
	}
	tmpName := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()

	bp := casHashBufPool.Get().(*[]byte)
	buf := *bp
	defer casHashBufPool.Put(bp)

	h := sha256.New()
	written, err := io.CopyBuffer(io.MultiWriter(tmp, h), src, buf)
	if err != nil {
		_ = tmp.Close()
		return "", 0, false, err
	}
	if err := tmp.Close(); err != nil {
		return "", 0, false, err
	}
	if actual := hex.EncodeToString(h.Sum(nil)); actual != sum {
		return "", 0, false, fmt.Errorf("sha256 mismatch for %q: got %s, want %s", filePath, actual, sum)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return "", 0, false, err
	}
	renamed = true
	return relPath, written, false, nil
}

func sanitizeExt(ext string) string {
	ext = strings.ToLower(ext)
	if len(ext) < 2 || len(ext) > 8 || ext[0] != '.' {
		return ".png"
	}
	for i := 1; i < len(ext); i++ {
		c := ext[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return ".png"
		}
	}
	return ext
}

// OpenJournal opens or creates an append-only 0600 JSONL evidence journal protected by O_NOFOLLOW.
func OpenJournal(evidenceDir, sessionID, platform, backend string) (*Journal, error) {
	if err := os.MkdirAll(evidenceDir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(evidenceDir, JournalFileName)
	f, err := openNoFollow(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open evidence journal: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("evidence journal %q must be a regular file", path)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	j := &Journal{
		evidenceDir: evidenceDir,
		path:        path,
		file:        f,
	}
	j.enc = json.NewEncoder(&j.scratch)
	j.enc.SetEscapeHTML(false)
	if info.Size() == 0 {
		meta := journalEntry{
			Type:     "meta",
			Schema:   protocol.EvidenceSchemaVersion,
			Session:  sessionID,
			Platform: platform,
			Backend:  backend,
			Started:  time.Now().UTC().Format(time.RFC3339Nano),
		}
		if err := j.writeEntryLocked(meta); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return j, nil
}

// Path returns the journal file path on disk.
func (j *Journal) Path() string {
	return j.path
}

// Append writes a single artifact event to the append-only JSONL journal.
func (j *Journal) Append(art Artifact) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return errors.New("evidence journal is closed")
	}
	return j.writeEntryLocked(journalEntry{
		Type:     "artifact",
		Artifact: &art,
	})
}

func (j *Journal) writeEntryLocked(entry journalEntry) error {
	j.scratch.Reset()
	if err := j.enc.Encode(entry); err != nil {
		return err
	}
	_, err := j.file.Write(j.scratch.Bytes())
	return err
}

// Close closes the journal file without compacting it.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil
	}
	j.closed = true
	return j.file.Close()
}

// Compact flushes the journal, replays all valid records (skipping a truncated crash tail),
// writes agentscreen-manifest.json with one fsync + atomic rename, and removes the journal.
func (j *Journal) Compact(focus FocusAudit, cleanup CleanupReport) (string, []string, error) {
	if err := j.Close(); err != nil {
		return "", nil, err
	}
	manifest, warnings, err := ReplayJournal(j.path)
	if err != nil {
		return "", warnings, err
	}
	manifest.FocusAudit = focus
	manifest.Cleanup = cleanup
	dest, err := manifest.WriteAtomically(j.evidenceDir)
	if err != nil {
		return "", warnings, err
	}
	if rmErr := os.Remove(j.path); rmErr != nil && !os.IsNotExist(rmErr) {
		warnings = append(warnings, fmt.Sprintf("remove journal %s: %v", j.path, rmErr))
	}
	return dest, warnings, nil
}

// ReplayJournal parses an append-only JSONL evidence journal, recovering valid entries even when
// the final line was truncated mid-write during a crash.
func ReplayJournal(path string) (Manifest, []string, error) {
	f, err := openNoFollow(path, os.O_RDONLY, 0)
	if err != nil {
		return Manifest{}, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Manifest{}, nil, err
	}
	if !info.Mode().IsRegular() {
		return Manifest{}, nil, fmt.Errorf("evidence journal %q must be a regular file", path)
	}

	m := NewManifest("", "", "")
	var warnings []string
	reader := bufio.NewReaderSize(f, 32*1024)
	var scratch []byte
	lineNo := 0
	for {
		line, tooLarge, readErr := readBoundedJournalLine(reader, &scratch, maxJournalLineBytes)
		if tooLarge {
			return Manifest{}, warnings, fmt.Errorf("journal line %d exceeds %d bytes", lineNo+1, maxJournalLineBytes)
		}
		if readErr != nil && readErr != io.EOF {
			return Manifest{}, warnings, readErr
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			lineNo++
			var entry journalEntry
			if err := json.Unmarshal(trimmed, &entry); err != nil {
				if readErr == io.EOF {
					warnings = append(warnings, fmt.Sprintf("skipped truncated final journal line %d: %v", lineNo, err))
					break
				}
				return Manifest{}, warnings, fmt.Errorf("corrupt journal line %d: %w", lineNo, err)
			}
			switch entry.Type {
			case "meta":
				if entry.Schema != "" {
					m.Schema = entry.Schema
				}
				if entry.Session != "" {
					m.SessionID = entry.Session
				}
				if entry.Platform != "" {
					m.Platform = entry.Platform
				}
				if entry.Backend != "" {
					m.Backend = entry.Backend
				}
				if entry.Started != "" {
					m.StartedAt = entry.Started
				}
			case "artifact":
				if entry.Artifact != nil {
					m.Artifacts = append(m.Artifacts, *entry.Artifact)
				}
			default:
				warnings = append(warnings, fmt.Sprintf("ignored unknown journal entry type %q on line %d", entry.Type, lineNo))
			}
		}
		if readErr == io.EOF {
			break
		}
	}
	if m.Schema == "" {
		m.Schema = protocol.EvidenceSchemaVersion
	}
	return m, warnings, nil
}

// readBoundedJournalLine reads one newline-delimited record up to limit bytes using scratch storage.
func readBoundedJournalLine(rd *bufio.Reader, scratch *[]byte, limit int) ([]byte, bool, error) {
	chunk, err := rd.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		if len(chunk) > limit {
			return nil, true, err
		}
		return chunk, false, err
	}
	buf := (*scratch)[:0]
	if len(chunk) > limit {
		return nil, true, err
	}
	buf = append(buf, chunk...)
	for err == bufio.ErrBufferFull {
		chunk, err = rd.ReadSlice('\n')
		if len(buf)+len(chunk) > limit {
			return nil, true, err
		}
		buf = append(buf, chunk...)
	}
	*scratch = buf
	return buf, false, err
}

// WriteAtomically writes agentscreen-manifest.json with 0600 temp, single fsync, and atomic rename.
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
	dest := filepath.Join(evidenceDir, ManifestFileName)
	tmp, err := os.CreateTemp(evidenceDir, ".agentscreen-manifest-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return "", err
	}
	renamed = true
	return dest, nil
}

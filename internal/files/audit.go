package files

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const MaxAuditFileBytes int64 = 16 << 20 // 16 MiB before rotation

type AuditEntry struct {
	Timestamp      time.Time `json:"timestamp"`
	ActorUserID    string    `json:"actor_user_id"`
	ConnectorID    string    `json:"connector_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	ToolName       string    `json:"tool_name,omitempty"`
	Operation      string    `json:"operation"` // list | read | upload | rename | delete | policy | execute
	RelativePath   string    `json:"relative_path,omitempty"`
	FileID         string    `json:"file_id,omitempty"`
	Bytes          int64     `json:"bytes,omitempty"`
	Outcome        string    `json:"outcome"` // allow | deny | error
	Error          string    `json:"error,omitempty"`
	SandboxJobID   string    `json:"sandbox_job_id,omitempty"`
	PrevHash       string    `json:"prev_hash"`
	EntryHash      string    `json:"entry_hash"`
}

// AuditLogger maintains a tamper-evident, hash-chained local JSONL audit log
// stored strictly outside the shared directory.
type AuditLogger struct {
	mu       sync.Mutex
	path     string
	lastHash string
}

func NewAuditLogger(path string) (*AuditLogger, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("audit log path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create audit log dir: %w", err)
	}
	l := &AuditLogger{path: path, lastHash: "genesis"}
	if err := l.loadLastHash(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return l, nil
}

func (l *AuditLogger) Path() string {
	return l.path
}

func (l *AuditLogger) loadLastHash() error {
	f, err := os.Open(l.path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e AuditEntry
		if err := json.Unmarshal([]byte(line), &e); err == nil && e.EntryHash != "" {
			l.lastHash = e.EntryHash
		}
	}
	return sc.Err()
}

func computeEntryHash(e AuditEntry) string {
	e.EntryHash = ""
	b, _ := json.Marshal(e)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Record appends a hash-chained audit entry. Returns an error if the write fails
// so callers can fail closed on side-effectful operations.
func (l *AuditLogger) Record(entry AuditEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if info, err := os.Stat(l.path); err == nil && info.Size() >= MaxAuditFileBytes {
		rotated := fmt.Sprintf("%s.%d", l.path, time.Now().UTC().Unix())
		_ = os.Rename(l.path, rotated)
		l.lastHash = "rotated:" + l.lastHash
	}

	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	// Redact any accidental bearer/secret substrings in error strings.
	entry.Error = redactAuditString(entry.Error)
	entry.PrevHash = l.lastHash
	entry.EntryHash = computeEntryHash(entry)

	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open audit log: %w", err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return fmt.Errorf("write audit log: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync audit log: %w", err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	l.lastHash = entry.EntryHash
	return nil
}

// Query returns matching audit entries (newest first, bounded by limit).
func (l *AuditLogger) Query(search string, limit int) ([]AuditEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if limit <= 0 || limit > 500 {
		limit = 100
	}
	f, err := os.Open(l.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	needle := strings.ToLower(strings.TrimSpace(search))
	var all []AuditEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e AuditEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(line), needle) {
			continue
		}
		all = append(all, e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	// Reverse to newest first and apply limit.
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	if len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

// VerifyIntegrity validates the SHA-256 hash chain across all lines in the active log.
func (l *AuditLogger) VerifyIntegrity() (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	f, err := os.Open(l.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()

	prev := "genesis"
	count := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e AuditEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return count, fmt.Errorf("corrupt audit entry at line %d: %w", count+1, err)
		}
		if count == 0 && strings.HasPrefix(e.PrevHash, "rotated:") {
			prev = e.PrevHash
		}
		if e.PrevHash != prev {
			return count, fmt.Errorf("audit hash chain broken at line %d", count+1)
		}
		if computeEntryHash(e) != e.EntryHash {
			return count, fmt.Errorf("audit entry tampered at line %d", count+1)
		}
		prev = e.EntryHash
		count++
	}
	return count, sc.Err()
}

func redactAuditString(s string) string {
	lower := strings.ToLower(s)
	if strings.Contains(lower, "bearer ") || strings.Contains(lower, "token=") || strings.Contains(lower, "password=") {
		return "[redacted sensitive detail]"
	}
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

package datastore

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
)

const (
	encMagic       = "LMADENC1"
	backupMagic    = "LMABAK01"
	dbFileName     = "lma-data.db"
	lockFileName   = "writer.lock"
	maxSnippetSize = 180
)

type localSnapshot struct {
	SchemaVersion     int                               `json:"schema_version"`
	WriterGeneration  int64                             `json:"writer_generation"`
	UpdatedAt         time.Time                         `json:"updated_at"`
	Conversations     map[string]Conversation           `json:"conversations"`
	Messages          map[string][]Message              `json:"messages"`
	Checkpoints       map[string][]CompactionCheckpoint `json:"checkpoints"`
	CheckpointHeads   map[string]string                 `json:"checkpoint_heads,omitempty"`
	ToolOutputs       map[string]ToolOutputArtifact     `json:"tool_outputs,omitempty"`
	Instructions      map[string]UserInstructions       `json:"instructions"`
	Memories          map[string]MemoryRecord           `json:"memories"`
	Retention         map[string]RetentionPolicy        `json:"retention"`
	OAuthCredentials  map[string]OAuthCredential        `json:"oauth_credentials,omitempty"`
	PluginCredentials map[string]PluginCredential       `json:"plugin_credentials,omitempty"`
	UsageModelRollups map[string]UsageModelRollup       `json:"usage_model_rollups,omitempty"`
	UsageToolRollups  map[string]UsageToolRollup        `json:"usage_tool_rollups,omitempty"`
}

func newEmptySnapshot() localSnapshot {
	return localSnapshot{
		SchemaVersion:     CurrentSchemaVersion,
		Conversations:     make(map[string]Conversation),
		Messages:          make(map[string][]Message),
		Checkpoints:       make(map[string][]CompactionCheckpoint),
		CheckpointHeads:   make(map[string]string),
		ToolOutputs:       make(map[string]ToolOutputArtifact),
		Instructions:      make(map[string]UserInstructions),
		Memories:          make(map[string]MemoryRecord),
		Retention:         make(map[string]RetentionPolicy),
		OAuthCredentials:  make(map[string]OAuthCredential),
		PluginCredentials: make(map[string]PluginCredential),
		UsageModelRollups: make(map[string]UsageModelRollup),
		UsageToolRollups:  make(map[string]UsageToolRollup),
	}
}

// LocalStore is a single-writer, ACID, optionally AES-256-GCM encrypted local
// private data store owned by the user's CLI process.
type LocalStore struct {
	mu          sync.RWMutex
	storageDir  string
	dbPath      string
	lockFile    *os.File
	encKey      []byte
	data        localSnapshot
	searchIndex map[string]map[string]struct{} // token -> set of "convID|msgID"
	closed      bool
}

func OpenLocalStore(storageDir string, encKey []byte) (*LocalStore, error) {
	if strings.TrimSpace(storageDir) == "" {
		return nil, ErrInvalidInput
	}
	if len(encKey) != 0 && len(encKey) != 32 {
		return nil, errors.New("encryption key must be 32 bytes")
	}
	if err := os.MkdirAll(storageDir, 0700); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(storageDir, lockFileName)
	lf, err := openLockFile(lockPath)
	if err != nil {
		return nil, err
	}
	if err := lockFile(lf); err != nil {
		_ = lf.Close()
		return nil, err
	}
	if err := lf.Truncate(0); err != nil {
		_ = lf.Close()
		return nil, err
	}
	if _, err := lf.Seek(0, io.SeekStart); err != nil {
		_ = lf.Close()
		return nil, err
	}
	_, _ = fmt.Fprintf(lf, "pid=%d\nopened_at=%s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano))

	var keyCopy []byte
	if len(encKey) == 32 {
		keyCopy = append([]byte(nil), encKey...)
	}
	ls := &LocalStore{
		storageDir:  storageDir,
		dbPath:      filepath.Join(storageDir, dbFileName),
		lockFile:    lf,
		encKey:      keyCopy,
		data:        newEmptySnapshot(),
		searchIndex: make(map[string]map[string]struct{}),
	}

	if err := ls.loadLocked(); err != nil {
		_ = lf.Close()
		return nil, err
	}
	ls.data.WriterGeneration++
	ls.data.UpdatedAt = time.Now().UTC()
	if err := ls.saveLocked(); err != nil {
		_ = lf.Close()
		return nil, err
	}
	ls.rebuildIndexLocked()
	return ls, nil
}

func (ls *LocalStore) Close() error {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return nil
	}
	ls.closed = true
	return ls.lockFile.Close()
}

func (ls *LocalStore) WriterGeneration() int64 {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	return ls.data.WriterGeneration
}

func (ls *LocalStore) Encrypted() bool {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	return len(ls.encKey) == 32
}

func (ls *LocalStore) SchemaVersion() int {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	return ls.data.SchemaVersion
}

func (ls *LocalStore) CheckGeneration(expected int64) error {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	if expected > 0 && expected != ls.data.WriterGeneration {
		return ErrStaleGeneration
	}
	return nil
}

func (ls *LocalStore) loadLocked() error {
	raw, err := os.ReadFile(ls.dbPath)
	if errors.Is(err, os.ErrNotExist) {
		ls.data = newEmptySnapshot()
		return nil
	}
	if err != nil {
		return err
	}
	plain, err := decryptIfNeeded(raw, ls.encKey)
	if err != nil {
		return err
	}
	var snap localSnapshot
	if err := json.Unmarshal(plain, &snap); err != nil {
		return fmt.Errorf("corrupted local data store: %w", err)
	}
	if snap.SchemaVersion == 0 {
		snap.SchemaVersion = CurrentSchemaVersion
	}
	if snap.SchemaVersion > CurrentSchemaVersion {
		return fmt.Errorf("local data store schema version %d is newer than supported %d", snap.SchemaVersion, CurrentSchemaVersion)
	}
	if snap.Conversations == nil {
		snap.Conversations = make(map[string]Conversation)
	}
	if snap.Messages == nil {
		snap.Messages = make(map[string][]Message)
	}
	if snap.Checkpoints == nil {
		snap.Checkpoints = make(map[string][]CompactionCheckpoint)
	}
	if snap.Instructions == nil {
		snap.Instructions = make(map[string]UserInstructions)
	}
	if snap.Memories == nil {
		snap.Memories = make(map[string]MemoryRecord)
	}
	if snap.Retention == nil {
		snap.Retention = make(map[string]RetentionPolicy)
	}
	if snap.OAuthCredentials == nil {
		snap.OAuthCredentials = make(map[string]OAuthCredential)
	}
	if snap.PluginCredentials == nil {
		snap.PluginCredentials = make(map[string]PluginCredential)
	}
	ls.data = snap
	return nil
}

func (ls *LocalStore) saveLocked() error {
	plain, err := json.Marshal(ls.data)
	if err != nil {
		return err
	}
	out, err := encryptIfNeeded(plain, ls.encKey)
	if err != nil {
		return err
	}
	tmp := ls.dbPath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := f.Write(out); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, ls.dbPath)
}

func encryptIfNeeded(plain, key []byte) ([]byte, error) {
	if len(key) == 0 {
		return plain, nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nil, nonce, plain, []byte(encMagic))
	var buf bytes.Buffer
	buf.WriteString(encMagic)
	buf.Write(nonce)
	buf.Write(sealed)
	return buf.Bytes(), nil
}

func decryptIfNeeded(raw, key []byte) ([]byte, error) {
	if bytes.HasPrefix(raw, []byte(encMagic)) {
		if len(key) != 32 {
			return nil, ErrDecryptFailed
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, ErrDecryptFailed
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, ErrDecryptFailed
		}
		body := raw[len(encMagic):]
		if len(body) < gcm.NonceSize() {
			return nil, ErrDecryptFailed
		}
		nonce := body[:gcm.NonceSize()]
		ct := body[gcm.NonceSize():]
		plain, err := gcm.Open(nil, nonce, ct, []byte(encMagic))
		if err != nil {
			return nil, ErrDecryptFailed
		}
		return plain, nil
	}
	return raw, nil
}

// BackupToFile writes an integrity-checked (SHA-256) snapshot file with 0600
// permissions. Encrypted stores remain encrypted in backups.
func (ls *LocalStore) BackupToFile(dstPath string) (string, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	raw, err := os.ReadFile(ls.dbPath)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	sumHex := hex.EncodeToString(sum[:])

	var buf bytes.Buffer
	buf.WriteString(backupMagic)
	buf.WriteString(sumHex)
	buf.WriteByte('\n')
	buf.Write(raw)

	if err := os.MkdirAll(filepath.Dir(dstPath), 0700); err != nil {
		return "", err
	}
	tmp := dstPath + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dstPath); err != nil {
		return "", err
	}
	return sumHex, nil
}

// RestoreFromFile verifies the backup checksum and encryption key, then
// atomically replaces the live local store and rebuilds the search index.
func (ls *LocalStore) RestoreFromFile(srcPath string) error {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(raw, []byte(backupMagic)) {
		return errors.New("invalid backup file header")
	}
	rest := raw[len(backupMagic):]
	nl := bytes.IndexByte(rest, '\n')
	if nl != 64 {
		return errors.New("invalid backup checksum header")
	}
	expectedSum := string(rest[:nl])
	payload := rest[nl+1:]
	actual := sha256.Sum256(payload)
	if hex.EncodeToString(actual[:]) != expectedSum {
		return errors.New("backup checksum mismatch")
	}

	ls.mu.Lock()
	defer ls.mu.Unlock()
	plain, err := decryptIfNeeded(payload, ls.encKey)
	if err != nil {
		return err
	}
	var snap localSnapshot
	if err := json.Unmarshal(plain, &snap); err != nil {
		return fmt.Errorf("invalid backup payload: %w", err)
	}
	snap.WriterGeneration = ls.data.WriterGeneration + 1
	snap.UpdatedAt = time.Now().UTC()
	ls.data = snap
	if err := ls.saveLocked(); err != nil {
		return err
	}
	ls.rebuildIndexLocked()
	return nil
}

func tokenize(s string) []string {
	lower := strings.ToLower(s)
	fields := strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	seen := make(map[string]struct{}, len(fields))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if len(f) < 2 {
			continue
		}
		if _, ok := seen[f]; !ok {
			seen[f] = struct{}{}
			out = append(out, f)
		}
	}
	return out
}

func (ls *LocalStore) rebuildIndexLocked() {
	idx := make(map[string]map[string]struct{})
	for convID, msgs := range ls.data.Messages {
		conv := ls.data.Conversations[convID]
		for _, m := range msgs {
			key := convID + "|" + m.ID
			for _, tok := range tokenize(conv.Title + " " + m.Content) {
				if idx[tok] == nil {
					idx[tok] = make(map[string]struct{})
				}
				idx[tok][key] = struct{}{}
			}
		}
	}
	ls.searchIndex = idx
}

func makeSnippet(content, query string) string {
	trimmed := strings.TrimSpace(content)
	if len(trimmed) <= maxSnippetSize {
		return trimmed
	}
	low := strings.ToLower(trimmed)
	qLow := strings.ToLower(strings.TrimSpace(query))
	pos := strings.Index(low, qLow)
	if pos < 0 {
		for _, tok := range tokenize(query) {
			if p := strings.Index(low, tok); p >= 0 {
				pos = p
				break
			}
		}
	}
	if pos < 0 {
		return trimmed[:maxSnippetSize] + "..."
	}
	start := pos - 40
	if start < 0 {
		start = 0
	}
	end := start + maxSnippetSize
	if end > len(trimmed) {
		end = len(trimmed)
	}
	snip := trimmed[start:end]
	if start > 0 {
		snip = "..." + snip
	}
	if end < len(trimmed) {
		snip = snip + "..."
	}
	return snip
}

// --- Backend implementation ---

func (ls *LocalStore) CreateConversation(_ context.Context, conv Conversation) (Conversation, error) {
	if strings.TrimSpace(conv.ProjectID) == "" || strings.TrimSpace(conv.OwnerUserID) == "" {
		return Conversation{}, ErrInvalidInput
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	now := time.Now().UTC()
	if conv.ID == "" {
		conv.ID = uuid.NewString()
	}
	if strings.TrimSpace(conv.Title) == "" {
		conv.Title = "New chat"
	}
	conv.CreatedAt = now
	conv.UpdatedAt = now
	conv.LastActivityAt = now
	ls.data.Conversations[conv.ID] = conv
	if err := ls.saveLocked(); err != nil {
		return Conversation{}, err
	}
	return conv, nil
}

func (ls *LocalStore) GetConversation(_ context.Context, projectID, convID string) (Conversation, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	c, ok := ls.data.Conversations[convID]
	if !ok || (projectID != "" && c.ProjectID != projectID) {
		return Conversation{}, ErrNotFound
	}
	return c, nil
}

func (ls *LocalStore) ListConversations(_ context.Context, projectID string, includeArchived bool, limit, offset int) ([]Conversation, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	var out []Conversation
	for _, c := range ls.data.Conversations {
		if projectID != "" && c.ProjectID != projectID {
			continue
		}
		if !includeArchived && c.ArchivedAt != nil {
			continue
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].LastActivityAt.After(out[j].LastActivityAt)
	})
	if offset > 0 {
		if offset >= len(out) {
			return []Conversation{}, nil
		}
		out = out[offset:]
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (ls *LocalStore) UpdateConversation(_ context.Context, conv Conversation) (Conversation, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	existing, ok := ls.data.Conversations[conv.ID]
	if !ok || (conv.ProjectID != "" && existing.ProjectID != conv.ProjectID) {
		return Conversation{}, ErrNotFound
	}
	conv.ProjectID = existing.ProjectID
	conv.OwnerUserID = existing.OwnerUserID
	conv.CreatedAt = existing.CreatedAt
	conv.UpdatedAt = time.Now().UTC()
	if conv.LastActivityAt.IsZero() {
		conv.LastActivityAt = existing.LastActivityAt
	}
	ls.data.Conversations[conv.ID] = conv
	if err := ls.saveLocked(); err != nil {
		return Conversation{}, err
	}
	ls.rebuildIndexLocked()
	return conv, nil
}

func (ls *LocalStore) DeleteConversation(_ context.Context, projectID, convID string) (DeleteReport, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	c, ok := ls.data.Conversations[convID]
	if !ok || (projectID != "" && c.ProjectID != projectID) {
		return DeleteReport{}, ErrNotFound
	}
	rep := ls.deleteConversationLocked(convID)
	if err := ls.saveLocked(); err != nil {
		return DeleteReport{}, err
	}
	ls.rebuildIndexLocked()
	return rep, nil
}

func (ls *LocalStore) deleteConversationLocked(convID string) DeleteReport {
	rep := DeleteReport{
		DeletedConversations: 1,
		DeletedMessages:      len(ls.data.Messages[convID]),
		DeletedCheckpoints:   len(ls.data.Checkpoints[convID]),
		CompletedAt:          time.Now().UTC(),
	}
	delete(ls.data.Conversations, convID)
	delete(ls.data.Messages, convID)
	delete(ls.data.Checkpoints, convID)
	for id, output := range ls.data.ToolOutputs {
		if output.ConversationID == convID {
			delete(ls.data.ToolOutputs, id)
		}
	}
	delete(ls.data.CheckpointHeads, convID)
	for id, mem := range ls.data.Memories {
		if mem.SourceConversationID == convID && !mem.RetainOnChatDelete {
			delete(ls.data.Memories, id)
			rep.DeletedMemories++
		}
	}
	return rep
}

func (ls *LocalStore) AppendMessage(_ context.Context, msg Message) (Message, error) {
	if msg.ConversationID == "" || msg.ProjectID == "" || msg.Role == "" {
		return Message{}, ErrInvalidInput
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	conv, ok := ls.data.Conversations[msg.ConversationID]
	if !ok || conv.ProjectID != msg.ProjectID {
		return Message{}, ErrNotFound
	}
	// Idempotency on (conversation_id, turn_id, role): reconnect/retry must not duplicate persisted messages.
	if msg.TurnID != "" {
		for _, existing := range ls.data.Messages[msg.ConversationID] {
			if existing.TurnID == msg.TurnID && existing.Role == msg.Role {
				return existing, nil
			}
		}
	}
	if msg.ID == "" {
		msg.ID = uuid.NewString()
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	ls.data.Messages[msg.ConversationID] = append(ls.data.Messages[msg.ConversationID], msg)
	conv.LastActivityAt = msg.CreatedAt
	conv.UpdatedAt = msg.CreatedAt
	ls.data.Conversations[msg.ConversationID] = conv
	if err := ls.saveLocked(); err != nil {
		return Message{}, err
	}
	key := msg.ConversationID + "|" + msg.ID
	for _, tok := range tokenize(conv.Title + " " + msg.Content) {
		if ls.searchIndex[tok] == nil {
			ls.searchIndex[tok] = make(map[string]struct{})
		}
		ls.searchIndex[tok][key] = struct{}{}
	}
	return msg, nil
}

func (ls *LocalStore) ListMessages(_ context.Context, projectID, convID string) ([]Message, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	conv, ok := ls.data.Conversations[convID]
	if !ok || (projectID != "" && conv.ProjectID != projectID) {
		return nil, ErrNotFound
	}
	msgs := ls.data.Messages[convID]
	out := make([]Message, len(msgs))
	copy(out, msgs)
	return out, nil
}

func (ls *LocalStore) TruncateMessagesFrom(_ context.Context, projectID, convID, fromMessageID string) (int, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	conv, ok := ls.data.Conversations[convID]
	if !ok || (projectID != "" && conv.ProjectID != projectID) {
		return 0, ErrNotFound
	}
	target := strings.TrimSpace(fromMessageID)
	if target == "" {
		return 0, nil
	}
	turnCandidate := strings.TrimPrefix(strings.TrimPrefix(target, "u-"), "a-")
	msgs := ls.data.Messages[convID]
	pivot := -1
	for i, m := range msgs {
		if m.ID == target || (turnCandidate != "" && m.TurnID == turnCandidate) {
			pivot = i
			break
		}
	}
	if pivot < 0 {
		return 0, nil
	}
	removed := len(msgs) - pivot
	ls.data.Messages[convID] = append([]Message(nil), msgs[:pivot]...)
	ls.rebuildIndexLocked()
	if err := ls.saveLocked(); err != nil {
		return 0, err
	}
	return removed, nil
}

func (ls *LocalStore) SearchMessages(_ context.Context, q SearchQuery) ([]SearchHit, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	tokens := tokenize(q.Query)
	if len(tokens) == 0 && strings.TrimSpace(q.Query) == "" {
		return []SearchHit{}, nil
	}
	var candidates map[string]struct{}
	for _, tok := range tokens {
		posting := ls.searchIndex[tok]
		if len(posting) == 0 {
			return []SearchHit{}, nil
		}
		if candidates == nil {
			candidates = make(map[string]struct{}, len(posting))
			for k := range posting {
				candidates[k] = struct{}{}
			}
		} else {
			for k := range candidates {
				if _, ok := posting[k]; !ok {
					delete(candidates, k)
				}
			}
		}
	}

	qLower := strings.ToLower(strings.TrimSpace(q.Query))
	var hits []SearchHit
	for key := range candidates {
		parts := strings.SplitN(key, "|", 2)
		if len(parts) != 2 {
			continue
		}
		conv, ok := ls.data.Conversations[parts[0]]
		if !ok || (q.ProjectID != "" && conv.ProjectID != q.ProjectID) {
			continue
		}
		for _, m := range ls.data.Messages[parts[0]] {
			if m.ID != parts[1] {
				continue
			}
			if q.Model != "" && m.Model != q.Model {
				continue
			}
			if q.ConnectorID != "" && m.ConnectorID != q.ConnectorID {
				continue
			}
			if q.From != nil && m.CreatedAt.Before(*q.From) {
				continue
			}
			if q.To != nil && m.CreatedAt.After(*q.To) {
				continue
			}
			if qLower != "" && !strings.Contains(strings.ToLower(conv.Title+" "+m.Content), qLower) {
				// All tokens matched; still allow multi-word token match.
			}
			hits = append(hits, SearchHit{
				ConversationID:    conv.ID,
				ConversationTitle: conv.Title,
				MessageID:         m.ID,
				TurnID:            m.TurnID,
				ProjectID:         conv.ProjectID,
				Snippet:           makeSnippet(m.Content, q.Query),
				Model:             m.Model,
				ConnectorID:       m.ConnectorID,
				CreatedAt:         m.CreatedAt,
			})
			break
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		return hits[i].CreatedAt.After(hits[j].CreatedAt)
	})
	if q.Offset > 0 {
		if q.Offset >= len(hits) {
			return []SearchHit{}, nil
		}
		hits = hits[q.Offset:]
	}
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

func (ls *LocalStore) Reindex(_ context.Context, _ string) error {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.rebuildIndexLocked()
	return nil
}

func (ls *LocalStore) SaveCheckpoint(_ context.Context, cp CompactionCheckpoint) (CompactionCheckpoint, error) {
	if cp.ConversationID == "" || cp.ProjectID == "" {
		return CompactionCheckpoint{}, ErrInvalidInput
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	conv, ok := ls.data.Conversations[cp.ConversationID]
	if !ok || conv.ProjectID != cp.ProjectID {
		return CompactionCheckpoint{}, ErrNotFound
	}
	// Prevent duplicate compaction for the same covered message across pods.
	existing := ls.data.Checkpoints[cp.ConversationID]
	for _, e := range existing {
		if e.CoveredUntilMessageID != "" && e.CoveredUntilMessageID == cp.CoveredUntilMessageID {
			if ls.data.CheckpointHeads == nil {
				ls.data.CheckpointHeads = make(map[string]string)
			}
			ls.data.CheckpointHeads[cp.ConversationID] = e.ID
			if err := ls.saveLocked(); err != nil {
				return CompactionCheckpoint{}, err
			}
			return e, nil
		}
	}
	if cp.ID == "" {
		cp.ID = uuid.NewString()
	}
	if cp.FormatVersion == 0 {
		cp.FormatVersion = 1
	}
	cp.Version = len(existing) + 1
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now().UTC()
	}
	ls.data.Checkpoints[cp.ConversationID] = append(existing, cp)
	if ls.data.CheckpointHeads == nil {
		ls.data.CheckpointHeads = make(map[string]string)
	}
	ls.data.CheckpointHeads[cp.ConversationID] = cp.ID
	if err := ls.saveLocked(); err != nil {
		return CompactionCheckpoint{}, err
	}
	return cp, nil
}

func (ls *LocalStore) ListCheckpoints(_ context.Context, projectID, convID string) ([]CompactionCheckpoint, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	conv, ok := ls.data.Conversations[convID]
	if !ok || (projectID != "" && conv.ProjectID != projectID) {
		return nil, ErrNotFound
	}
	cps := ls.data.Checkpoints[convID]
	out := make([]CompactionCheckpoint, len(cps))
	copy(out, cps)
	return out, nil
}

func (ls *LocalStore) GetActiveCheckpoint(_ context.Context, projectID, convID string) (*CompactionCheckpoint, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	conv, ok := ls.data.Conversations[convID]
	if !ok || conv.ProjectID != projectID {
		return nil, ErrNotFound
	}
	cps := ls.data.Checkpoints[convID]
	if len(cps) == 0 {
		return nil, nil
	}
	head := ls.data.CheckpointHeads[convID]
	if head != "" {
		for _, cp := range cps {
			if cp.ID == head {
				copy := cp
				return &copy, nil
			}
		}
	}
	copy := cps[len(cps)-1]
	return &copy, nil
}

func (ls *LocalStore) SaveToolOutput(_ context.Context, output ToolOutputArtifact) (ToolOutputArtifact, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	conv, ok := ls.data.Conversations[output.ConversationID]
	if !ok || conv.ProjectID != output.ProjectID || output.CallID == "" {
		return ToolOutputArtifact{}, ErrInvalidInput
	}
	if output.ID == "" {
		output.ID = uuid.NewString()
	}
	if output.CreatedAt.IsZero() {
		output.CreatedAt = time.Now().UTC()
	}
	if output.ExpiresAt != nil && !output.ExpiresAt.After(output.CreatedAt) {
		return ToolOutputArtifact{}, ErrInvalidInput
	}
	if len(output.OutputSchema) > 65536 || (len(output.OutputSchema) > 0 && !json.Valid(output.OutputSchema)) {
		return ToolOutputArtifact{}, ErrInvalidInput
	}
	if ls.data.ToolOutputs == nil {
		ls.data.ToolOutputs = make(map[string]ToolOutputArtifact)
	}
	if _, exists := ls.data.ToolOutputs[output.ID]; exists {
		return ToolOutputArtifact{}, ErrInvalidInput
	}
	ls.data.ToolOutputs[output.ID] = output
	if err := ls.saveLocked(); err != nil {
		delete(ls.data.ToolOutputs, output.ID)
		return ToolOutputArtifact{}, err
	}
	return output, nil
}

func (ls *LocalStore) GetToolOutput(_ context.Context, projectID, convID, artifactID string) (ToolOutputArtifact, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	conv, ok := ls.data.Conversations[convID]
	if !ok || conv.ProjectID != projectID {
		return ToolOutputArtifact{}, ErrNotFound
	}
	out, ok := ls.data.ToolOutputs[artifactID]
	if !ok || out.ProjectID != projectID || out.ConversationID != convID {
		return ToolOutputArtifact{}, ErrNotFound
	}
	if out.ExpiresAt != nil && !time.Now().Before(*out.ExpiresAt) {
		return ToolOutputArtifact{}, ErrNotFound
	}
	return out, nil
}

func (ls *LocalStore) ActivateCheckpoint(_ context.Context, projectID, convID, checkpointID string) (CompactionCheckpoint, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	conv, ok := ls.data.Conversations[convID]
	if !ok || conv.ProjectID != projectID {
		return CompactionCheckpoint{}, ErrNotFound
	}
	for _, cp := range ls.data.Checkpoints[convID] {
		if cp.ID != checkpointID {
			continue
		}
		if ls.data.CheckpointHeads == nil {
			ls.data.CheckpointHeads = make(map[string]string)
		}
		ls.data.CheckpointHeads[convID] = cp.ID
		if err := ls.saveLocked(); err != nil {
			return CompactionCheckpoint{}, err
		}
		return cp, nil
	}
	return CompactionCheckpoint{}, ErrNotFound
}

func (ls *LocalStore) GetInstructions(_ context.Context, userID string) (UserInstructions, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	inst, ok := ls.data.Instructions[userID]
	if !ok {
		return UserInstructions{UserID: userID, Enabled: false}, nil
	}
	return inst, nil
}

func (ls *LocalStore) SaveInstructions(_ context.Context, inst UserInstructions) (UserInstructions, error) {
	if inst.UserID == "" {
		return UserInstructions{}, ErrInvalidInput
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	existing := ls.data.Instructions[inst.UserID]
	now := time.Now().UTC()
	inst.RevisionID = uuid.NewString()
	inst.UpdatedAt = now
	hist := append([]InstructionRevision(nil), existing.History...)
	hist = append(hist, InstructionRevision{
		RevisionID: inst.RevisionID,
		Background: inst.Background,
		Tone:       inst.Tone,
		Additional: inst.Additional,
		CreatedAt:  now,
	})
	if len(hist) > 50 {
		hist = hist[len(hist)-50:]
	}
	inst.History = hist
	ls.data.Instructions[inst.UserID] = inst
	if err := ls.saveLocked(); err != nil {
		return UserInstructions{}, err
	}
	return inst, nil
}

func (ls *LocalStore) ClearInstructionsHistory(_ context.Context, userID string) error {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	inst := ls.data.Instructions[userID]
	inst.UserID = userID
	inst.Background = ""
	inst.Tone = ""
	inst.Additional = ""
	inst.Enabled = false
	inst.History = nil
	inst.UpdatedAt = time.Now().UTC()
	ls.data.Instructions[userID] = inst
	return ls.saveLocked()
}

func (ls *LocalStore) UpsertMemory(_ context.Context, mem MemoryRecord) (MemoryRecord, error) {
	if mem.ProjectID == "" || mem.OwnerUserID == "" || strings.TrimSpace(mem.Content) == "" {
		return MemoryRecord{}, ErrInvalidInput
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	now := time.Now().UTC()
	if mem.ID == "" {
		mem.ID = uuid.NewString()
		mem.CreatedAt = now
	} else if ex, ok := ls.data.Memories[mem.ID]; ok {
		mem.CreatedAt = ex.CreatedAt
		mem.ProjectID = ex.ProjectID
		mem.OwnerUserID = ex.OwnerUserID
	} else if mem.CreatedAt.IsZero() {
		mem.CreatedAt = now
	}
	if mem.Status == "" {
		mem.Status = "candidate"
	}
	if mem.Status == "confirmed" && mem.ConfirmedAt == nil {
		mem.ConfirmedAt = &now
	}
	mem.UpdatedAt = now
	ls.data.Memories[mem.ID] = mem
	if err := ls.saveLocked(); err != nil {
		return MemoryRecord{}, err
	}
	return mem, nil
}

func (ls *LocalStore) ListMemories(_ context.Context, projectID string, status string) ([]MemoryRecord, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	var out []MemoryRecord
	for _, m := range ls.data.Memories {
		if projectID != "" && m.ProjectID != projectID {
			continue
		}
		if status != "" && m.Status != status {
			continue
		}
		if m.Status == "forgotten" {
			continue
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

func (ls *LocalStore) SearchMemories(_ context.Context, projectID, query string, limit int) ([]MemoryRecord, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	toks := tokenize(query)
	var out []MemoryRecord
	for _, m := range ls.data.Memories {
		if projectID != "" && m.ProjectID != projectID {
			continue
		}
		if m.Status != "confirmed" {
			continue
		}
		if len(toks) > 0 {
			low := strings.ToLower(m.Content + " " + strings.Join(m.Tags, " "))
			matched := false
			for _, t := range toks {
				if strings.Contains(low, t) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (ls *LocalStore) ForgetMemory(_ context.Context, projectID, memoryID string) error {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	m, ok := ls.data.Memories[memoryID]
	if !ok || (projectID != "" && m.ProjectID != projectID) {
		return ErrNotFound
	}
	delete(ls.data.Memories, memoryID)
	return ls.saveLocked()
}

func (ls *LocalStore) GetRetentionPolicy(_ context.Context, userID string) (RetentionPolicy, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	pol, ok := ls.data.Retention[userID]
	if !ok {
		return RetentionPolicy{UserID: userID, StatsOverviewWidget: true}, nil
	}
	return pol, nil
}

func (ls *LocalStore) SaveRetentionPolicy(_ context.Context, pol RetentionPolicy) (RetentionPolicy, error) {
	if pol.UserID == "" {
		return RetentionPolicy{}, ErrInvalidInput
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	pol.UpdatedAt = time.Now().UTC()
	ls.data.Retention[pol.UserID] = pol
	if err := ls.saveLocked(); err != nil {
		return RetentionPolicy{}, err
	}
	return pol, nil
}

func (ls *LocalStore) ApplyRetention(_ context.Context, userID, projectID string, now time.Time) (DeleteReport, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	pol := ls.data.Retention[userID]
	var chatsBefore, memsBefore *time.Time
	if pol.ChatRetentionDays != nil && *pol.ChatRetentionDays > 0 {
		t := now.Add(-time.Duration(*pol.ChatRetentionDays) * 24 * time.Hour)
		chatsBefore = &t
	}
	if pol.MemoryRetentionDays != nil && *pol.MemoryRetentionDays > 0 {
		t := now.Add(-time.Duration(*pol.MemoryRetentionDays) * 24 * time.Hour)
		memsBefore = &t
	}
	return ls.bulkDeleteLocked(projectID, chatsBefore, memsBefore)
}

func (ls *LocalStore) BulkDeleteBefore(_ context.Context, _, projectID string, chatsBefore, memoriesBefore *time.Time) (DeleteReport, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.bulkDeleteLocked(projectID, chatsBefore, memoriesBefore)
}

func (ls *LocalStore) bulkDeleteLocked(projectID string, chatsBefore, memoriesBefore *time.Time) (DeleteReport, error) {
	rep := DeleteReport{CompletedAt: time.Now().UTC()}
	changed := false
	if chatsBefore != nil {
		for id, c := range ls.data.Conversations {
			if projectID != "" && c.ProjectID != projectID {
				continue
			}
			if c.LastActivityAt.Before(*chatsBefore) {
				sub := ls.deleteConversationLocked(id)
				rep.DeletedConversations += sub.DeletedConversations
				rep.DeletedMessages += sub.DeletedMessages
				rep.DeletedCheckpoints += sub.DeletedCheckpoints
				rep.DeletedMemories += sub.DeletedMemories
				changed = true
			}
		}
	}
	if memoriesBefore != nil {
		for id, m := range ls.data.Memories {
			if projectID != "" && m.ProjectID != projectID {
				continue
			}
			refTime := m.UpdatedAt
			if m.ConfirmedAt != nil {
				refTime = *m.ConfirmedAt
			}
			if refTime.Before(*memoriesBefore) {
				delete(ls.data.Memories, id)
				rep.DeletedMemories++
				changed = true
			}
		}
	}
	if changed {
		if err := ls.saveLocked(); err != nil {
			return DeleteReport{}, err
		}
		ls.rebuildIndexLocked()
	}
	return rep, nil
}

func (ls *LocalStore) ExportAll(_ context.Context, userID, projectID string) (ExportBundle, error) {
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	b := ExportBundle{
		SchemaVersion:       ls.data.SchemaVersion,
		ExportedAt:          time.Now().UTC(),
		ActiveCheckpointIDs: make(map[string]string),
	}
	for _, c := range ls.data.Conversations {
		if projectID != "" && c.ProjectID != projectID {
			continue
		}
		b.Conversations = append(b.Conversations, c)
		b.Messages = append(b.Messages, ls.data.Messages[c.ID]...)
		b.Checkpoints = append(b.Checkpoints, ls.data.Checkpoints[c.ID]...)
		if id := ls.data.CheckpointHeads[c.ID]; id != "" {
			b.ActiveCheckpointIDs[c.ID] = id
		}
	}
	for _, output := range ls.data.ToolOutputs {
		if (projectID == "" || output.ProjectID == projectID) && (output.ExpiresAt == nil || time.Now().Before(*output.ExpiresAt)) {
			b.ToolOutputs = append(b.ToolOutputs, output)
		}
	}
	for _, m := range ls.data.Memories {
		if projectID != "" && m.ProjectID != projectID {
			continue
		}
		b.Memories = append(b.Memories, m)
	}
	if inst, ok := ls.data.Instructions[userID]; ok {
		cp := inst
		b.Instructions = &cp
	}
	if pol, ok := ls.data.Retention[userID]; ok {
		cp := pol
		b.Retention = &cp
	}
	return b, nil
}

func (ls *LocalStore) ImportBundle(_ context.Context, userID string, bundle ExportBundle) error {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	for _, c := range bundle.Conversations {
		ls.data.Conversations[c.ID] = c
	}
	for _, m := range bundle.Messages {
		dup := false
		for _, ex := range ls.data.Messages[m.ConversationID] {
			if ex.ID == m.ID || (m.TurnID != "" && ex.TurnID == m.TurnID && ex.Role == m.Role) {
				dup = true
				break
			}
		}
		if !dup {
			ls.data.Messages[m.ConversationID] = append(ls.data.Messages[m.ConversationID], m)
		}
	}
	for _, cp := range bundle.Checkpoints {
		ls.data.Checkpoints[cp.ConversationID] = append(ls.data.Checkpoints[cp.ConversationID], cp)
	}
	if ls.data.ToolOutputs == nil {
		ls.data.ToolOutputs = make(map[string]ToolOutputArtifact)
	}
	for _, output := range bundle.ToolOutputs {
		ls.data.ToolOutputs[output.ID] = output
	}
	if ls.data.CheckpointHeads == nil {
		ls.data.CheckpointHeads = make(map[string]string)
	}
	for convID, id := range bundle.ActiveCheckpointIDs {
		for _, cp := range ls.data.Checkpoints[convID] {
			if cp.ID == id {
				ls.data.CheckpointHeads[convID] = id
				break
			}
		}
	}
	for _, mem := range bundle.Memories {
		ls.data.Memories[mem.ID] = mem
	}
	if bundle.Instructions != nil {
		inst := *bundle.Instructions
		if inst.UserID == "" {
			inst.UserID = userID
		}
		ls.data.Instructions[inst.UserID] = inst
	}
	if bundle.Retention != nil {
		pol := *bundle.Retention
		if pol.UserID == "" {
			pol.UserID = userID
		}
		ls.data.Retention[pol.UserID] = pol
	}
	if err := ls.saveLocked(); err != nil {
		return err
	}
	ls.rebuildIndexLocked()
	return nil
}

func oauthCredMapKey(userID, integrationKey string) string {
	return strings.TrimSpace(userID) + "|" + strings.TrimSpace(integrationKey)
}

func (ls *LocalStore) GetOAuthCredential(_ context.Context, userID, integrationKey string) (OAuthCredential, error) {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(integrationKey) == "" {
		return OAuthCredential{}, ErrInvalidInput
	}
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	c, ok := ls.data.OAuthCredentials[oauthCredMapKey(userID, integrationKey)]
	if !ok {
		return OAuthCredential{}, ErrNotFound
	}
	return c, nil
}

// FindOAuthCredentialByIntegration looks up a credential in this single-owner
// LocalStore by integrationKey (matching either the CLI "local" user or a
// browser-synced LMA user ID).
func (ls *LocalStore) FindOAuthCredentialByIntegration(_ context.Context, integrationKey string) (OAuthCredential, error) {
	key := strings.TrimSpace(integrationKey)
	if key == "" {
		return OAuthCredential{}, ErrInvalidInput
	}
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	if c, ok := ls.data.OAuthCredentials[oauthCredMapKey("local", key)]; ok {
		return c, nil
	}
	for _, c := range ls.data.OAuthCredentials {
		if c.IntegrationKey == key || c.Provider == key {
			return c, nil
		}
	}
	return OAuthCredential{}, ErrNotFound
}

func (ls *LocalStore) ListOAuthCredentials(_ context.Context, userID string) ([]OAuthCredential, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, ErrInvalidInput
	}
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	var out []OAuthCredential
	for _, c := range ls.data.OAuthCredentials {
		if c.UserID == userID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].IntegrationKey < out[j].IntegrationKey
	})
	return out, nil
}

func (ls *LocalStore) UpsertOAuthCredential(_ context.Context, cred OAuthCredential, expectedVersion int64) (OAuthCredential, error) {
	cred.UserID = strings.TrimSpace(cred.UserID)
	cred.IntegrationKey = strings.TrimSpace(cred.IntegrationKey)
	if cred.UserID == "" || cred.IntegrationKey == "" || strings.TrimSpace(cred.AccessToken) == "" {
		return OAuthCredential{}, ErrInvalidInput
	}
	if strings.TrimSpace(cred.Provider) == "" {
		cred.Provider = cred.IntegrationKey
	}
	if strings.TrimSpace(cred.TokenType) == "" {
		cred.TokenType = "Bearer"
	}

	ls.mu.Lock()
	defer ls.mu.Unlock()
	k := oauthCredMapKey(cred.UserID, cred.IntegrationKey)
	existing, exists := ls.data.OAuthCredentials[k]
	if expectedVersion > 0 {
		if !exists || existing.Version != expectedVersion {
			return OAuthCredential{}, ErrVersionConflict
		}
	}
	now := time.Now().UTC()
	if exists {
		cred.CreatedAt = existing.CreatedAt
		cred.Version = existing.Version + 1
	} else {
		cred.CreatedAt = now
		cred.Version = 1
	}
	cred.UpdatedAt = now
	if ls.data.OAuthCredentials == nil {
		ls.data.OAuthCredentials = make(map[string]OAuthCredential)
	}
	ls.data.OAuthCredentials[k] = cred
	if err := ls.saveLocked(); err != nil {
		return OAuthCredential{}, err
	}
	return cred, nil
}

func (ls *LocalStore) DeleteOAuthCredential(_ context.Context, userID, integrationKey string) error {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(integrationKey) == "" {
		return ErrInvalidInput
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	k := oauthCredMapKey(userID, integrationKey)
	if _, ok := ls.data.OAuthCredentials[k]; !ok {
		return ErrNotFound
	}
	delete(ls.data.OAuthCredentials, k)
	return ls.saveLocked()
}

func usageModelRollupKey(userID, projectID, day, model, connectorID string) string {
	return userID + "\x00" + projectID + "\x00" + day + "\x00" + model + "\x00" + connectorID
}

func usageToolRollupKey(userID, projectID, day, serverID, toolName, connectorID string) string {
	return userID + "\x00" + projectID + "\x00" + day + "\x00" + serverID + "\x00" + toolName + "\x00" + connectorID
}

func (ls *LocalStore) RecordUsageTurn(_ context.Context, ev UsageTurnEvent) error {
	ev.UserID = strings.TrimSpace(ev.UserID)
	ev.ProjectID = strings.TrimSpace(ev.ProjectID)
	if ev.UserID == "" {
		return ErrInvalidInput
	}
	day := UsageBucketDay(ev.OccurredAt)
	now := time.Now().UTC()
	model := strings.TrimSpace(ev.Model)
	connID := strings.TrimSpace(ev.ConnectorID)

	turns := int64(1)
	if ev.CompactionCount > 0 && model == "" && ev.PromptTokens == 0 && ev.EvalTokens == 0 && len(ev.ToolCalls) == 0 {
		turns = 0
	}

	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.data.UsageModelRollups == nil {
		ls.data.UsageModelRollups = make(map[string]UsageModelRollup)
	}
	if ls.data.UsageToolRollups == nil {
		ls.data.UsageToolRollups = make(map[string]UsageToolRollup)
	}

	if turns > 0 || ev.CompactionCount > 0 || ev.PromptTokens > 0 || ev.EvalTokens > 0 || ev.TotalDurationNS > 0 {
		mk := usageModelRollupKey(ev.UserID, ev.ProjectID, day, model, connID)
		r := ls.data.UsageModelRollups[mk]
		r.UserID = ev.UserID
		r.ProjectID = ev.ProjectID
		r.BucketDay = day
		r.Model = model
		r.ConnectorID = connID
		r.Turns += turns
		if ev.Interrupted {
			r.InterruptedTurns++
		}
		r.PromptTokens += ev.PromptTokens
		r.EvalTokens += ev.EvalTokens
		r.EvalDurationNS += ev.EvalDurationNS
		r.LoadDurationNS += ev.LoadDurationNS
		r.TotalDurationNS += ev.TotalDurationNS
		r.Compactions += ev.CompactionCount
		if ev.ReliabilityChecked {
			r.ReliabilityChecked++
		}
		r.ReliabilityRepairs += ev.ReliabilityRepairs
		r.ReliabilityIssues += ev.ReliabilityIssues
		r.UpdatedAt = now
		ls.data.UsageModelRollups[mk] = r
	}

	for _, tc := range ev.ToolCalls {
		toolName := strings.TrimSpace(tc.ToolName)
		if toolName == "" {
			continue
		}
		serverID := strings.TrimSpace(tc.ServerID)
		tcConnID := strings.TrimSpace(tc.ConnectorID)
		if tcConnID == "" {
			tcConnID = connID
		}
		tk := usageToolRollupKey(ev.UserID, ev.ProjectID, day, serverID, toolName, tcConnID)
		r := ls.data.UsageToolRollups[tk]
		r.UserID = ev.UserID
		r.ProjectID = ev.ProjectID
		r.BucketDay = day
		r.ServerID = serverID
		r.ToolName = toolName
		r.ConnectorID = tcConnID
		r.CallCount++
		if IsToolCallFailure(tc) {
			r.FailureCount++
			errMsg := truncateUsageError(tc.Error)
			if errMsg == "" {
				errMsg = truncateUsageError(tc.Status)
			}
			if errMsg != "" {
				r.LastError = errMsg
			}
		} else {
			r.SuccessCount++
		}
		if tc.DurationMS > 0 {
			r.TotalDurationMS += tc.DurationMS
		}
		r.UpdatedAt = now
		ls.data.UsageToolRollups[tk] = r
	}

	return ls.saveLocked()
}

func (ls *LocalStore) GetUsageStats(_ context.Context, q UsageStatsQuery) (UsageStatsReport, error) {
	q.UserID = strings.TrimSpace(q.UserID)
	q.ProjectID = strings.TrimSpace(q.ProjectID)
	if q.UserID == "" {
		return UsageStatsReport{}, ErrInvalidInput
	}
	ls.mu.RLock()
	defer ls.mu.RUnlock()

	var modelRollups []UsageModelRollup
	for _, r := range ls.data.UsageModelRollups {
		if r.UserID != q.UserID {
			continue
		}
		if q.ProjectID != "" && r.ProjectID != q.ProjectID {
			continue
		}
		if q.FromDay != "" && r.BucketDay < q.FromDay {
			continue
		}
		if q.ToDay != "" && r.BucketDay > q.ToDay {
			continue
		}
		modelRollups = append(modelRollups, r)
	}

	var toolRollups []UsageToolRollup
	for _, r := range ls.data.UsageToolRollups {
		if r.UserID != q.UserID {
			continue
		}
		if q.ProjectID != "" && r.ProjectID != q.ProjectID {
			continue
		}
		if q.FromDay != "" && r.BucketDay < q.FromDay {
			continue
		}
		if q.ToDay != "" && r.BucketDay > q.ToDay {
			continue
		}
		toolRollups = append(toolRollups, r)
	}

	return BuildUsageStatsReport(q, modelRollups, toolRollups), nil
}

func (ls *LocalStore) ClearUsageStats(_ context.Context, userID, projectID string) error {
	userID = strings.TrimSpace(userID)
	projectID = strings.TrimSpace(projectID)
	if userID == "" {
		return ErrInvalidInput
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	for k, r := range ls.data.UsageModelRollups {
		if r.UserID == userID && (projectID == "" || r.ProjectID == projectID) {
			delete(ls.data.UsageModelRollups, k)
		}
	}
	for k, r := range ls.data.UsageToolRollups {
		if r.UserID == userID && (projectID == "" || r.ProjectID == projectID) {
			delete(ls.data.UsageToolRollups, k)
		}
	}
	return ls.saveLocked()
}

package chat

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

const (
	MaxFollowUpQueuePerChat = 20
	MaxFollowUpItemBytes    = 32 << 10  // 32 KiB
	MaxFollowUpTotalBytes   = 256 << 10 // 256 KiB
	MaxFollowUpAttachments  = 10
)

var (
	ErrQueueLimitExceeded = errors.New("follow-up queue limit exceeded")
	ErrQueueItemNotFound  = errors.New("queued follow-up not found")
)

type FollowUpItem struct {
	ID                  string                    `json:"id"`
	ConversationID      string                    `json:"conversation_id"`
	ProjectID           string                    `json:"project_id"`
	OwnerUserID         string                    `json:"owner_user_id"`
	TurnID              string                    `json:"turn_id"`
	Content             string                    `json:"content"`
	Attachments         []datastore.AttachmentRef `json:"attachments,omitempty"`
	ConnectorID         string                    `json:"connector_id,omitempty"`
	Model               string                    `json:"model,omitempty"`
	FollowChatSelection bool                      `json:"follow_chat_selection"`
	Position            int                       `json:"position"`
	Status              string                    `json:"status"` // waiting | sending | paused | failed | dispatched | cancelled
	PauseReason         string                    `json:"pause_reason,omitempty"`
	CreatedAt           time.Time                 `json:"created_at"`
	UpdatedAt           time.Time                 `json:"updated_at"`
}

// ReplayEvent stores one SSE event emitted by an active background turn so returning
// tabs or reloaded browsers can reattach without duplicating persisted messages.
type ReplayEvent struct {
	Seq     int    `json:"seq"`
	Event   string `json:"event"`
	Payload []byte `json:"payload"`
}

type ActiveTurnStream struct {
	mu          sync.Mutex
	TurnID      string
	ConvID      string
	ProjectID   string
	UserID      string
	Running     bool
	NextSeq     int
	Events      []ReplayEvent
	Subscribers map[chan ReplayEvent]struct{}
	Cancel      context.CancelFunc
}

func (a *ActiveTurnStream) Publish(event string, payload any) {
	b, _ := json.Marshal(payload)
	a.mu.Lock()
	a.NextSeq++
	ev := ReplayEvent{Seq: a.NextSeq, Event: event, Payload: b}
	a.Events = append(a.Events, ev)
	for ch := range a.Subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
	a.mu.Unlock()
}

// ReplaceProvisionalText removes previously buffered provisional text_delta
// events so reconnecting clients receive only the authoritative replacement.
func (a *ActiveTurnStream) ReplaceProvisionalText(_ string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	filtered := make([]ReplayEvent, 0, len(a.Events))
	for _, ev := range a.Events {
		if ev.Event == "text_delta" {
			continue
		}
		filtered = append(filtered, ev)
	}
	a.Events = filtered
}

func (a *ActiveTurnStream) Finish() {
	a.mu.Lock()
	a.Running = false
	for ch := range a.Subscribers {
		close(ch)
		delete(a.Subscribers, ch)
	}
	a.mu.Unlock()
}

func (a *ActiveTurnStream) Subscribe() ([]ReplayEvent, chan ReplayEvent, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	snapshot := append([]ReplayEvent(nil), a.Events...)
	if !a.Running {
		return snapshot, nil, false
	}
	ch := make(chan ReplayEvent, 64)
	if a.Subscribers == nil {
		a.Subscribers = make(map[chan ReplayEvent]struct{})
	}
	a.Subscribers[ch] = struct{}{}
	return snapshot, ch, true
}

func (a *ActiveTurnStream) Unsubscribe(ch chan ReplayEvent) {
	if ch == nil {
		return
	}
	a.mu.Lock()
	delete(a.Subscribers, ch)
	a.mu.Unlock()
}

// FollowUpQueueStore persists ordered follow-up items in MySQL for hosted conversations
// with per-chat single-active-turn claim and bounded size/count enforcement.
type FollowUpQueueStore struct {
	DB *sql.DB
}

func (q FollowUpQueueStore) EnsureSchema(ctx context.Context) error {
	if q.DB == nil {
		return nil
	}
	_, err := q.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_chat_followup_queue (
		id VARCHAR(64) PRIMARY KEY,
		conversation_id VARCHAR(64) NOT NULL,
		project_id VARCHAR(64) NOT NULL,
		owner_user_id VARCHAR(64) NOT NULL,
		turn_id VARCHAR(64) NOT NULL,
		content MEDIUMTEXT NOT NULL,
		attachments_json TEXT NOT NULL,
		connector_id VARCHAR(64) NOT NULL DEFAULT '',
		model VARCHAR(255) NOT NULL DEFAULT '',
		follow_chat_selection TINYINT(1) NOT NULL DEFAULT 0,
		position INT NOT NULL,
		status VARCHAR(24) NOT NULL,
		pause_reason VARCHAR(255) NOT NULL DEFAULT '',
		created_at DATETIME(6) NOT NULL,
		updated_at DATETIME(6) NOT NULL,
		UNIQUE INDEX idx_fu_turn (turn_id),
		INDEX idx_fu_conv (conversation_id, status, position)
	)`)
	if err != nil {
		return err
	}
	_, err = q.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_chat_active_turns (
		conversation_id VARCHAR(64) PRIMARY KEY,
		turn_id VARCHAR(64) NOT NULL,
		owner_user_id VARCHAR(64) NOT NULL,
		owner_peer_url VARCHAR(512) NOT NULL,
		approval_call_id VARCHAR(128) NOT NULL DEFAULT '',
		expires_at DATETIME(6) NOT NULL,
		UNIQUE INDEX idx_chat_active_turn (turn_id),
		INDEX idx_chat_active_approval (approval_call_id)
	)`)
	return err
}

func (q FollowUpQueueStore) List(ctx context.Context, convID, ownerUserID string) ([]FollowUpItem, error) {
	rows, err := q.DB.QueryContext(ctx,
		`SELECT id, conversation_id, project_id, owner_user_id, turn_id, content, attachments_json,
		        connector_id, model, follow_chat_selection, position, status, pause_reason, created_at, updated_at
		 FROM lma_chat_followup_queue
		 WHERE conversation_id=? AND owner_user_id=? AND status IN ('waiting','sending','paused','failed')
		 ORDER BY position ASC, created_at ASC`,
		convID, ownerUserID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FollowUpItem{}
	for rows.Next() {
		var it FollowUpItem
		var attStr string
		if err := rows.Scan(
			&it.ID, &it.ConversationID, &it.ProjectID, &it.OwnerUserID, &it.TurnID, &it.Content, &attStr,
			&it.ConnectorID, &it.Model, &it.FollowChatSelection, &it.Position, &it.Status, &it.PauseReason, &it.CreatedAt, &it.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(attStr), &it.Attachments)
		out = append(out, it)
	}
	return out, rows.Err()
}

func (q FollowUpQueueStore) Enqueue(ctx context.Context, it FollowUpItem) (FollowUpItem, error) {
	if len(it.Content) == 0 || len(it.Content) > MaxFollowUpItemBytes {
		return FollowUpItem{}, fmt.Errorf("%w: content must be 1..%d bytes", ErrQueueLimitExceeded, MaxFollowUpItemBytes)
	}
	if len(it.Attachments) > MaxFollowUpAttachments {
		return FollowUpItem{}, fmt.Errorf("%w: too many attachments (max %d)", ErrQueueLimitExceeded, MaxFollowUpAttachments)
	}
	existing, err := q.List(ctx, it.ConversationID, it.OwnerUserID)
	if err != nil {
		return FollowUpItem{}, err
	}
	if len(existing) >= MaxFollowUpQueuePerChat {
		return FollowUpItem{}, fmt.Errorf("%w: queue full (max %d items)", ErrQueueLimitExceeded, MaxFollowUpQueuePerChat)
	}
	totalBytes := len(it.Content)
	maxPos := 0
	paused := false
	for _, ex := range existing {
		totalBytes += len(ex.Content)
		paused = paused || ex.Status == "paused"
		if ex.Position > maxPos {
			maxPos = ex.Position
		}
	}
	if totalBytes > MaxFollowUpTotalBytes {
		return FollowUpItem{}, fmt.Errorf("%w: total pending queue bytes exceed %d", ErrQueueLimitExceeded, MaxFollowUpTotalBytes)
	}

	if it.ID == "" {
		it.ID = uuid.NewString()
	}
	if it.TurnID == "" {
		it.TurnID = uuid.NewString()
	}
	it.Position = maxPos + 1
	it.Status = "waiting"
	if paused {
		it.Status = "paused"
	}
	now := time.Now().UTC()
	it.CreatedAt = now
	it.UpdatedAt = now
	attJSON, _ := json.Marshal(it.Attachments)
	_, err = q.DB.ExecContext(ctx,
		`INSERT INTO lma_chat_followup_queue
		 (id, conversation_id, project_id, owner_user_id, turn_id, content, attachments_json,
		  connector_id, model, follow_chat_selection, position, status, pause_reason, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		it.ID, it.ConversationID, it.ProjectID, it.OwnerUserID, it.TurnID, it.Content, string(attJSON),
		it.ConnectorID, it.Model, it.FollowChatSelection, it.Position, it.Status, it.PauseReason, it.CreatedAt, it.UpdatedAt,
	)
	if err != nil {
		return FollowUpItem{}, err
	}
	return it, nil
}

// ClaimNext atomically claims the earliest 'waiting' item for a conversation only if
// no other item for that conversation is currently 'sending' (single-active-turn claim).
func (q FollowUpQueueStore) ClaimNext(ctx context.Context, convID, ownerUserID string) (*FollowUpItem, error) {
	tx, err := q.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var sendingCount int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM lma_chat_followup_queue WHERE conversation_id=? AND status='sending' FOR UPDATE`, convID,
	).Scan(&sendingCount); err != nil {
		return nil, err
	}
	if sendingCount > 0 {
		_ = tx.Commit()
		return nil, nil
	}

	var it FollowUpItem
	var attStr string
	err = tx.QueryRowContext(ctx,
		`SELECT id, conversation_id, project_id, owner_user_id, turn_id, content, attachments_json,
		        connector_id, model, follow_chat_selection, position, status, pause_reason, created_at, updated_at
		 FROM lma_chat_followup_queue
		 WHERE conversation_id=? AND owner_user_id=? AND status='waiting'
		 ORDER BY position ASC, created_at ASC
		 LIMIT 1 FOR UPDATE`,
		convID, ownerUserID,
	).Scan(
		&it.ID, &it.ConversationID, &it.ProjectID, &it.OwnerUserID, &it.TurnID, &it.Content, &attStr,
		&it.ConnectorID, &it.Model, &it.FollowChatSelection, &it.Position, &it.Status, &it.PauseReason, &it.CreatedAt, &it.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Commit()
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(attStr), &it.Attachments)
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `UPDATE lma_chat_followup_queue SET status='sending', updated_at=? WHERE id=?`, now, it.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	it.Status = "sending"
	it.UpdatedAt = now
	return &it, nil
}

func (q FollowUpQueueStore) MarkStatus(ctx context.Context, itemID, ownerUserID, status, reason string) error {
	_, err := q.DB.ExecContext(ctx,
		`UPDATE lma_chat_followup_queue SET status=?, pause_reason=?, updated_at=? WHERE id=? AND owner_user_id=?`,
		status, reason, time.Now().UTC(), itemID, ownerUserID,
	)
	return err
}

func (q FollowUpQueueStore) PauseAll(ctx context.Context, convID, ownerUserID, reason string) error {
	_, err := q.DB.ExecContext(ctx,
		`UPDATE lma_chat_followup_queue SET status='paused', pause_reason=?, updated_at=?
		 WHERE conversation_id=? AND owner_user_id=? AND status='waiting'`,
		reason, time.Now().UTC(), convID, ownerUserID,
	)
	return err
}

func (q FollowUpQueueStore) ResumeAll(ctx context.Context, convID, ownerUserID string) error {
	_, err := q.DB.ExecContext(ctx,
		`UPDATE lma_chat_followup_queue SET status='waiting', pause_reason='', updated_at=?
		 WHERE conversation_id=? AND owner_user_id=? AND status IN ('paused','failed')`,
		time.Now().UTC(), convID, ownerUserID,
	)
	return err
}

func (q FollowUpQueueStore) UpdateItem(ctx context.Context, convID, itemID, ownerUserID, content string, position *int) (FollowUpItem, error) {
	items, err := q.List(ctx, convID, ownerUserID)
	if err != nil {
		return FollowUpItem{}, err
	}
	var target *FollowUpItem
	for i := range items {
		if items[i].ID == itemID {
			target = &items[i]
			break
		}
	}
	if target == nil || (target.Status != "waiting" && target.Status != "paused" && target.Status != "failed") {
		return FollowUpItem{}, ErrQueueItemNotFound
	}
	if strings.TrimSpace(content) != "" {
		if len(content) > MaxFollowUpItemBytes {
			return FollowUpItem{}, ErrQueueLimitExceeded
		}
		target.Content = content
	}
	if position != nil && *position >= 1 {
		target.Position = *position
	}
	target.UpdatedAt = time.Now().UTC()
	_, err = q.DB.ExecContext(ctx,
		`UPDATE lma_chat_followup_queue SET content=?, position=?, updated_at=? WHERE id=? AND owner_user_id=?`,
		target.Content, target.Position, target.UpdatedAt, target.ID, ownerUserID,
	)
	return *target, err
}

func (q FollowUpQueueStore) DeleteItem(ctx context.Context, convID, itemID, ownerUserID string) error {
	res, err := q.DB.ExecContext(ctx,
		`DELETE FROM lma_chat_followup_queue WHERE id=? AND conversation_id=? AND owner_user_id=? AND status IN ('waiting','paused','failed')`,
		itemID, convID, ownerUserID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrQueueItemNotFound
	}
	return nil
}

func (q FollowUpQueueStore) ClearAll(ctx context.Context, convID, ownerUserID string) error {
	_, err := q.DB.ExecContext(ctx,
		`DELETE FROM lma_chat_followup_queue WHERE conversation_id=? AND owner_user_id=? AND status IN ('waiting','paused','failed')`,
		convID, ownerUserID,
	)
	return err
}

// HTTP handlers on chat.Service for the per-chat follow-up queue and live turn reattach.
func (s *Service) HandleListFollowUpQueue(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	convID := pathVar(r, "conversationId")
	items, err := s.FollowUps.List(r.Context(), convID, userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "queue_error", err.Error())
		return
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Position != items[j].Position {
			return items[i].Position < items[j].Position
		}
		return items[i].CreatedAt.Before(items[j].CreatedAt)
	})
	paused := false
	for _, item := range items {
		paused = paused || item.Status == "paused" || item.Status == "failed"
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "paused": paused})
}

func (s *Service) HandleEnqueueFollowUp(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	convID := pathVar(r, "conversationId")
	var req struct {
		ProjectID           string                    `json:"project_id"`
		Content             string                    `json:"content"`
		Attachments         []datastore.AttachmentRef `json:"attachments"`
		ConnectorID         string                    `json:"connector_id"`
		Model               string                    `json:"model"`
		FollowChatSelection bool                      `json:"follow_chat_selection"`
		TurnID              string                    `json:"turn_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON")
		return
	}
	projID, _, err := s.resolveProjectID(r.Context(), userID, req.ProjectID)
	if err != nil {
		writeErrForStore(w, err)
		return
	}
	// Never persist follow-ups to hosted MySQL if the project's local data store is offline!
	if _, _, _, bErr := s.DataStore.ResolveBackend(r.Context(), userID, projID); errors.Is(bErr, datastore.ErrConnectorOffline) {
		writeErr(w, http.StatusServiceUnavailable, "local_storage_offline", "local data store is offline; follow-up queue is unavailable")
		return
	}
	item, err := s.FollowUps.Enqueue(r.Context(), FollowUpItem{
		ConversationID:      convID,
		ProjectID:           projID,
		OwnerUserID:         userID,
		TurnID:              req.TurnID,
		Content:             req.Content,
		Attachments:         req.Attachments,
		ConnectorID:         req.ConnectorID,
		Model:               req.Model,
		FollowChatSelection: req.FollowChatSelection,
	})
	if errors.Is(err, ErrQueueLimitExceeded) {
		writeErr(w, http.StatusBadRequest, "queue_limit_exceeded", err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "queue_error", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, item)
	s.startFollowUpsIfConversationStarted(r.Context(), convID, userID, projID)
}

func (s *Service) HandleUpdateFollowUp(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	convID := pathVar(r, "conversationId")
	itemID := pathVar(r, "itemId")
	var req struct {
		Content  string `json:"content"`
		Position *int   `json:"position"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON")
		return
	}
	updated, err := s.FollowUps.UpdateItem(r.Context(), convID, itemID, userID, req.Content, req.Position)
	if errors.Is(err, ErrQueueItemNotFound) {
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Service) HandleDeleteFollowUp(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	convID := pathVar(r, "conversationId")
	itemID := pathVar(r, "itemId")
	if itemID == "" {
		_ = s.FollowUps.ClearAll(r.Context(), convID, userID)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := s.FollowUps.DeleteItem(r.Context(), convID, itemID, userID); err != nil {
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) HandlePauseFollowUpQueue(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	convID := pathVar(r, "conversationId")
	_ = s.FollowUps.PauseAll(r.Context(), convID, userID, "paused by user")
	writeJSON(w, http.StatusOK, map[string]string{"status": "paused"})
}

func (s *Service) HandleResumeFollowUpQueue(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	convID := pathVar(r, "conversationId")
	if err := s.FollowUps.ResumeAll(r.Context(), convID, userID); err != nil {
		writeErr(w, http.StatusInternalServerError, "queue_error", err.Error())
		return
	}
	if items, err := s.FollowUps.List(r.Context(), convID, userID); err == nil && len(items) > 0 {
		s.startFollowUpsIfConversationStarted(r.Context(), convID, userID, items[0].ProjectID)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "waiting"})
}

func (s *Service) startFollowUpsIfConversationStarted(ctx context.Context, convID, userID, projectID string) {
	// API callers may enqueue before the first turn. The first completed turn
	// starts that queue, while an idle conversation can start immediately.
	backend, _, _, err := s.DataStore.ResolveBackend(ctx, userID, projectID)
	if err != nil || backend == nil {
		return
	}
	messages, err := backend.ListMessages(ctx, projectID, convID)
	if err == nil && len(messages) > 0 && messages[len(messages)-1].Role == "assistant" {
		go s.dispatchFollowUps(convID, userID)
	}
}

// dispatchFollowUps runs after a persisted turn ends or a paused queue resumes.
// The database claim prevents two server instances from sending the same item.
func (s *Service) dispatchFollowUps(convID, userID string) {
	if s.FollowUps.DB == nil || convID == "" {
		return
	}
	claimRetries := 0
	for {
		s.mu.Lock()
		stream := s.activeStreams[convID]
		s.mu.Unlock()
		active := false
		if stream != nil {
			stream.mu.Lock()
			active = stream.Running
			stream.mu.Unlock()
		}
		if active {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		item, err := s.FollowUps.ClaimNext(ctx, convID, userID)
		cancel()
		if err != nil {
			var dbErr *mysql.MySQLError
			if errors.As(err, &dbErr) && (dbErr.Number == 1213 || dbErr.Number == 1205) && claimRetries < 3 {
				claimRetries++
				time.Sleep(50 * time.Millisecond)
				continue
			}
			return
		}
		if item == nil {
			return
		}
		claimRetries = 0
		body, _ := json.Marshal(map[string]any{
			"project_id": item.ProjectID, "conversation_id": item.ConversationID,
			"turn_id": item.TurnID, "content": item.Content, "attachments": item.Attachments,
			"connector_id": item.ConnectorID, "model": item.Model,
		})
		runCtx, stop := context.WithTimeout(context.Background(), 16*time.Minute)
		req, err := http.NewRequestWithContext(runCtx, http.MethodPost, "/v1/chat/stream", bytes.NewReader(body))
		if err != nil {
			stop()
			_ = s.FollowUps.MarkStatus(context.Background(), item.ID, userID, "failed", err.Error())
			return
		}
		writer := &queuedTurnWriter{}
		s.handleStreamTurn(writer, req, userID, true)
		stop()
		status := "dispatched"
		reason := ""
		if writer.status >= http.StatusBadRequest || !writer.completed {
			status = "failed"
			reason = "queued turn did not complete"
		}
		ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
		err = s.FollowUps.MarkStatus(ctx, item.ID, userID, status, reason)
		if status == "failed" && err == nil {
			err = s.FollowUps.PauseAll(ctx, convID, userID, reason)
		}
		cancel()
		if err != nil || status == "failed" {
			return
		}
	}
}

// queuedTurnWriter observes completion without retaining streamed model output.
type queuedTurnWriter struct {
	header    http.Header
	status    int
	completed bool
}

func (w *queuedTurnWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *queuedTurnWriter) WriteHeader(status int) { w.status = status }
func (w *queuedTurnWriter) Flush()                 {}
func (w *queuedTurnWriter) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte("event: final\n")) {
		var payload struct {
			Interrupted bool `json:"interrupted"`
			Persisted   bool `json:"persisted"`
		}
		if i := bytes.Index(p, []byte("data: ")); i >= 0 {
			if err := json.Unmarshal(bytes.TrimSpace(p[i+len("data: "):]), &payload); err == nil {
				w.completed = !payload.Interrupted && payload.Persisted
			}
		}
	}
	return len(p), nil
}

// HandleActiveTurnStatus serves GET /v1/chat/conversations/{conversationId}/active
// and supports ?stream=1 SSE reattach/replay for background turns.
func (s *Service) HandleActiveTurnStatus(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	convID := pathVar(r, "conversationId")
	s.mu.Lock()
	var stream *ActiveTurnStream
	if s.activeStreams != nil {
		if st := s.activeStreams[convID]; st != nil {
			if st.UserID == userID {
				stream = st
			} else if st.ProjectID != "" {
				// Allow shared-project members to watch live turns in shared projects only.
				if _, err := s.Workspaces.CheckProjectAccess(r.Context(), userID, st.ProjectID); err == nil {
					if proj, perr := s.Workspaces.GetProject(r.Context(), st.ProjectID); perr == nil {
						if ws, werr := s.Workspaces.GetWorkspace(r.Context(), proj.WorkspaceID); werr == nil && ws.Kind == "shared" {
							stream = st
						}
					}
				}
			}
		}
	}
	s.mu.Unlock()
	localRunning := false
	if stream != nil {
		stream.mu.Lock()
		localRunning = stream.Running
		stream.mu.Unlock()
	}
	if !localRunning && s.forwardActiveTurnRequest(w, r,
		s.lookupActiveTurnPeer(r.Context(), "conversation_id", convID)) {
		return
	}

	pending, _ := s.FollowUps.List(r.Context(), convID, userID)

	if r.URL.Query().Get("stream") != "1" {
		running := localRunning
		turnID := ""
		if stream != nil {
			turnID = stream.TurnID
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"conversation_id": convID,
			"running":         running,
			"turn_id":         turnID,
			"pending_count":   len(pending),
		})
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming_unsupported", "streaming not supported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	if stream == nil {
		_, _ = fmt.Fprintf(w, "event: idle\ndata: {\"conversation_id\":%q}\n\n", convID)
		flusher.Flush()
		return
	}
	snapshot, ch, alive := stream.Subscribe()
	defer stream.Unsubscribe(ch)
	writeReplay := func(ev ReplayEvent) {
		// Approval arguments and decisions belong to the turn owner, even when
		// another member may watch the shared conversation's live reply.
		if ev.Event == "tool_approval_required" && userID != stream.UserID {
			return
		}
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Event, ev.Payload)
		flusher.Flush()
	}
	for _, ev := range snapshot {
		writeReplay(ev)
	}
	if !alive || ch == nil {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, more := <-ch:
			if !more {
				return
			}
			writeReplay(ev)
		}
	}
}

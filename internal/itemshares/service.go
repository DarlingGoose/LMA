package itemshares

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/credentials/user"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/workspace"
	"github.com/gorilla/mux"
)

type UserLookup interface {
	GetUserByID(ctx context.Context, id string) (*user.User, error)
	GetUserByUsername(ctx context.Context, username string) (*user.User, error)
}

type AuditFunc func(ctx context.Context, actorUserID, operation, targetID, decision string, statusCode int)

type Service struct {
	Store       Store
	DataStore   datastore.Service
	Workspaces  workspace.Store
	Users       UserLookup
	SessionUser func(r *http.Request) (*session.UserSessionData, error)
	OnAudit     AuditFunc
}

func (s Service) requireBrowserUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return "", false
	}
	u, err := s.SessionUser(r)
	if err != nil || u == nil || !u.SignedIn || u.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return "", false
	}
	return u.UserID, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s Service) audit(ctx context.Context, actorID, op, target, decision string, code int) {
	if s.OnAudit != nil {
		s.OnAudit(ctx, actorID, op, target, decision, code)
	}
}

func (s Service) enrich(ctx context.Context, list []ItemShare) []ItemShare {
	for i := range list {
		if s.Users != nil {
			if u, err := s.Users.GetUserByID(ctx, list[i].OwnerUserID); err == nil && u != nil {
				list[i].OwnerUsername = u.Username
			}
			if u, err := s.Users.GetUserByID(ctx, list[i].RecipientUserID); err == nil && u != nil {
				list[i].RecipientUsername = u.Username
			}
		}
		_, mode, _, err := s.DataStore.ResolveBackend(ctx, list[i].OwnerUserID, list[i].ProjectID)
		list[i].StorageMode = string(mode)
		list[i].StorageOnline = err == nil
	}
	return list
}

// HandleCreate serves POST /v1/item-shares.
func (s Service) HandleCreate(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req struct {
		RecipientUsername string     `json:"recipient_username"`
		RecipientUserID   string     `json:"recipient_user_id"`
		ProjectID         string     `json:"project_id"`
		ItemKind          string     `json:"item_kind"`
		ItemIDs           []string   `json:"item_ids"`
		ShareMode         string     `json:"share_mode"`
		CanViewChat       bool       `json:"can_view_chat"`
		CanViewMemory     bool       `json:"can_view_memory"`
		CanRecallMemory   bool       `json:"can_recall_memory"`
		AccessStartAt     *time.Time `json:"access_start_at"`
		AccessEndAt       *time.Time `json:"access_end_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}

	projID := strings.TrimSpace(req.ProjectID)
	if projID == "" {
		_, defProj, err := s.Workspaces.EnsurePersonalWorkspace(r.Context(), ownerID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		projID = defProj.ID
	} else {
		// Verify owner has access to the source project (prevents recipient resharing).
		if _, err := s.Workspaces.ListProjectMembers(r.Context(), projID, ownerID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: you do not have access to this project"})
			return
		}
	}

	recipientID := strings.TrimSpace(req.RecipientUserID)
	if recipientID == "" && strings.TrimSpace(req.RecipientUsername) != "" && s.Users != nil {
		cleanName := strings.TrimPrefix(strings.TrimSpace(req.RecipientUsername), "@")
		u, err := s.Users.GetUserByUsername(r.Context(), cleanName)
		if err != nil || u == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "recipient account not found"})
			return
		}
		recipientID = u.ID
	}

	created, err := s.Store.Create(r.Context(), ItemShare{
		OwnerUserID:     ownerID,
		RecipientUserID: recipientID,
		ProjectID:       projID,
		ItemKind:        req.ItemKind,
		ItemIDs:         req.ItemIDs,
		ShareMode:       req.ShareMode,
		CanViewChat:     req.CanViewChat,
		CanViewMemory:   req.CanViewMemory,
		CanRecallMemory: req.CanRecallMemory,
		AccessStartAt:   req.AccessStartAt,
		AccessEndAt:     req.AccessEndAt,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), ownerID, "item_share.create", created.ID, "allow", http.StatusCreated)
	out := s.enrich(r.Context(), []ItemShare{created})
	writeJSON(w, http.StatusCreated, out[0])
}

// HandleList serves GET /v1/item-shares.
func (s Service) HandleList(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	outgoing, err := s.Store.ListByOwner(r.Context(), userID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	incoming, err := s.Store.ListByRecipient(r.Context(), userID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if outgoing == nil {
		outgoing = []ItemShare{}
	}
	if incoming == nil {
		incoming = []ItemShare{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"outgoing": s.enrich(r.Context(), outgoing),
		"incoming": s.enrich(r.Context(), incoming),
	})
}

// HandleRespond serves POST /v1/item-shares/{shareId}/respond.
func (s Service) HandleRespond(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	shareID := mux.Vars(r)["shareId"]
	var body struct {
		Decision string `json:"decision"` // accept | decline
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	accept := strings.EqualFold(strings.TrimSpace(body.Decision), "accept")
	updated, err := s.Store.Respond(r.Context(), shareID, userID, accept)
	if err != nil {
		if errors.Is(err, ErrForbidden) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), userID, "item_share.respond."+body.Decision, shareID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, updated)
}

// HandleRevoke serves DELETE /v1/item-shares/{shareId}.
func (s Service) HandleRevoke(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	shareID := mux.Vars(r)["shareId"]
	revoked, err := s.Store.Revoke(r.Context(), shareID, userID)
	if err != nil {
		if errors.Is(err, ErrForbidden) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), userID, "item_share.revoke", shareID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, revoked)
}

// HandleReadSharedConversation serves GET /v1/item-shares/{shareId}/conversations/{conversationId}.
// Routes to hosted MySQL or the owner's live local data connector without copying local content to hosted DB.
func (s Service) HandleReadSharedConversation(w http.ResponseWriter, r *http.Request) {
	recipientID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	shareID := mux.Vars(r)["shareId"]
	convID := mux.Vars(r)["conversationId"]

	rec, err := s.Store.Get(r.Context(), shareID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "share not found"})
		return
	}
	if rec.RecipientUserID != recipientID {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if active, reason := rec.IsActiveAt(time.Now().UTC()); !active {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": reason})
		return
	}
	if !rec.CanViewChat || rec.ItemKind != KindConversation || !rec.ContainsItem(convID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "conversation is not included in this share"})
		return
	}

	backend, mode, _, bErr := s.DataStore.ResolveBackend(r.Context(), rec.OwnerUserID, rec.ProjectID)
	if errors.Is(bErr, datastore.ErrConnectorOffline) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error":        "owner local data store is offline; no cached copy is kept on the server",
			"storage_mode": string(mode),
		})
		return
	}
	if bErr != nil || backend == nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "owner data store unavailable"})
		return
	}

	conv, err := backend.GetConversation(r.Context(), rec.ProjectID, convID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "shared conversation no longer exists"})
		return
	}
	msgs, err := backend.ListMessages(r.Context(), rec.ProjectID, convID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	ownerName := rec.OwnerUserID
	if s.Users != nil {
		if u, uerr := s.Users.GetUserByID(r.Context(), rec.OwnerUserID); uerr == nil && u != nil {
			ownerName = u.Username
		}
	}
	s.audit(r.Context(), recipientID, "item_share.read_chat", shareID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{
		"share_id":       rec.ID,
		"share_mode":     rec.ShareMode,
		"storage_mode":   string(mode),
		"owner_username": ownerName,
		"read_only":      true,
		"conversation":   conv,
		"messages":       msgs,
	})
}

type SharedMemoryHit struct {
	ShareID                  string `json:"share_id"`
	OwnerUsername            string `json:"owner_username"`
	MemoryID                 string `json:"memory_id"`
	Content                  string `json:"content"`
	StorageMode              string `json:"storage_mode"`
	SourceConversationShared bool   `json:"source_conversation_shared"`
}

// HandleRecallSharedMemories serves GET /v1/item-shares/memories/recall?q=...
// Returns ONLY explicitly granted recall-enabled memories with owner attribution;
// never exposes unrelated memories, the owner's search index, or unshared source chats.
func (s Service) HandleRecallSharedMemories(w http.ResponseWriter, r *http.Request) {
	recipientID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	incoming, err := s.Store.ListByRecipient(r.Context(), recipientID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	now := time.Now().UTC()
	// Track which conversation IDs are separately shared with this recipient so we
	// never leak unshared source conversation references.
	sharedConvIDs := make(map[string]bool)
	for _, rec := range incoming {
		if active, _ := rec.IsActiveAt(now); active && rec.CanViewChat && rec.ItemKind == KindConversation {
			for _, id := range rec.ItemIDs {
				sharedConvIDs[id] = true
			}
		}
	}

	hits := []SharedMemoryHit{}
	for _, rec := range incoming {
		if active, _ := rec.IsActiveAt(now); !active || !rec.CanRecallMemory {
			continue
		}
		if rec.ItemKind != KindMemory && rec.ItemKind != KindMemoryCollection {
			continue
		}
		backend, mode, _, bErr := s.DataStore.ResolveBackend(r.Context(), rec.OwnerUserID, rec.ProjectID)
		if bErr != nil || backend == nil {
			continue
		}
		mems, mErr := backend.ListMemories(r.Context(), rec.ProjectID, "confirmed")
		if mErr != nil {
			continue
		}
		ownerName := rec.OwnerUserID
		if s.Users != nil {
			if u, uerr := s.Users.GetUserByID(r.Context(), rec.OwnerUserID); uerr == nil && u != nil {
				ownerName = u.Username
			}
		}
		for _, m := range mems {
			if !rec.ContainsItem(m.ID) {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(m.Content), q) {
				continue
			}
			hits = append(hits, SharedMemoryHit{
				ShareID:                  rec.ID,
				OwnerUsername:            ownerName,
				MemoryID:                 m.ID,
				Content:                  m.Content,
				StorageMode:              string(mode),
				SourceConversationShared: m.SourceConversationID != "" && sharedConvIDs[m.SourceConversationID],
			})
		}
	}
	_ = authz.ChatRead
	writeJSON(w, http.StatusOK, map[string]any{"hits": hits})
}

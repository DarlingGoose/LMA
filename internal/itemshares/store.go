package itemshares

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound     = errors.New("item share not found")
	ErrForbidden    = errors.New("forbidden")
	ErrInvalidShare = errors.New("invalid item share")
)

const (
	KindConversation     = "conversation"
	KindMemory           = "memory"
	KindMemoryCollection = "memory_collection"

	ModeLive     = "live"
	ModeSnapshot = "snapshot"

	StatusPending  = "pending"
	StatusActive   = "active"
	StatusDeclined = "declined"
	StatusRevoked  = "revoked"
)

type ItemShare struct {
	ID                string     `json:"id"`
	OwnerUserID       string     `json:"owner_user_id"`
	OwnerUsername     string     `json:"owner_username,omitempty"`
	RecipientUserID   string     `json:"recipient_user_id"`
	RecipientUsername string     `json:"recipient_username,omitempty"`
	ProjectID         string     `json:"project_id"`
	ItemKind          string     `json:"item_kind"`  // conversation | memory | memory_collection
	ItemIDs           []string   `json:"item_ids"`   // exact opaque IDs only
	ShareMode         string     `json:"share_mode"` // live | snapshot
	CanViewChat       bool       `json:"can_view_chat"`
	CanViewMemory     bool       `json:"can_view_memory"`
	CanRecallMemory   bool       `json:"can_recall_memory"`
	AllowReshare      bool       `json:"allow_reshare"`
	AllowAppUse       bool       `json:"allow_app_use"`
	Status            string     `json:"status"`
	StorageMode       string     `json:"storage_mode,omitempty"`
	StorageOnline     bool       `json:"storage_online,omitempty"`
	AccessStartAt     *time.Time `json:"access_start_at,omitempty"`
	AccessEndAt       *time.Time `json:"access_end_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	AcceptedAt        *time.Time `json:"accepted_at,omitempty"`
	RevokedAt         *time.Time `json:"revoked_at,omitempty"`
}

func (s ItemShare) ContainsItem(itemID string) bool {
	for _, id := range s.ItemIDs {
		if id == itemID {
			return true
		}
	}
	return false
}

func (s ItemShare) IsActiveAt(now time.Time) (bool, string) {
	if s.Status != StatusActive || s.RevokedAt != nil {
		return false, "item share is not active"
	}
	if s.AccessStartAt != nil && now.Before(*s.AccessStartAt) {
		return false, "item share has not started yet"
	}
	if s.AccessEndAt != nil && !now.Before(*s.AccessEndAt) {
		return false, "item share has expired"
	}
	return true, ""
}

type Store struct {
	DB *sql.DB
}

func (s Store) EnsureSchema(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_item_shares (
		id VARCHAR(64) PRIMARY KEY,
		owner_user_id VARCHAR(64) NOT NULL,
		recipient_user_id VARCHAR(64) NOT NULL,
		project_id VARCHAR(64) NOT NULL,
		item_kind VARCHAR(32) NOT NULL,
		item_ids_json TEXT NOT NULL,
		share_mode VARCHAR(24) NOT NULL DEFAULT 'live',
		can_view_chat TINYINT(1) NOT NULL DEFAULT 0,
		can_view_memory TINYINT(1) NOT NULL DEFAULT 0,
		can_recall_memory TINYINT(1) NOT NULL DEFAULT 0,
		allow_reshare TINYINT(1) NOT NULL DEFAULT 0,
		allow_app_use TINYINT(1) NOT NULL DEFAULT 0,
		status VARCHAR(24) NOT NULL DEFAULT 'pending',
		access_start_at DATETIME(6) NULL,
		access_end_at DATETIME(6) NULL,
		created_at DATETIME(6) NOT NULL,
		updated_at DATETIME(6) NOT NULL,
		accepted_at DATETIME(6) NULL,
		revoked_at DATETIME(6) NULL,
		INDEX idx_item_shares_owner (owner_user_id),
		INDEX idx_item_shares_recipient (recipient_user_id, status)
	)`)
	if err != nil {
		return fmt.Errorf("ensure item shares schema: %w", err)
	}
	return nil
}

func validateItemShare(rec *ItemShare) error {
	if strings.TrimSpace(rec.OwnerUserID) == "" || strings.TrimSpace(rec.RecipientUserID) == "" || strings.TrimSpace(rec.ProjectID) == "" {
		return fmt.Errorf("%w: owner_user_id, recipient_user_id, and project_id are required", ErrInvalidShare)
	}
	if rec.OwnerUserID == rec.RecipientUserID {
		return fmt.Errorf("%w: cannot share items with yourself", ErrInvalidShare)
	}
	switch rec.ItemKind {
	case KindConversation, KindMemory, KindMemoryCollection:
	default:
		return fmt.Errorf("%w: invalid item_kind %q", ErrInvalidShare, rec.ItemKind)
	}
	if len(rec.ItemIDs) == 0 {
		return fmt.Errorf("%w: at least one exact item_id is required (no wildcard/future-item shares)", ErrInvalidShare)
	}
	if rec.ShareMode == "" {
		rec.ShareMode = ModeLive
	}
	if rec.ShareMode != ModeLive && rec.ShareMode != ModeSnapshot {
		return fmt.Errorf("%w: share_mode must be live or snapshot", ErrInvalidShare)
	}
	if !rec.CanViewChat && !rec.CanViewMemory && !rec.CanRecallMemory {
		if rec.ItemKind == KindConversation {
			rec.CanViewChat = true
		} else {
			rec.CanViewMemory = true
		}
	}
	// Default: no reshare, no app access.
	rec.AllowReshare = false
	rec.AllowAppUse = false
	return nil
}

func (s Store) Create(ctx context.Context, rec ItemShare) (ItemShare, error) {
	if err := validateItemShare(&rec); err != nil {
		return ItemShare{}, err
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	rec.Status = StatusPending
	now := time.Now().UTC()
	rec.CreatedAt = now
	rec.UpdatedAt = now
	idsJSON, _ := json.Marshal(rec.ItemIDs)
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_item_shares
		 (id, owner_user_id, recipient_user_id, project_id, item_kind, item_ids_json, share_mode,
		  can_view_chat, can_view_memory, can_recall_memory, allow_reshare, allow_app_use,
		  status, access_start_at, access_end_at, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.OwnerUserID, rec.RecipientUserID, rec.ProjectID, rec.ItemKind, string(idsJSON), rec.ShareMode,
		rec.CanViewChat, rec.CanViewMemory, rec.CanRecallMemory, rec.AllowReshare, rec.AllowAppUse,
		rec.Status, rec.AccessStartAt, rec.AccessEndAt, rec.CreatedAt, rec.UpdatedAt,
	)
	if err != nil {
		return ItemShare{}, err
	}
	return rec, nil
}

const itemShareCols = `id, owner_user_id, recipient_user_id, project_id, item_kind, item_ids_json, share_mode,
	can_view_chat, can_view_memory, can_recall_memory, allow_reshare, allow_app_use,
	status, access_start_at, access_end_at, created_at, updated_at, accepted_at, revoked_at`

func scanItemShare(row interface{ Scan(...any) error }) (ItemShare, error) {
	var rec ItemShare
	var idsStr string
	var startAt, endAt, accAt, revAt sql.NullTime
	err := row.Scan(
		&rec.ID, &rec.OwnerUserID, &rec.RecipientUserID, &rec.ProjectID, &rec.ItemKind, &idsStr, &rec.ShareMode,
		&rec.CanViewChat, &rec.CanViewMemory, &rec.CanRecallMemory, &rec.AllowReshare, &rec.AllowAppUse,
		&rec.Status, &startAt, &endAt, &rec.CreatedAt, &rec.UpdatedAt, &accAt, &revAt,
	)
	if err != nil {
		return ItemShare{}, err
	}
	_ = json.Unmarshal([]byte(idsStr), &rec.ItemIDs)
	if startAt.Valid {
		t := startAt.Time.UTC()
		rec.AccessStartAt = &t
	}
	if endAt.Valid {
		t := endAt.Time.UTC()
		rec.AccessEndAt = &t
	}
	if accAt.Valid {
		t := accAt.Time.UTC()
		rec.AcceptedAt = &t
	}
	if revAt.Valid {
		t := revAt.Time.UTC()
		rec.RevokedAt = &t
	}
	return rec, nil
}

func (s Store) Get(ctx context.Context, shareID string) (ItemShare, error) {
	row := s.DB.QueryRowContext(ctx, `SELECT `+itemShareCols+` FROM lma_item_shares WHERE id=?`, shareID)
	rec, err := scanItemShare(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ItemShare{}, ErrNotFound
	}
	return rec, err
}

func (s Store) ListByOwner(ctx context.Context, ownerID string) ([]ItemShare, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+itemShareCols+` FROM lma_item_shares WHERE owner_user_id=? ORDER BY created_at DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ItemShare
	for rows.Next() {
		rec, err := scanItemShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s Store) ListByRecipient(ctx context.Context, recipientID string) ([]ItemShare, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+itemShareCols+` FROM lma_item_shares WHERE recipient_user_id=? ORDER BY created_at DESC`, recipientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ItemShare
	for rows.Next() {
		rec, err := scanItemShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s Store) Respond(ctx context.Context, shareID, recipientID string, accept bool) (ItemShare, error) {
	rec, err := s.Get(ctx, shareID)
	if err != nil {
		return ItemShare{}, err
	}
	if rec.RecipientUserID != recipientID {
		return ItemShare{}, ErrForbidden
	}
	if rec.Status != StatusPending {
		return ItemShare{}, fmt.Errorf("%w: invitation is no longer pending", ErrInvalidShare)
	}
	now := time.Now().UTC()
	nextStatus := StatusDeclined
	var accAt *time.Time
	if accept {
		nextStatus = StatusActive
		accAt = &now
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE lma_item_shares SET status=?, accepted_at=?, updated_at=? WHERE id=?`, nextStatus, accAt, now, shareID)
	if err != nil {
		return ItemShare{}, err
	}
	rec.Status = nextStatus
	rec.AcceptedAt = accAt
	rec.UpdatedAt = now
	return rec, nil
}

func (s Store) Revoke(ctx context.Context, shareID, actorID string) (ItemShare, error) {
	rec, err := s.Get(ctx, shareID)
	if err != nil {
		return ItemShare{}, err
	}
	if rec.OwnerUserID != actorID && rec.RecipientUserID != actorID {
		return ItemShare{}, ErrForbidden
	}
	now := time.Now().UTC()
	_, err = s.DB.ExecContext(ctx, `UPDATE lma_item_shares SET status='revoked', revoked_at=?, updated_at=? WHERE id=?`, now, now, shareID)
	if err != nil {
		return ItemShare{}, err
	}
	rec.Status = StatusRevoked
	rec.RevokedAt = &now
	rec.UpdatedAt = now
	return rec, nil
}

// CloseForDeletedItem removes a deleted conversation or memory from all live grants owned by ownerID,
// revoking any grant whose item list becomes empty.
func (s Store) CloseForDeletedItem(ctx context.Context, ownerID, itemKind, itemID string) error {
	list, err := s.ListByOwner(ctx, ownerID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, rec := range list {
		if rec.Status == StatusRevoked || !rec.ContainsItem(itemID) {
			continue
		}
		if itemKind == KindConversation && rec.ItemKind != KindConversation {
			continue
		}
		if itemKind == KindMemory && rec.ItemKind == KindConversation {
			continue
		}
		var remaining []string
		for _, id := range rec.ItemIDs {
			if id != itemID {
				remaining = append(remaining, id)
			}
		}
		if len(remaining) == 0 {
			_, _ = s.DB.ExecContext(ctx, `UPDATE lma_item_shares SET status='revoked', revoked_at=?, updated_at=? WHERE id=?`, now, now, rec.ID)
		} else {
			idsJSON, _ := json.Marshal(remaining)
			_, _ = s.DB.ExecContext(ctx, `UPDATE lma_item_shares SET item_ids_json=?, updated_at=? WHERE id=?`, string(idsJSON), now, rec.ID)
		}
	}
	return nil
}

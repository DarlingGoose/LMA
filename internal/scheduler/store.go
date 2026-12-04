package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrCapacityFull = errors.New("capacity_full: connector queue is full")
	ErrNotFound     = errors.New("queue item not found")
	ErrForbidden    = errors.New("forbidden")
	ErrInvalid      = errors.New("invalid queue policy")
)

const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusCompleted = "completed"
	StatusCancelled = "cancelled"
	StatusExpired   = "expired"
	StatusFailed    = "failed"
)

type QueuePolicy struct {
	ConnectorID         string    `json:"connector_id"`
	OwnerUserID         string    `json:"owner_user_id"`
	MaxActive           int       `json:"max_active"`
	MaxQueued           int       `json:"max_queued"`
	OwnerReservedSlots  int       `json:"owner_reserved_slots"`
	OwnerPriority       int       `json:"owner_priority"`
	FriendPriority      int       `json:"friend_priority"`
	AppPriority         int       `json:"app_priority"`
	AgingPointsPerSec   int       `json:"aging_points_per_sec"`
	ResidentBonusPoints int       `json:"resident_bonus_points"`
	KeepAlive           string    `json:"keep_alive"`
	PolicyVersion       int64     `json:"policy_version"`
	UpdatedAt           time.Time `json:"updated_at"`
}

func DefaultPolicy(connectorID, ownerUserID string, advertisedCapacity int) QueuePolicy {
	maxActive := advertisedCapacity
	if maxActive <= 0 {
		maxActive = 1
	}
	reserved := 0
	if maxActive >= 2 {
		reserved = 1
	}
	return QueuePolicy{
		ConnectorID:         connectorID,
		OwnerUserID:         ownerUserID,
		MaxActive:           maxActive,
		MaxQueued:           32,
		OwnerReservedSlots:  reserved,
		OwnerPriority:       90,
		FriendPriority:      50,
		AppPriority:         30,
		AgingPointsPerSec:   2,
		ResidentBonusPoints: 15,
		KeepAlive:           "5m",
		PolicyVersion:       1,
		UpdatedAt:           time.Now().UTC(),
	}
}

func ValidatePolicy(p *QueuePolicy, advertisedCapacity int) error {
	if p.MaxActive <= 0 {
		p.MaxActive = 1
	}
	if advertisedCapacity > 0 && p.MaxActive > advertisedCapacity {
		p.MaxActive = advertisedCapacity
	}
	if p.MaxQueued < 0 || p.MaxQueued > 1000 {
		return fmt.Errorf("%w: max_queued must be between 0 and 1000", ErrInvalid)
	}
	if p.OwnerReservedSlots < 0 || p.OwnerReservedSlots >= p.MaxActive && p.MaxActive > 1 {
		if p.OwnerReservedSlots > p.MaxActive {
			return fmt.Errorf("%w: owner_reserved_slots cannot exceed max_active", ErrInvalid)
		}
	}
	if p.OwnerPriority <= 0 || p.OwnerPriority > 100 {
		p.OwnerPriority = 90
	}
	if p.FriendPriority <= 0 || p.FriendPriority > 100 {
		p.FriendPriority = 50
	}
	if p.AppPriority <= 0 || p.AppPriority > 100 {
		p.AppPriority = 30
	}
	if p.AgingPointsPerSec < 0 || p.AgingPointsPerSec > 50 {
		p.AgingPointsPerSec = 2
	}
	if p.ResidentBonusPoints < 0 || p.ResidentBonusPoints > 50 {
		p.ResidentBonusPoints = 15
	}
	if strings.TrimSpace(p.KeepAlive) == "" {
		p.KeepAlive = "5m"
	}
	return nil
}

type QueueItem struct {
	ID                  string     `json:"id"`
	RequestID           string     `json:"request_id"`
	ConnectorID         string     `json:"connector_id"`
	ConnectorGeneration int64      `json:"connector_generation"`
	OwnerUserID         string     `json:"owner_user_id"`
	PrincipalKind       string     `json:"principal_kind"` // browser | app
	PrincipalUserID     string     `json:"principal_user_id"`
	AppID               string     `json:"app_id,omitempty"`
	ShareID             string     `json:"share_id,omitempty"`
	GrantID             string     `json:"grant_id,omitempty"`
	Model               string     `json:"model"`
	ExactModel          bool       `json:"exact_model"`
	BasePriority        int        `json:"base_priority"`
	PolicyVersion       int64      `json:"policy_version"`
	Status              string     `json:"status"`
	EnqueuedAt          time.Time  `json:"enqueued_at"`
	StartedAt           *time.Time `json:"started_at,omitempty"`
	CompletedAt         *time.Time `json:"completed_at,omitempty"`
	DeadlineAt          time.Time  `json:"deadline_at"`
	ClaimedByPod        string     `json:"claimed_by_pod,omitempty"`
	LeaseExpiresAt      *time.Time `json:"lease_expires_at,omitempty"`
}

// EffectiveScore computes scheduling priority with aging and resident-model bonus.
// Higher score dispatches first; FIFO (earlier EnqueuedAt) breaks ties.
func EffectiveScore(now time.Time, item QueueItem, pol QueuePolicy, loadedModels map[string]bool) int {
	waitSec := int(now.Sub(item.EnqueuedAt).Seconds())
	if waitSec < 0 {
		waitSec = 0
	}
	score := item.BasePriority + waitSec*pol.AgingPointsPerSec
	if loadedModels != nil && loadedModels[item.Model] {
		score += pol.ResidentBonusPoints
	}
	return score
}

// SelectNextCandidate picks the winning queued item according to owner reservation
// (only when owner work is actually waiting), effective priority with aging,
// resident model preference, and FIFO tie-breaking.
func SelectNextCandidate(
	now time.Time,
	pol QueuePolicy,
	runningCount int,
	queued []QueueItem,
	loadedModels map[string]bool,
) *QueueItem {
	if runningCount >= pol.MaxActive || len(queued) == 0 {
		return nil
	}
	remainingSlots := pol.MaxActive - runningCount
	ownerWaiting := false
	for _, it := range queued {
		if it.PrincipalUserID == pol.OwnerUserID && it.PrincipalKind == "browser" {
			ownerWaiting = true
			break
		}
	}
	restrictToOwner := pol.OwnerReservedSlots > 0 && remainingSlots <= pol.OwnerReservedSlots && ownerWaiting

	var eligible []QueueItem
	for _, it := range queued {
		if restrictToOwner && !(it.PrincipalUserID == pol.OwnerUserID && it.PrincipalKind == "browser") {
			continue
		}
		eligible = append(eligible, it)
	}
	if len(eligible) == 0 {
		return nil
	}

	sort.SliceStable(eligible, func(i, j int) bool {
		si := EffectiveScore(now, eligible[i], pol, loadedModels)
		sj := EffectiveScore(now, eligible[j], pol, loadedModels)
		if si != sj {
			return si > sj
		}
		return eligible[i].EnqueuedAt.Before(eligible[j].EnqueuedAt)
	})
	chosen := eligible[0]
	return &chosen
}

type Store struct {
	DB *sql.DB
}

func (s Store) EnsureSchema(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS lma_connector_queue_policy (
			connector_id VARCHAR(64) PRIMARY KEY,
			owner_user_id VARCHAR(64) NOT NULL,
			max_active INT NOT NULL DEFAULT 1,
			max_queued INT NOT NULL DEFAULT 32,
			owner_reserved_slots INT NOT NULL DEFAULT 0,
			owner_priority INT NOT NULL DEFAULT 90,
			friend_priority INT NOT NULL DEFAULT 50,
			app_priority INT NOT NULL DEFAULT 30,
			aging_points_per_sec INT NOT NULL DEFAULT 2,
			resident_bonus_points INT NOT NULL DEFAULT 15,
			keep_alive VARCHAR(32) NOT NULL DEFAULT '5m',
			policy_version BIGINT NOT NULL DEFAULT 1,
			updated_at DATETIME(6) NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS lma_queue_items (
			id VARCHAR(64) PRIMARY KEY,
			request_id VARCHAR(64) NOT NULL,
			connector_id VARCHAR(64) NOT NULL,
			connector_generation BIGINT NOT NULL DEFAULT 0,
			owner_user_id VARCHAR(64) NOT NULL,
			principal_kind VARCHAR(24) NOT NULL,
			principal_user_id VARCHAR(64) NOT NULL,
			app_id VARCHAR(64) NOT NULL DEFAULT '',
			share_id VARCHAR(64) NOT NULL DEFAULT '',
			grant_id VARCHAR(64) NOT NULL DEFAULT '',
			model VARCHAR(255) NOT NULL,
			exact_model TINYINT(1) NOT NULL DEFAULT 1,
			base_priority INT NOT NULL DEFAULT 50,
			policy_version BIGINT NOT NULL DEFAULT 1,
			status VARCHAR(24) NOT NULL,
			enqueued_at DATETIME(6) NOT NULL,
			started_at DATETIME(6) NULL,
			completed_at DATETIME(6) NULL,
			deadline_at DATETIME(6) NOT NULL,
			claimed_by_pod VARCHAR(128) NOT NULL DEFAULT '',
			lease_expires_at DATETIME(6) NULL,
			UNIQUE INDEX idx_queue_req (request_id),
			INDEX idx_queue_conn_status (connector_id, status, enqueued_at)
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("ensure scheduler schema: %w", err)
		}
	}
	return nil
}

func (s Store) GetPolicy(ctx context.Context, connectorID, ownerUserID string, advertisedCapacity int) (QueuePolicy, error) {
	var p QueuePolicy
	err := s.DB.QueryRowContext(ctx,
		`SELECT connector_id, owner_user_id, max_active, max_queued, owner_reserved_slots,
		        owner_priority, friend_priority, app_priority, aging_points_per_sec,
		        resident_bonus_points, keep_alive, policy_version, updated_at
		 FROM lma_connector_queue_policy WHERE connector_id=?`, connectorID,
	).Scan(
		&p.ConnectorID, &p.OwnerUserID, &p.MaxActive, &p.MaxQueued, &p.OwnerReservedSlots,
		&p.OwnerPriority, &p.FriendPriority, &p.AppPriority, &p.AgingPointsPerSec,
		&p.ResidentBonusPoints, &p.KeepAlive, &p.PolicyVersion, &p.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultPolicy(connectorID, ownerUserID, advertisedCapacity), nil
	}
	if err != nil {
		return QueuePolicy{}, err
	}
	if advertisedCapacity > 0 && p.MaxActive > advertisedCapacity {
		p.MaxActive = advertisedCapacity
	}
	return p, nil
}

func (s Store) SavePolicy(ctx context.Context, p QueuePolicy, advertisedCapacity int) (QueuePolicy, error) {
	if err := ValidatePolicy(&p, advertisedCapacity); err != nil {
		return QueuePolicy{}, err
	}
	p.UpdatedAt = time.Now().UTC()
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_connector_queue_policy
		 (connector_id, owner_user_id, max_active, max_queued, owner_reserved_slots,
		  owner_priority, friend_priority, app_priority, aging_points_per_sec,
		  resident_bonus_points, keep_alive, policy_version, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,1,?)
		 ON DUPLICATE KEY UPDATE
		  max_active=VALUES(max_active), max_queued=VALUES(max_queued),
		  owner_reserved_slots=VALUES(owner_reserved_slots), owner_priority=VALUES(owner_priority),
		  friend_priority=VALUES(friend_priority), app_priority=VALUES(app_priority),
		  aging_points_per_sec=VALUES(aging_points_per_sec), resident_bonus_points=VALUES(resident_bonus_points),
		  keep_alive=VALUES(keep_alive), policy_version=policy_version+1, updated_at=VALUES(updated_at)`,
		p.ConnectorID, p.OwnerUserID, p.MaxActive, p.MaxQueued, p.OwnerReservedSlots,
		p.OwnerPriority, p.FriendPriority, p.AppPriority, p.AgingPointsPerSec,
		p.ResidentBonusPoints, p.KeepAlive, p.UpdatedAt,
	)
	if err != nil {
		return QueuePolicy{}, err
	}
	return s.GetPolicy(ctx, p.ConnectorID, p.OwnerUserID, advertisedCapacity)
}

func (s Store) Enqueue(ctx context.Context, item QueueItem, pol QueuePolicy) (QueueItem, error) {
	if item.ID == "" {
		item.ID = uuid.NewString()
	}
	if item.RequestID == "" {
		item.RequestID = uuid.NewString()
	}
	now := time.Now().UTC()
	if item.EnqueuedAt.IsZero() {
		item.EnqueuedAt = now
	}
	if item.DeadlineAt.IsZero() {
		item.DeadlineAt = now.Add(2 * time.Minute)
	}
	item.Status = StatusQueued
	item.PolicyVersion = pol.PolicyVersion

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return QueueItem{}, err
	}
	defer tx.Rollback()

	// Lock connector policy row (or count rows) so concurrent enqueues respect max_queued.
	var queuedCount int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM lma_queue_items WHERE connector_id=? AND status='queued' FOR UPDATE`,
		item.ConnectorID,
	).Scan(&queuedCount); err != nil {
		return QueueItem{}, err
	}
	if queuedCount >= pol.MaxQueued {
		return QueueItem{}, ErrCapacityFull
	}

	_, err = tx.ExecContext(ctx,
		`INSERT INTO lma_queue_items
		 (id, request_id, connector_id, connector_generation, owner_user_id, principal_kind,
		  principal_user_id, app_id, share_id, grant_id, model, exact_model, base_priority,
		  policy_version, status, enqueued_at, deadline_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		item.ID, item.RequestID, item.ConnectorID, item.ConnectorGeneration, item.OwnerUserID, item.PrincipalKind,
		item.PrincipalUserID, item.AppID, item.ShareID, item.GrantID, item.Model, item.ExactModel, item.BasePriority,
		item.PolicyVersion, item.Status, item.EnqueuedAt, item.DeadlineAt,
	)
	if err != nil {
		return QueueItem{}, err
	}
	if err := tx.Commit(); err != nil {
		return QueueItem{}, err
	}
	return item, nil
}

// TryClaimNext transactionally expires stale leases/deadlines, checks max_active,
// and claims the highest-priority eligible queued item for currentGeneration.
func (s Store) TryClaimNext(
	ctx context.Context,
	connectorID string,
	currentGeneration int64,
	podID string,
	pol QueuePolicy,
	loadedModels map[string]bool,
	leaseTTL time.Duration,
) (*QueueItem, error) {
	if leaseTTL <= 0 {
		leaseTTL = 30 * time.Second
	}
	now := time.Now().UTC()

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// 1. Reconcile expired leases (crashed pods) and past-deadline or stale-generation queued items.
	_, _ = tx.ExecContext(ctx,
		`UPDATE lma_queue_items SET status='expired', completed_at=?
		 WHERE connector_id=? AND status='running' AND lease_expires_at < ?`,
		now, connectorID, now,
	)
	_, _ = tx.ExecContext(ctx,
		`UPDATE lma_queue_items SET status='expired', completed_at=?
		 WHERE connector_id=? AND status='queued' AND (deadline_at < ? OR (connector_generation > 0 AND connector_generation != ?))`,
		now, connectorID, now, currentGeneration,
	)

	// 2. Lock running & queued rows for this connector so two pods cannot both claim above max_active.
	rows, err := tx.QueryContext(ctx,
		`SELECT id, request_id, connector_id, connector_generation, owner_user_id, principal_kind,
		        principal_user_id, app_id, share_id, grant_id, model, exact_model, base_priority,
		        policy_version, status, enqueued_at, deadline_at
		 FROM lma_queue_items
		 WHERE connector_id=? AND status IN ('running','queued')
		 ORDER BY enqueued_at ASC
		 FOR UPDATE`,
		connectorID,
	)
	if err != nil {
		return nil, err
	}
	var runningCount int
	var queued []QueueItem
	for rows.Next() {
		var it QueueItem
		if err := rows.Scan(
			&it.ID, &it.RequestID, &it.ConnectorID, &it.ConnectorGeneration, &it.OwnerUserID, &it.PrincipalKind,
			&it.PrincipalUserID, &it.AppID, &it.ShareID, &it.GrantID, &it.Model, &it.ExactModel, &it.BasePriority,
			&it.PolicyVersion, &it.Status, &it.EnqueuedAt, &it.DeadlineAt,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if it.Status == StatusRunning {
			runningCount++
		} else if it.Status == StatusQueued {
			queued = append(queued, it)
		}
	}
	_ = rows.Close()

	winner := SelectNextCandidate(now, pol, runningCount, queued, loadedModels)
	if winner == nil {
		_ = tx.Commit()
		return nil, nil
	}

	leaseExp := now.Add(leaseTTL)
	_, err = tx.ExecContext(ctx,
		`UPDATE lma_queue_items
		 SET status='running', started_at=?, claimed_by_pod=?, lease_expires_at=?
		 WHERE id=? AND status='queued'`,
		now, podID, leaseExp, winner.ID,
	)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	winner.Status = StatusRunning
	winner.StartedAt = &now
	winner.ClaimedByPod = podID
	winner.LeaseExpiresAt = &leaseExp
	return winner, nil
}

func (s Store) Complete(ctx context.Context, itemID, finalStatus string) error {
	if finalStatus == "" {
		finalStatus = StatusCompleted
	}
	_, err := s.DB.ExecContext(ctx,
		`UPDATE lma_queue_items SET status=?, completed_at=? WHERE id=?`,
		finalStatus, time.Now().UTC(), itemID,
	)
	return err
}

func (s Store) Cancel(ctx context.Context, connectorID, itemID, actorUserID string) error {
	var ownerID, principalID string
	err := s.DB.QueryRowContext(ctx,
		`SELECT owner_user_id, principal_user_id FROM lma_queue_items WHERE id=? AND connector_id=?`,
		itemID, connectorID,
	).Scan(&ownerID, &principalID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if actorUserID != ownerID && actorUserID != principalID {
		return ErrForbidden
	}
	_, err = s.DB.ExecContext(ctx,
		`UPDATE lma_queue_items SET status='cancelled', completed_at=? WHERE id=? AND status IN ('queued','running')`,
		time.Now().UTC(), itemID,
	)
	return err
}

type QueueSummary struct {
	ConnectorID     string      `json:"connector_id"`
	RunningCount    int         `json:"running_count"`
	QueuedCount     int         `json:"queued_count"`
	MaxActive       int         `json:"max_active"`
	MaxQueued       int         `json:"max_queued"`
	EstimatedWaitMs int64       `json:"estimated_wait_ms"`
	LoadedModels    []string    `json:"loaded_models,omitempty"`
	MyItems         []QueueItem `json:"my_items"`
}

// Snapshot returns aggregate counts plus ONLY the caller's own queued/running items
// (sanitized so recipients never see another user's prompts or requests).
func (s Store) Snapshot(ctx context.Context, connectorID, viewerUserID string, pol QueuePolicy, loadedModels []string) (QueueSummary, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, request_id, connector_id, connector_generation, owner_user_id, principal_kind,
		        principal_user_id, app_id, share_id, grant_id, model, exact_model, base_priority,
		        policy_version, status, enqueued_at, deadline_at
		 FROM lma_queue_items
		 WHERE connector_id=? AND status IN ('running','queued')
		 ORDER BY enqueued_at ASC`,
		connectorID,
	)
	if err != nil {
		return QueueSummary{}, err
	}
	defer rows.Close()

	sum := QueueSummary{
		ConnectorID:  connectorID,
		MaxActive:    pol.MaxActive,
		MaxQueued:    pol.MaxQueued,
		LoadedModels: loadedModels,
		MyItems:      []QueueItem{},
	}
	for rows.Next() {
		var it QueueItem
		if err := rows.Scan(
			&it.ID, &it.RequestID, &it.ConnectorID, &it.ConnectorGeneration, &it.OwnerUserID, &it.PrincipalKind,
			&it.PrincipalUserID, &it.AppID, &it.ShareID, &it.GrantID, &it.Model, &it.ExactModel, &it.BasePriority,
			&it.PolicyVersion, &it.Status, &it.EnqueuedAt, &it.DeadlineAt,
		); err != nil {
			return QueueSummary{}, err
		}
		if it.Status == StatusRunning {
			sum.RunningCount++
		} else {
			sum.QueuedCount++
		}
		if it.PrincipalUserID == viewerUserID || it.OwnerUserID == viewerUserID {
			sum.MyItems = append(sum.MyItems, it)
		}
	}
	if sum.RunningCount >= pol.MaxActive {
		sum.EstimatedWaitMs = int64((sum.QueuedCount + 1) * 1500)
	}
	return sum, rows.Err()
}

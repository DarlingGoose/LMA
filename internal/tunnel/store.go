package tunnel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ConnectorRecord is the full internal registry row stored in MySQL/MariaDB.
// OwnerPodID and OwnerPeerURL are internal routing fields and must never be
// serialized to browser/UI clients; use Sanitize() before returning to callers.
type ConnectorRecord struct {
	ID                   string
	OwnerUserID          string
	DeviceName           string
	ClientVersion        string
	ProtocolVersion      int
	Generation           int64
	Connected            bool
	Draining             bool
	Healthy              bool
	InferencePaused      bool
	SingleModelPerDevice bool
	OwnerPodID           string
	OwnerPeerURL         string
	Capacity             int
	ActiveCount          int
	Capabilities         Capabilities
	Tasks                []TaskSummary
	LastHeartbeatAt      *time.Time
	LeaseExpiresAt       *time.Time
	ConnectedAt          *time.Time
	UpdatedAt            time.Time
	RevokedAt            *time.Time
}

// SanitizedConnector is the browser/API-safe view of a connector without peer URLs
// or internal replica identifiers.
type SanitizedConnector struct {
	ID                   string        `json:"id"`
	DeviceName           string        `json:"device_name,omitempty"`
	ClientVersion        string        `json:"client_version,omitempty"`
	ProtocolVersion      int           `json:"protocol_version"`
	Generation           int64         `json:"generation"`
	Connected            bool          `json:"connected"`
	Healthy              bool          `json:"healthy"`
	InferencePaused      bool          `json:"inference_paused,omitempty"`
	SingleModelPerDevice bool          `json:"single_model_per_device"`
	Capacity             int           `json:"capacity"`
	ActiveCount          int           `json:"active_count"`
	Capabilities         Capabilities  `json:"capabilities"`
	Tasks                []TaskSummary `json:"tasks,omitempty"`
	LastHeartbeatAt      *time.Time    `json:"last_heartbeat_at,omitempty"`
	ConnectedAt          *time.Time    `json:"connected_at,omitempty"`
	RevokedAt            *time.Time    `json:"revoked_at,omitempty"`
}

func (r ConnectorRecord) Sanitize() SanitizedConnector {
	return SanitizedConnector{
		ID:                   r.ID,
		DeviceName:           r.DeviceName,
		ClientVersion:        r.ClientVersion,
		ProtocolVersion:      r.ProtocolVersion,
		Generation:           r.Generation,
		Connected:            r.Connected && !r.Draining,
		Healthy:              r.Healthy && r.Connected && !r.Draining,
		InferencePaused:      r.InferencePaused,
		SingleModelPerDevice: r.SingleModelPerDevice,
		Capacity:             r.Capacity,
		ActiveCount:          r.ActiveCount,
		Capabilities:         r.Capabilities,
		Tasks:                r.Tasks,
		LastHeartbeatAt:      r.LastHeartbeatAt,
		ConnectedAt:          r.ConnectedAt,
		RevokedAt:            r.RevokedAt,
	}
}

// IsRoutable reports whether the connector is live, healthy, not draining,
// not revoked, and within its heartbeat lease.
func (r ConnectorRecord) IsRoutable(now time.Time) bool {
	if !r.Connected || r.Draining || !r.Healthy || r.RevokedAt != nil {
		return false
	}
	if r.LeaseExpiresAt == nil || !now.UTC().Before(r.LeaseExpiresAt.UTC()) {
		return false
	}
	return true
}

// Store persists connector presence, generation leases, capabilities, and tasks.
type Store struct {
	DB *sql.DB
}

func Migrate(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_connectors (
		id CHAR(36) PRIMARY KEY,
		owner_user_id VARCHAR(36) NOT NULL,
		device_name VARCHAR(128) NOT NULL DEFAULT '',
		client_version VARCHAR(64) NOT NULL DEFAULT '',
		protocol_version INT NOT NULL DEFAULT 1,
		generation BIGINT NOT NULL DEFAULT 0,
		connected TINYINT(1) NOT NULL DEFAULT 0,
		draining TINYINT(1) NOT NULL DEFAULT 0,
		healthy TINYINT(1) NOT NULL DEFAULT 0,
		inference_paused TINYINT(1) NOT NULL DEFAULT 0,
		single_model_per_device TINYINT(1) NOT NULL DEFAULT 0,
		owner_pod_id VARCHAR(128) NOT NULL DEFAULT '',
		owner_peer_url VARCHAR(255) NOT NULL DEFAULT '',
		capacity INT NOT NULL DEFAULT 2,
		active_count INT NOT NULL DEFAULT 0,
		capabilities_json LONGTEXT NOT NULL,
		tasks_json LONGTEXT NOT NULL,
		last_heartbeat_at DATETIME(6) NULL,
		lease_expires_at DATETIME(6) NULL,
		connected_at DATETIME(6) NULL,
		updated_at DATETIME(6) NOT NULL,
		revoked_at DATETIME(6) NULL,
		INDEX idx_lma_connectors_owner (owner_user_id, connected, lease_expires_at),
		INDEX idx_lma_connectors_pod (owner_pod_id, connected)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return fmt.Errorf("migrate connectors: %w", err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE lma_connectors ADD COLUMN inference_paused TINYINT(1) NOT NULL DEFAULT 0`); err != nil {
		low := strings.ToLower(err.Error())
		if !strings.Contains(low, "duplicate column") && !strings.Contains(low, "1060") {
			return fmt.Errorf("migrate connectors inference_paused: %w", err)
		}
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE lma_connectors ADD COLUMN single_model_per_device TINYINT(1) NOT NULL DEFAULT 0`); err != nil {
		low := strings.ToLower(err.Error())
		if !strings.Contains(low, "duplicate column") && !strings.Contains(low, "1060") {
			return fmt.Errorf("migrate connectors single_model_per_device: %w", err)
		}
	}
	return nil
}

// RegisterConnection atomically claims connector ownership for podID with a new
// monotonically increasing generation. Returns ErrCodeForbidden if revoked.
func (s Store) RegisterConnection(
	ctx context.Context,
	connectorID, ownerUserID, podID, peerURL string,
	req RegisterRequest,
	negotiatedVersion int,
	leaseTTL time.Duration,
) (int64, error) {
	if s.DB == nil {
		return 0, errors.New("connector store database is nil")
	}
	capVal := req.Capacity
	if capVal <= 0 {
		capVal = DefaultMaxConcurrent
	}
	capsJSON, err := json.Marshal(req.Capabilities)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	leaseExp := now.Add(leaseTTL)

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	// Ensure the underlying device token has not been revoked in lma_devices.
	var devRevoked sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT revoked_at FROM lma_devices WHERE id=? AND user_id=?`, connectorID, ownerUserID).Scan(&devRevoked); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, &TunnelError{Code: ErrCodeUnauthenticated, Message: "unknown device"}
		}
		return 0, err
	}
	if devRevoked.Valid {
		return 0, &TunnelError{Code: ErrCodeForbidden, Message: "device has been revoked"}
	}

	var curGen int64
	var existingOwner string
	var connRevoked sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT owner_user_id, generation, revoked_at FROM lma_connectors WHERE id=? FOR UPDATE`, connectorID).Scan(&existingOwner, &curGen, &connRevoked)
	if errors.Is(err, sql.ErrNoRows) {
		nextGen := int64(1)
		_, err = tx.ExecContext(ctx, `INSERT INTO lma_connectors
			(id, owner_user_id, device_name, client_version, protocol_version, generation,
			 connected, draining, healthy, owner_pod_id, owner_peer_url, capacity, active_count,
			 capabilities_json, tasks_json, last_heartbeat_at, lease_expires_at, connected_at, updated_at)
			VALUES (?,?,?,?,?,?, 1,0,1, ?,?,?,0, ?,'[]', ?,?,?,?)`,
			connectorID, ownerUserID, req.DeviceName, req.ClientVersion, negotiatedVersion, nextGen,
			podID, peerURL, capVal, string(capsJSON), now, leaseExp, now, now,
		)
		if err != nil {
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return nextGen, nil
	}
	if err != nil {
		return 0, err
	}
	if existingOwner != ownerUserID {
		return 0, &TunnelError{Code: ErrCodeForbidden, Message: "connector belongs to another user"}
	}
	if connRevoked.Valid {
		return 0, &TunnelError{Code: ErrCodeForbidden, Message: "connector has been revoked"}
	}

	nextGen := curGen + 1
	_, err = tx.ExecContext(ctx, `UPDATE lma_connectors
		SET device_name=?, client_version=?, protocol_version=?, generation=?,
		    connected=1, draining=0, healthy=1, owner_pod_id=?, owner_peer_url=?,
		    capacity=?, active_count=0, capabilities_json=?, tasks_json='[]',
		    last_heartbeat_at=?, lease_expires_at=?, connected_at=?, updated_at=?
		WHERE id=? AND generation=?`,
		req.DeviceName, req.ClientVersion, negotiatedVersion, nextGen,
		podID, peerURL, capVal, string(capsJSON), now, leaseExp, now, now,
		connectorID, curGen,
	)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return nextGen, nil
}

// UpdateHeartbeat refreshes lease, health, active count, tasks, and optional capabilities
// ONLY if podID and generation still match the active connector generation.
func (s Store) UpdateHeartbeat(
	ctx context.Context,
	connectorID, podID string,
	generation int64,
	healthy bool,
	activeCount int,
	tasks []TaskSummary,
	caps *Capabilities,
	leaseTTL time.Duration,
) (bool, error) {
	now := time.Now().UTC()
	leaseExp := now.Add(leaseTTL)
	if tasks == nil {
		tasks = []TaskSummary{}
	}
	tasksJSON, err := json.Marshal(tasks)
	if err != nil {
		return false, err
	}

	var res sql.Result
	if caps != nil {
		capsJSON, err := json.Marshal(caps)
		if err != nil {
			return false, err
		}
		res, err = s.DB.ExecContext(ctx, `UPDATE lma_connectors
			SET healthy=?, active_count=?, tasks_json=?, capabilities_json=?,
			    last_heartbeat_at=?, lease_expires_at=?, updated_at=?
			WHERE id=? AND owner_pod_id=? AND generation=? AND connected=1 AND draining=0 AND revoked_at IS NULL`,
			healthy, activeCount, string(tasksJSON), string(capsJSON), now, leaseExp, now,
			connectorID, podID, generation,
		)
		if err != nil {
			return false, err
		}
	} else {
		res, err = s.DB.ExecContext(ctx, `UPDATE lma_connectors
			SET healthy=?, active_count=?, tasks_json=?,
			    last_heartbeat_at=?, lease_expires_at=?, updated_at=?
			WHERE id=? AND owner_pod_id=? AND generation=? AND connected=1 AND draining=0 AND revoked_at IS NULL`,
			healthy, activeCount, string(tasksJSON), now, leaseExp, now,
			connectorID, podID, generation,
		)
		if err != nil {
			return false, err
		}
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// UpdateTasks updates only active_count and tasks_json for the current generation.
func (s Store) UpdateTasks(ctx context.Context, connectorID, podID string, generation int64, activeCount int, tasks []TaskSummary) error {
	if tasks == nil {
		tasks = []TaskSummary{}
	}
	tasksJSON, err := json.Marshal(tasks)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE lma_connectors
		SET active_count=?, tasks_json=?, updated_at=?
		WHERE id=? AND owner_pod_id=? AND generation=? AND connected=1`,
		activeCount, string(tasksJSON), time.Now().UTC(), connectorID, podID, generation,
	)
	return err
}

// MarkDisconnected marks a connector offline only if podID and generation still match.
func (s Store) MarkDisconnected(ctx context.Context, connectorID, podID string, generation int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE lma_connectors
		SET connected=0, draining=0, healthy=0, active_count=0, tasks_json='[]', updated_at=?
		WHERE id=? AND owner_pod_id=? AND generation=?`,
		time.Now().UTC(), connectorID, podID, generation,
	)
	return err
}

// MarkPodDraining marks all connectors owned by podID as draining during shutdown.
func (s Store) MarkPodDraining(ctx context.Context, podID string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE lma_connectors
		SET draining=1, updated_at=?
		WHERE owner_pod_id=? AND connected=1`,
		time.Now().UTC(), podID,
	)
	return err
}

// SetInferencePaused sets or clears the owner-controlled Gaming/DND inference
// pause flag on a connector without disconnecting Files/MCP services.
func (s Store) SetInferencePaused(ctx context.Context, connectorID string, paused bool) error {
	if s.DB == nil {
		return errors.New("connector store database is nil")
	}
	p := 0
	if paused {
		p = 1
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE lma_connectors SET inference_paused=?, updated_at=? WHERE id=?`, p, time.Now().UTC(), connectorID)
	return err
}

func (s Store) SetSingleModelPerDevice(ctx context.Context, connectorID string, enabled bool) error {
	if s.DB == nil {
		return errors.New("connector store database is nil")
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE lma_connectors SET single_model_per_device=?, updated_at=? WHERE id=?`, enabled, time.Now().UTC(), connectorID)
	return err
}

// MarkRevoked marks a connector revoked and offline in lma_connectors.
func (s Store) MarkRevoked(ctx context.Context, connectorID string) error {
	now := time.Now().UTC()
	_, err := s.DB.ExecContext(ctx, `UPDATE lma_connectors
		SET revoked_at=COALESCE(revoked_at, ?), connected=0, draining=0, healthy=0, active_count=0, tasks_json='[]', updated_at=?
		WHERE id=?`,
		now, now, connectorID,
	)
	return err
}

// DeleteConnector permanently removes a connector record owned by ownerUserID.
func (s Store) DeleteConnector(ctx context.Context, connectorID, ownerUserID string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM lma_connectors WHERE id=? AND owner_user_id=?`, connectorID, ownerUserID)
	return err
}

// CleanupStale marks connectors whose heartbeat lease has expired as disconnected.
func (s Store) CleanupStale(ctx context.Context) (int64, error) {
	now := time.Now().UTC()
	res, err := s.DB.ExecContext(ctx, `UPDATE lma_connectors
		SET connected=0, draining=0, healthy=0, active_count=0, tasks_json='[]', updated_at=?
		WHERE connected=1 AND (lease_expires_at IS NULL OR lease_expires_at <= ?)`,
		now, now,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanConnector(scanner interface{ Scan(...any) error }) (ConnectorRecord, error) {
	var rec ConnectorRecord
	var connected, draining, healthy, inferencePaused, singleModelPerDevice int8
	var capsJSON, tasksJSON string
	var lastHB, leaseExp, connAt, revokedAt, devRevokedAt sql.NullTime
	err := scanner.Scan(
		&rec.ID, &rec.OwnerUserID, &rec.DeviceName, &rec.ClientVersion, &rec.ProtocolVersion,
		&rec.Generation, &connected, &draining, &healthy, &inferencePaused, &singleModelPerDevice, &rec.OwnerPodID, &rec.OwnerPeerURL,
		&rec.Capacity, &rec.ActiveCount, &capsJSON, &tasksJSON,
		&lastHB, &leaseExp, &connAt, &rec.UpdatedAt, &revokedAt, &devRevokedAt,
	)
	if err != nil {
		return ConnectorRecord{}, err
	}
	rec.Connected = connected != 0
	rec.Draining = draining != 0
	rec.Healthy = healthy != 0
	rec.InferencePaused = inferencePaused != 0
	rec.SingleModelPerDevice = singleModelPerDevice != 0
	if lastHB.Valid {
		t := lastHB.Time.UTC()
		rec.LastHeartbeatAt = &t
	}
	if leaseExp.Valid {
		t := leaseExp.Time.UTC()
		rec.LeaseExpiresAt = &t
	}
	if connAt.Valid {
		t := connAt.Time.UTC()
		rec.ConnectedAt = &t
	}
	if revokedAt.Valid {
		t := revokedAt.Time.UTC()
		rec.RevokedAt = &t
	} else if devRevokedAt.Valid {
		t := devRevokedAt.Time.UTC()
		rec.RevokedAt = &t
	}
	if capsJSON != "" {
		_ = json.Unmarshal([]byte(capsJSON), &rec.Capabilities)
	}
	if tasksJSON != "" {
		_ = json.Unmarshal([]byte(tasksJSON), &rec.Tasks)
	}
	return rec, nil
}

const selectConnectorCols = `
	SELECT c.id, c.owner_user_id, c.device_name, c.client_version, c.protocol_version,
	       c.generation, c.connected, c.draining, c.healthy, c.inference_paused, c.single_model_per_device, c.owner_pod_id, c.owner_peer_url,
	       c.capacity, c.active_count, c.capabilities_json, c.tasks_json,
	       c.last_heartbeat_at, c.lease_expires_at, c.connected_at, c.updated_at, c.revoked_at,
	       d.revoked_at
	FROM lma_connectors c
	LEFT JOIN lma_devices d ON d.id = c.id`

func (s Store) GetConnector(ctx context.Context, connectorID string) (ConnectorRecord, error) {
	row := s.DB.QueryRowContext(ctx, selectConnectorCols+` WHERE c.id=?`, connectorID)
	rec, err := scanConnector(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ConnectorRecord{}, &TunnelError{Code: ErrCodeNotFound, Message: "connector not found"}
	}
	return rec, err
}

func (s Store) ListByOwner(ctx context.Context, ownerUserID string) ([]ConnectorRecord, error) {
	rows, err := s.DB.QueryContext(ctx, selectConnectorCols+` WHERE c.owner_user_id=? ORDER BY c.connected DESC, LOWER(c.device_name) ASC, c.id ASC`, ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConnectorRecord{}
	for rows.Next() {
		rec, err := scanConnector(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

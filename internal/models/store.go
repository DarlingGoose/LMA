package models

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const preflightTokenLifetime = 5 * time.Minute
const pullReservationLifetime = 30 * time.Minute

type VerifiedCapabilityRecord struct {
	ConnectorID      string
	ModelName        string
	Digest           string
	OllamaVersion    string
	Capabilities     []string
	CapabilitySource string
	ContextLength    int
	VerifiedAt       time.Time
}

type PreflightRecord struct {
	TokenHash              []byte
	ConnectorID            string
	UserID                 string
	ModelName              string
	EstimatedDownloadBytes *int64
	DiskHeadroomBytes      int64
	DiskFit                string
	MemoryFit              string
	RequiresMemoryAck      bool
	ExpiresAt              time.Time
}

type Store struct {
	DB *sql.DB
}

func Migrate(ctx context.Context, db *sql.DB) error {
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS lma_model_capabilities (
			connector_id CHAR(36) NOT NULL,
			model_name VARCHAR(255) NOT NULL,
			digest VARCHAR(128) NOT NULL DEFAULT '',
			ollama_version VARCHAR(64) NOT NULL DEFAULT '',
			capabilities_json TEXT NOT NULL,
			capability_source VARCHAR(32) NOT NULL DEFAULT 'unknown',
			context_length INT NOT NULL DEFAULT 0,
			verified_at DATETIME(6) NOT NULL,
			PRIMARY KEY (connector_id, model_name)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`ALTER TABLE lma_model_capabilities ADD COLUMN IF NOT EXISTS context_length INT NOT NULL DEFAULT 0`,
		`CREATE TABLE IF NOT EXISTS lma_model_preflights (
			token_hash BINARY(32) PRIMARY KEY,
			connector_id CHAR(36) NOT NULL,
			user_id VARCHAR(36) NOT NULL,
			model_name VARCHAR(255) NOT NULL,
			estimated_download_bytes BIGINT NULL,
			disk_headroom_bytes BIGINT NOT NULL,
			disk_fit VARCHAR(32) NOT NULL,
			memory_fit VARCHAR(32) NOT NULL,
			requires_memory_ack TINYINT(1) NOT NULL DEFAULT 0,
			expires_at DATETIME(6) NOT NULL,
			consumed_at DATETIME(6) NULL,
			created_at DATETIME(6) NOT NULL,
			INDEX (connector_id, expires_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_pull_reservations (
			id CHAR(36) PRIMARY KEY,
			connector_id CHAR(36) NOT NULL,
			model_name VARCHAR(255) NOT NULL,
			user_id VARCHAR(36) NOT NULL,
			reserved_bytes BIGINT NOT NULL,
			expires_at DATETIME(6) NOT NULL,
			created_at DATETIME(6) NOT NULL,
			INDEX (connector_id, expires_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_user_preferences (
			user_id VARCHAR(36) PRIMARY KEY,
			preferred_connector_id CHAR(36) NOT NULL,
			updated_at DATETIME(6) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_connector_model_defaults (
			user_id VARCHAR(36) NOT NULL,
			connector_id CHAR(36) NOT NULL,
			default_model VARCHAR(255) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (user_id, connector_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_connector_model_context_settings (
			connector_id CHAR(36) NOT NULL,
			model_name VARCHAR(255) NOT NULL,
			context_mode VARCHAR(16) NOT NULL DEFAULT 'auto',
			context_max_tokens INT NOT NULL DEFAULT 0,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (connector_id, model_name)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_inference_usage (
			id CHAR(36) PRIMARY KEY,
			connector_id CHAR(36) NOT NULL,
			model_name VARCHAR(255) NOT NULL,
			actor_kind VARCHAR(32) NOT NULL,
			actor_id VARCHAR(64) NOT NULL,
			operation VARCHAR(32) NOT NULL,
			status_code INT NOT NULL,
			created_at DATETIME(6) NOT NULL,
			INDEX (connector_id, created_at),
			INDEX (actor_id, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate models: %w", err)
		}
	}
	return nil
}

func (s Store) SaveCapabilities(ctx context.Context, rec VerifiedCapabilityRecord) error {
	capsJSON, err := json.Marshal(rec.Capabilities)
	if err != nil {
		return err
	}
	if rec.VerifiedAt.IsZero() {
		rec.VerifiedAt = time.Now().UTC()
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO lma_model_capabilities
		(connector_id, model_name, digest, ollama_version, capabilities_json, capability_source, context_length, verified_at)
		VALUES (?,?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE digest=VALUES(digest), ollama_version=VALUES(ollama_version),
		  capabilities_json=VALUES(capabilities_json), capability_source=VALUES(capability_source),
		  context_length=VALUES(context_length), verified_at=VALUES(verified_at)`,
		rec.ConnectorID, rec.ModelName, rec.Digest, rec.OllamaVersion, string(capsJSON), rec.CapabilitySource, rec.ContextLength, rec.VerifiedAt.UTC(),
	)
	return err
}

func (s Store) DeleteCapabilities(ctx context.Context, connectorID, modelName string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM lma_model_capabilities WHERE connector_id=? AND model_name=?`, connectorID, modelName)
	return err
}

func (s Store) ListCapabilities(ctx context.Context, connectorID string) (map[string]VerifiedCapabilityRecord, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT model_name, digest, ollama_version, capabilities_json, capability_source, context_length, verified_at
		FROM lma_model_capabilities WHERE connector_id=?`, connectorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]VerifiedCapabilityRecord{}
	for rows.Next() {
		var rec VerifiedCapabilityRecord
		var capsJSON string
		rec.ConnectorID = connectorID
		if err := rows.Scan(&rec.ModelName, &rec.Digest, &rec.OllamaVersion, &capsJSON, &rec.CapabilitySource, &rec.ContextLength, &rec.VerifiedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(capsJSON), &rec.Capabilities)
		out[rec.ModelName] = rec
	}
	return out, rows.Err()
}

func (s Store) ActiveReservedBytes(ctx context.Context, connectorID string) (int64, error) {
	var total sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(reserved_bytes), 0) FROM lma_pull_reservations WHERE connector_id=? AND expires_at > UTC_TIMESTAMP(6)`, connectorID).Scan(&total)
	if err != nil {
		return 0, err
	}
	return total.Int64, nil
}

func (s Store) CreatePreflight(ctx context.Context, rec PreflightRecord) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	rawToken := base64.RawURLEncoding.EncodeToString(b)
	hash := sha256.Sum256([]byte(rawToken))
	var est sql.NullInt64
	if rec.EstimatedDownloadBytes != nil {
		est = sql.NullInt64{Int64: *rec.EstimatedDownloadBytes, Valid: true}
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO lma_model_preflights
		(token_hash, connector_id, user_id, model_name, estimated_download_bytes, disk_headroom_bytes,
		 disk_fit, memory_fit, requires_memory_ack, expires_at, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		hash[:], rec.ConnectorID, rec.UserID, rec.ModelName, est, rec.DiskHeadroomBytes,
		rec.DiskFit, rec.MemoryFit, rec.RequiresMemoryAck, rec.ExpiresAt.UTC(), time.Now().UTC(),
	)
	if err != nil {
		return "", err
	}
	return rawToken, nil
}

var (
	ErrInvalidPreflight  = errors.New("invalid or expired preflight token")
	ErrDiskInsufficient  = errors.New("insufficient free disk space on connector for model pull")
	ErrMemoryAckRequired = errors.New("explicit memory warning acknowledgment is required")
)

// ConsumePreflightAndReserve atomically verifies and consumes the single-use
// preflight token AND reserves disk capacity for the pull under a row lock on
// lma_connectors so concurrent pulls across API pods cannot double-spend free space.
func (s Store) ConsumePreflightAndReserve(
	ctx context.Context,
	rawToken, connectorID, userID, modelName string,
	freeDiskBytes *int64,
	ackMemoryWarning, overrideStoragePolicy bool,
) (reservationID string, err error) {
	if rawToken == "" {
		return "", ErrInvalidPreflight
	}
	hash := sha256.Sum256([]byte(rawToken))
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	// Lock the connector row to serialize concurrent pull reservations across pods.
	var lockID string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM lma_connectors WHERE id=? FOR UPDATE`, connectorID).Scan(&lockID); err != nil {
		return "", err
	}

	var pConn, pUser, pModel, diskFit, memoryFit string
	var est sql.NullInt64
	var headroom int64
	var reqMemAck int8
	var expiresAt time.Time
	var consumedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT connector_id, user_id, model_name, estimated_download_bytes, disk_headroom_bytes,
		disk_fit, memory_fit, requires_memory_ack, expires_at, consumed_at
		FROM lma_model_preflights WHERE token_hash=? FOR UPDATE`, hash[:]).Scan(
		&pConn, &pUser, &pModel, &est, &headroom, &diskFit, &memoryFit, &reqMemAck, &expiresAt, &consumedAt,
	)
	if err != nil || consumedAt.Valid || !time.Now().UTC().Before(expiresAt.UTC()) || pConn != connectorID || pUser != userID || pModel != modelName {
		return "", ErrInvalidPreflight
	}
	if reqMemAck != 0 && !ackMemoryWarning {
		return "", ErrMemoryAckRequired
	}

	// Clean expired reservations and sum active reservations for this connector.
	_, _ = tx.ExecContext(ctx, `DELETE FROM lma_pull_reservations WHERE connector_id=? AND expires_at <= UTC_TIMESTAMP(6)`, connectorID)
	var reserved int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(reserved_bytes), 0) FROM lma_pull_reservations WHERE connector_id=? AND expires_at > UTC_TIMESTAMP(6)`, connectorID).Scan(&reserved); err != nil {
		return "", err
	}

	var reserveBytes int64
	if est.Valid && est.Int64 > 0 {
		reserveBytes = est.Int64 + headroom
	}
	if !overrideStoragePolicy && est.Valid && freeDiskBytes != nil {
		if reserveBytes > (*freeDiskBytes - reserved) {
			return "", ErrDiskInsufficient
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE lma_model_preflights SET consumed_at=UTC_TIMESTAMP(6) WHERE token_hash=?`, hash[:]); err != nil {
		return "", err
	}
	resID := uuid.NewString()
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `INSERT INTO lma_pull_reservations
		(id, connector_id, model_name, user_id, reserved_bytes, expires_at, created_at)
		VALUES (?,?,?,?,?,?,?)`,
		resID, connectorID, modelName, userID, reserveBytes, now.Add(pullReservationLifetime), now,
	); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return resID, nil
}

func (s Store) ReleaseReservation(ctx context.Context, reservationID string) error {
	if reservationID == "" {
		return nil
	}
	_, err := s.DB.ExecContext(ctx, `DELETE FROM lma_pull_reservations WHERE id=?`, reservationID)
	return err
}

func (s Store) SetPreferredConnector(ctx context.Context, userID, connectorID string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO lma_user_preferences (user_id, preferred_connector_id, updated_at)
		VALUES (?,?,?) ON DUPLICATE KEY UPDATE preferred_connector_id=VALUES(preferred_connector_id), updated_at=VALUES(updated_at)`,
		userID, connectorID, time.Now().UTC(),
	)
	return err
}

func (s Store) SetDefaultModel(ctx context.Context, userID, connectorID, modelName string) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_connector_model_defaults (user_id, connector_id, default_model, updated_at)
		 VALUES (?, ?, ?, UTC_TIMESTAMP(6))
		 ON DUPLICATE KEY UPDATE default_model=VALUES(default_model), updated_at=UTC_TIMESTAMP(6)`,
		userID, connectorID, modelName,
	)
	return err
}

func (s Store) ListDefaultModels(ctx context.Context, userID string) (map[string]string, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT connector_id, default_model FROM lma_connector_model_defaults WHERE user_id=?`, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var connID, model string
		if err := rows.Scan(&connID, &model); err != nil {
			return nil, err
		}
		out[connID] = model
	}
	return out, rows.Err()
}

func (s Store) GetPreferredConnector(ctx context.Context, userID string) (string, error) {
	var id string
	err := s.DB.QueryRowContext(ctx, `SELECT preferred_connector_id FROM lma_user_preferences WHERE user_id=?`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// ModelContextSetting stores an owner-configured per-connector, per-model
// context window override. ContextMaxTokens <= 0 means use the device-recommended cap.
type ModelContextSetting struct {
	ConnectorID      string
	ModelName        string
	ContextMode      string // "auto" | "fixed"
	ContextMaxTokens int
}

func (s Store) SetModelContextSetting(ctx context.Context, connectorID, modelName, mode string, maxTokens int) error {
	if s.DB == nil {
		return nil
	}
	if maxTokens <= 0 || mode == "" || mode == "recommended" {
		_, err := s.DB.ExecContext(ctx,
			`DELETE FROM lma_connector_model_context_settings WHERE connector_id=? AND model_name=?`,
			connectorID, modelName,
		)
		return err
	}
	if mode != "fixed" {
		mode = "auto"
	}
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_connector_model_context_settings (connector_id, model_name, context_mode, context_max_tokens, updated_at)
		 VALUES (?, ?, ?, ?, UTC_TIMESTAMP(6))
		 ON DUPLICATE KEY UPDATE context_mode=VALUES(context_mode), context_max_tokens=VALUES(context_max_tokens), updated_at=UTC_TIMESTAMP(6)`,
		connectorID, modelName, mode, maxTokens,
	)
	return err
}

func (s Store) GetModelContextSetting(ctx context.Context, connectorID, modelName string) (ModelContextSetting, bool, error) {
	if s.DB == nil {
		return ModelContextSetting{}, false, nil
	}
	var out ModelContextSetting
	out.ConnectorID = connectorID
	out.ModelName = modelName
	err := s.DB.QueryRowContext(ctx,
		`SELECT context_mode, context_max_tokens FROM lma_connector_model_context_settings WHERE connector_id=? AND model_name=?`,
		connectorID, modelName,
	).Scan(&out.ContextMode, &out.ContextMaxTokens)
	if errors.Is(err, sql.ErrNoRows) {
		return ModelContextSetting{}, false, nil
	}
	if err != nil {
		return ModelContextSetting{}, false, err
	}
	return out, true, nil
}

func (s Store) ListModelContextSettings(ctx context.Context, connectorID string) (map[string]ModelContextSetting, error) {
	if s.DB == nil {
		return map[string]ModelContextSetting{}, nil
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT model_name, context_mode, context_max_tokens FROM lma_connector_model_context_settings WHERE connector_id=?`,
		connectorID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ModelContextSetting{}
	for rows.Next() {
		var rec ModelContextSetting
		rec.ConnectorID = connectorID
		if err := rows.Scan(&rec.ModelName, &rec.ContextMode, &rec.ContextMaxTokens); err != nil {
			return nil, err
		}
		out[rec.ModelName] = rec
	}
	return out, rows.Err()
}

func (s Store) RecordUsage(ctx context.Context, connectorID, modelName, actorKind, actorID, operation string, statusCode int) {
	if s.DB == nil {
		return
	}
	_, _ = s.DB.ExecContext(ctx, `INSERT INTO lma_inference_usage
		(id, connector_id, model_name, actor_kind, actor_id, operation, status_code, created_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		uuid.NewString(), connectorID, modelName, actorKind, actorID, operation, statusCode, time.Now().UTC(),
	)
}

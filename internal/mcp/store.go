package mcp

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

type RegisteredServer struct {
	ConnectorID     string
	ServerID        string
	OwnerUserID     string
	OwnerScope      string
	Name            string
	Transport       string
	ProtocolVersion string
	CatalogRevision int64
	Enabled         bool
	Healthy         bool
	LastHeartbeatAt time.Time
	LeaseExpiresAt  time.Time
	DeletedAt       *time.Time
	UpdatedAt       time.Time
	Auth            *tunnel.MCPAuthMetadata
	Tools           []RegisteredTool
	Prompts         []tunnel.MCPPromptSummary
}

type RegisteredTool struct {
	ConnectorID         string
	ServerID            string
	Name                string
	Description         string
	InputSchema         json.RawMessage
	OutputSchema        json.RawMessage
	SchemaHash          string
	SchemaVersion       int64
	RequireConfirmation bool
	ReadOnlyHint        bool
	DestructiveHint     bool
	UpdatedAt           time.Time
	InternalOnly        bool
	AppOnly             bool
}

type ToolGrant struct {
	ID                  string     `json:"id"`
	ConnectorID         string     `json:"connector_id"`
	OwnerUserID         string     `json:"owner_user_id"`
	ServerID            string     `json:"server_id"`
	ToolName            string     `json:"tool_name"`
	Scope               string     `json:"scope"`
	SchemaHash          string     `json:"schema_hash,omitempty"`
	RequireConfirmation bool       `json:"require_confirmation,omitempty"`
	ExpiresAt           *time.Time `json:"expires_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	RevokedAt           *time.Time `json:"revoked_at,omitempty"`
}

type ToolPolicy struct {
	ConnectorID         string    `json:"connector_id"`
	ServerID            string    `json:"server_id"`
	ToolName            string    `json:"tool_name"`
	Allowed             bool      `json:"allowed"`
	RequireConfirmation bool      `json:"require_confirmation"`
	MaxTimeoutMS        int       `json:"max_timeout_ms,omitempty"`
	MaxOutputBytes      int       `json:"max_output_bytes,omitempty"`
	UpdatedBy           string    `json:"updated_by,omitempty"`
	UpdatedAt           time.Time `json:"updated_at"`
}

type ToolApproval struct {
	ID            string    `json:"approval_id"`
	UserID        string    `json:"user_id"`
	ConnectorID   string    `json:"connector_id"`
	ServerID      string    `json:"server_id"`
	ToolName      string    `json:"tool_name"`
	SchemaHash    string    `json:"schema_hash"`
	ArgumentsHash string    `json:"arguments_hash"`
	ExpiresAt     time.Time `json:"expires_at"`
}

type IdempotencyRecord struct {
	ArgumentsHash string
	RequestID     string
	StatusCode    int
	ResponseJSON  []byte
}

// CallAuditRecord captures call provenance, outcome, and duration without
// recording credentials, raw tool arguments, or sensitive result bodies.
type CallAuditRecord struct {
	RequestID   string    `json:"request_id"`
	ActorUserID string    `json:"actor_user_id"`
	ConnectorID string    `json:"connector_id"`
	ServerID    string    `json:"server_id"`
	ToolName    string    `json:"tool_name"`
	Scope       string    `json:"scope"`
	Origin      string    `json:"origin"`
	Outcome     string    `json:"outcome"`
	ErrorCode   string    `json:"error_code,omitempty"`
	DurationMS  int64     `json:"duration_ms"`
	CreatedAt   time.Time `json:"created_at"`
}

type Store struct {
	DB *sql.DB
}

func Migrate(ctx context.Context, db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS lma_mcp_servers (
			connector_id CHAR(36) NOT NULL,
			server_id VARCHAR(128) NOT NULL,
			owner_user_id VARCHAR(36) NOT NULL,
			owner_scope VARCHAR(128) NOT NULL DEFAULT 'user',
			name VARCHAR(128) NOT NULL,
			transport VARCHAR(32) NOT NULL,
			protocol_version VARCHAR(32) NOT NULL DEFAULT '',
			catalog_revision BIGINT NOT NULL DEFAULT 0,
			enabled TINYINT(1) NOT NULL DEFAULT 1,
			healthy TINYINT(1) NOT NULL DEFAULT 1,
			last_heartbeat_at DATETIME(6) NOT NULL,
			lease_expires_at DATETIME(6) NOT NULL,
			deleted_at DATETIME(6) NULL,
			updated_at DATETIME(6) NOT NULL,
			auth_meta_json TEXT NULL,
			PRIMARY KEY (connector_id, server_id),
			INDEX idx_mcp_servers_owner (owner_user_id, deleted_at),
			INDEX idx_mcp_servers_lease (healthy, lease_expires_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`ALTER TABLE lma_mcp_servers ADD COLUMN IF NOT EXISTS auth_meta_json TEXT NULL`,
		`CREATE TABLE IF NOT EXISTS lma_mcp_tools (
			connector_id CHAR(36) NOT NULL,
			server_id VARCHAR(128) NOT NULL,
			tool_name VARCHAR(128) NOT NULL,
			description TEXT NOT NULL,
			input_schema LONGTEXT NOT NULL,
			output_schema LONGTEXT NOT NULL,
			schema_hash VARCHAR(64) NOT NULL,
			schema_version BIGINT NOT NULL DEFAULT 1,
			require_confirmation TINYINT(1) NOT NULL DEFAULT 0,
			read_only_hint TINYINT(1) NOT NULL DEFAULT 0,
			destructive_hint TINYINT(1) NOT NULL DEFAULT 0,
			updated_at DATETIME(6) NOT NULL,
			internal_only TINYINT(1) NOT NULL DEFAULT 0,
			app_only TINYINT(1) NOT NULL DEFAULT 0,
			PRIMARY KEY (connector_id, server_id, tool_name)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`ALTER TABLE lma_mcp_tools
 ADD COLUMN IF NOT EXISTS internal_only TINYINT(1) NOT NULL DEFAULT 0`,
		`ALTER TABLE lma_mcp_tools ADD COLUMN IF NOT EXISTS app_only TINYINT(1) NOT NULL DEFAULT 0`,
		`CREATE TABLE IF NOT EXISTS lma_mcp_grants (
			id CHAR(36) PRIMARY KEY,
			connector_id CHAR(36) NOT NULL,
			owner_user_id VARCHAR(36) NOT NULL,
			server_id VARCHAR(128) NOT NULL,
			tool_name VARCHAR(128) NOT NULL,
			scope VARCHAR(128) NOT NULL,
			schema_hash VARCHAR(64) NOT NULL DEFAULT '',
			require_confirmation TINYINT(1) NOT NULL DEFAULT 0,
			expires_at DATETIME(6) NULL,
			created_at DATETIME(6) NOT NULL,
			revoked_at DATETIME(6) NULL,
			INDEX idx_mcp_grants_lookup (connector_id, server_id, tool_name, scope, revoked_at),
			INDEX idx_mcp_grants_scope (scope, revoked_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_mcp_tool_policies (
			connector_id CHAR(36) NOT NULL,
			server_id VARCHAR(128) NOT NULL,
			tool_name VARCHAR(128) NOT NULL,
			allowed TINYINT(1) NOT NULL DEFAULT 1,
			require_confirmation TINYINT(1) NOT NULL DEFAULT 0,
			max_timeout_ms INT NOT NULL DEFAULT 0,
			max_output_bytes INT NOT NULL DEFAULT 0,
			updated_by VARCHAR(36) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (connector_id, server_id, tool_name)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_mcp_approvals (
			id CHAR(36) PRIMARY KEY,
			user_id VARCHAR(36) NOT NULL,
			connector_id CHAR(36) NOT NULL,
			server_id VARCHAR(128) NOT NULL,
			tool_name VARCHAR(128) NOT NULL,
			schema_hash VARCHAR(64) NOT NULL,
			arguments_hash VARCHAR(64) NOT NULL,
			expires_at DATETIME(6) NOT NULL,
			consumed_at DATETIME(6) NULL,
			INDEX idx_mcp_approvals_exp (expires_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_mcp_idempotency (
			user_id VARCHAR(36) NOT NULL,
			connector_id CHAR(36) NOT NULL,
			server_id VARCHAR(128) NOT NULL,
			tool_name VARCHAR(128) NOT NULL,
			idempotency_key VARCHAR(128) NOT NULL,
			arguments_hash VARCHAR(64) NOT NULL,
			request_id VARCHAR(64) NOT NULL,
			status_code INT NOT NULL,
			response_json LONGTEXT NOT NULL,
			expires_at DATETIME(6) NOT NULL,
			PRIMARY KEY (user_id, connector_id, server_id, tool_name, idempotency_key),
			INDEX idx_mcp_idem_exp (expires_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_mcp_call_audit (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			request_id VARCHAR(64) NOT NULL,
			actor_user_id VARCHAR(36) NOT NULL,
			connector_id CHAR(36) NOT NULL,
			server_id VARCHAR(128) NOT NULL,
			tool_name VARCHAR(128) NOT NULL,
			scope VARCHAR(128) NOT NULL,
			origin VARCHAR(128) NOT NULL DEFAULT 'api',
			outcome VARCHAR(32) NOT NULL,
			error_code VARCHAR(64) NOT NULL DEFAULT '',
			duration_ms BIGINT NOT NULL DEFAULT 0,
			created_at DATETIME(6) NOT NULL,
			INDEX idx_mcp_audit_actor (actor_user_id, created_at),
			INDEX idx_mcp_audit_conn (connector_id, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate mcp tables: %w", err)
		}
	}
	// Backfill prompts_json on existing installations (ignore duplicate-column error).
	_, _ = db.ExecContext(ctx, `ALTER TABLE lma_mcp_servers ADD COLUMN prompts_json MEDIUMTEXT NULL`)
	if _, err := db.ExecContext(ctx, `ALTER TABLE lma_mcp_call_audit ADD COLUMN origin VARCHAR(128) NOT NULL DEFAULT 'api'`); err != nil {
		var myErr *mysql.MySQLError
		if !errors.As(err, &myErr) || myErr.Number != 1060 {
			return fmt.Errorf("migrate mcp audit origin: %w", err)
		}
	}
	return nil
}

// SyncConnectorCatalog atomically synchronizes a connector's advertised MCP
// servers and tools into lma_mcp_servers and lma_mcp_tools, treating all
// connector-supplied text and schemas as untrusted data.
func (s Store) SyncConnectorCatalog(ctx context.Context, connectorID, ownerUserID string, caps tunnel.Capabilities, leaseExpiresAt time.Time) error {
	if s.DB == nil {
		return nil
	}
	now := time.Now().UTC()
	if caps.MCP == nil {
		return nil
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	seenServers := map[string]bool{}
	for _, srv := range caps.MCP.Servers {
		sid := SanitizeText(srv.ID, MaxServerNameBytes)
		if sid == "" {
			continue
		}
		seenServers[sid] = true
		name := SanitizeText(srv.Name, MaxServerNameBytes)
		if name == "" {
			name = sid
		}
		scope := SanitizeText(srv.OwnerScope, 128)
		if scope == "" {
			scope = "user"
		}
		transport := SanitizeText(srv.Transport, 32)
		protoVer := SanitizeText(srv.ProtocolVersion, 32)
		var authMeta sql.NullString
		if srv.Auth != nil && srv.Auth.Type != "" && srv.Auth.Type != "none" {
			if rawAuth, err := json.Marshal(srv.Auth); err == nil {
				authMeta = sql.NullString{String: string(rawAuth), Valid: true}
			}
		}
		var promptsMeta sql.NullString
		if len(srv.Prompts) > 0 {
			if rawPrompts, err := json.Marshal(srv.Prompts); err == nil {
				promptsMeta = sql.NullString{String: string(rawPrompts), Valid: true}
			}
		}

		// Preserve existing enabled flag and deleted_at if the server was explicitly deleted.
		_, err := tx.ExecContext(ctx, `INSERT INTO lma_mcp_servers
			(connector_id, server_id, owner_user_id, owner_scope, name, transport, protocol_version,
			 catalog_revision, enabled, healthy, last_heartbeat_at, lease_expires_at, updated_at, auth_meta_json, prompts_json)
			VALUES (?,?,?,?,?,?,?,?, 1, ?,?,?,?,?,?)
			ON DUPLICATE KEY UPDATE
				owner_scope=VALUES(owner_scope),
				name=VALUES(name),
				transport=VALUES(transport),
				protocol_version=VALUES(protocol_version),
				catalog_revision=VALUES(catalog_revision),
				healthy=VALUES(healthy),
				last_heartbeat_at=VALUES(last_heartbeat_at),
				lease_expires_at=VALUES(lease_expires_at),
				updated_at=VALUES(updated_at),
				auth_meta_json=VALUES(auth_meta_json),
				prompts_json=VALUES(prompts_json)`,
			connectorID, sid, ownerUserID, scope, name, transport, protoVer,
			srv.CatalogRevision, srv.Healthy, now, leaseExpiresAt.UTC(), now, authMeta, promptsMeta,
		)
		if err != nil {
			return err
		}

		// Sync tools for this server; bump schema_version if schema_hash changed.
		seenTools := map[string]bool{}
		for _, t := range srv.Tools {
			tname := SanitizeText(t.Name, MaxToolNameBytes)
			if tname == "" {
				continue
			}
			seenTools[tname] = true
			desc := SanitizeText(RedactSecrets(t.Description, nil), MaxToolDescBytes)
			inSchema := strings.TrimSpace(string(t.InputSchema))
			if inSchema == "" {
				inSchema = `{"type":"object"}`
			}
			outSchema := strings.TrimSpace(string(t.OutputSchema))
			hash := t.SchemaHash
			if hash == "" {
				hash = ComputeSchemaHash(json.RawMessage(inSchema), json.RawMessage(outSchema))
			}

			_, err := tx.ExecContext(ctx, `INSERT INTO lma_mcp_tools
				(connector_id, server_id, tool_name, description,
				 input_schema, output_schema, schema_hash, schema_version,
				 require_confirmation, read_only_hint, destructive_hint,
				 internal_only, app_only, updated_at)
				VALUES (?,?,?,?,?,?,?, 1, ?,?,?,?,?,?)
				ON DUPLICATE KEY UPDATE
					description=VALUES(description),
					input_schema=VALUES(input_schema),
					output_schema=VALUES(output_schema),
					schema_version=IF(
						schema_hash <> VALUES(schema_hash),
						schema_version + 1,
						schema_version
					),
					schema_hash=VALUES(schema_hash),
					require_confirmation=VALUES(require_confirmation),
					read_only_hint=VALUES(read_only_hint),
					destructive_hint=VALUES(destructive_hint),
					internal_only=VALUES(internal_only),
					app_only=VALUES(app_only),
					updated_at=VALUES(updated_at)`,
				connectorID, sid, tname, desc, inSchema, outSchema,
				hash, t.RequireConfirmation, t.ReadOnlyHint,
				t.DestructiveHint, t.InternalOnly, t.AppOnly, now,
			)
			if err != nil {
				return err
			}
		}

		// Remove tools that are no longer advertised by this server.
		rows, err := tx.QueryContext(ctx, `SELECT tool_name FROM lma_mcp_tools WHERE connector_id=? AND server_id=?`, connectorID, sid)
		if err != nil {
			return err
		}
		var staleTools []string
		for rows.Next() {
			var tn string
			if err := rows.Scan(&tn); err == nil && !seenTools[tn] {
				staleTools = append(staleTools, tn)
			}
		}
		rows.Close()
		for _, tn := range staleTools {
			if _, err := tx.ExecContext(ctx, `DELETE FROM lma_mcp_tools WHERE connector_id=? AND server_id=? AND tool_name=?`, connectorID, sid, tn); err != nil {
				return err
			}
		}
	}

	// Mark servers previously registered by this connector that are no longer advertised as unhealthy.
	rows, err := tx.QueryContext(ctx, `SELECT server_id FROM lma_mcp_servers WHERE connector_id=? AND deleted_at IS NULL`, connectorID)
	if err != nil {
		return err
	}
	var missing []string
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err == nil && !seenServers[sid] {
			missing = append(missing, sid)
		}
	}
	rows.Close()
	for _, sid := range missing {
		if _, err := tx.ExecContext(ctx, `UPDATE lma_mcp_servers SET healthy=0, updated_at=? WHERE connector_id=? AND server_id=?`, now, connectorID, sid); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s Store) MarkConnectorOffline(ctx context.Context, connectorID string) error {
	if s.DB == nil {
		return nil
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE lma_mcp_servers SET healthy=0, updated_at=? WHERE connector_id=?`, time.Now().UTC(), connectorID)
	return err
}

func (s Store) ExpireStaleServers(ctx context.Context) error {
	if s.DB == nil {
		return nil
	}
	now := time.Now().UTC()
	_, err := s.DB.ExecContext(ctx, `UPDATE lma_mcp_servers SET healthy=0, updated_at=? WHERE healthy=1 AND lease_expires_at <= ?`, now, now)
	return err
}

func (s Store) SetServerEnabled(ctx context.Context, connectorID, serverID, ownerUserID string, enabled bool) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE lma_mcp_servers
		SET enabled=?, updated_at=?
		WHERE connector_id=? AND server_id=? AND owner_user_id=? AND deleted_at IS NULL`,
		enabled, time.Now().UTC(), connectorID, serverID, ownerUserID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s Store) DeleteServer(ctx context.Context, connectorID, serverID, ownerUserID string) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx, `UPDATE lma_mcp_servers
		SET deleted_at=?, enabled=0, healthy=0, updated_at=?
		WHERE connector_id=? AND server_id=? AND owner_user_id=? AND deleted_at IS NULL`,
		now, now, connectorID, serverID, ownerUserID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM lma_mcp_tools WHERE connector_id=? AND server_id=?`, connectorID, serverID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s Store) ListOwnerServers(ctx context.Context, ownerUserID string) ([]RegisteredServer, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT connector_id, server_id, owner_user_id, owner_scope, name, transport,
		protocol_version, catalog_revision, enabled, healthy, last_heartbeat_at, lease_expires_at, deleted_at, updated_at, auth_meta_json, prompts_json
		FROM lma_mcp_servers
		WHERE owner_user_id=? AND deleted_at IS NULL
		ORDER BY server_id ASC`, ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []RegisteredServer
	for rows.Next() {
		srv, err := scanServer(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, srv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range list {
		tools, err := s.ListServerTools(ctx, list[i].ConnectorID, list[i].ServerID)
		if err != nil {
			return nil, err
		}
		list[i].Tools = tools
	}
	return list, nil
}

// ListGrantedServers returns non-deleted servers where the user has at least one
// active, non-revoked, non-expired grant for one of the provided scopes, filtering
// each server's tool list to ONLY the granted tools.
func (s Store) ListGrantedServers(ctx context.Context, excludeOwnerID string, scopes []string) ([]RegisteredServer, error) {
	if len(scopes) == 0 {
		return nil, nil
	}
	placeholders := strings.Repeat("?,", len(scopes))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, len(scopes)+2)
	for _, sc := range scopes {
		args = append(args, sc)
	}
	args = append(args, time.Now().UTC(), excludeOwnerID)

	rows, err := s.DB.QueryContext(ctx, fmt.Sprintf(`SELECT DISTINCT g.connector_id, g.server_id, g.tool_name
		FROM lma_mcp_grants g
		JOIN lma_mcp_servers s ON s.connector_id = g.connector_id AND s.server_id = g.server_id
		WHERE g.scope IN (%s) AND g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at > ?)
		  AND s.owner_user_id <> ? AND s.deleted_at IS NULL AND s.enabled = 1`, placeholders), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	grantedTools := map[string]map[string]bool{}
	type key struct{ cid, sid string }
	var keys []key
	for rows.Next() {
		var cid, sid, tn string
		if err := rows.Scan(&cid, &sid, &tn); err != nil {
			return nil, err
		}
		k := cid + "/" + sid
		if grantedTools[k] == nil {
			grantedTools[k] = map[string]bool{}
			keys = append(keys, key{cid: cid, sid: sid})
		}
		grantedTools[k][tn] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var out []RegisteredServer
	for _, k := range keys {
		srv, err := s.GetServer(ctx, k.cid, k.sid)
		if err != nil || srv == nil {
			continue
		}
		tools, err := s.ListServerTools(ctx, k.cid, k.sid)
		if err != nil {
			continue
		}
		allowed := grantedTools[k.cid+"/"+k.sid]
		for _, t := range tools {
			if allowed[t.Name] {
				srv.Tools = append(srv.Tools, t)
			}
		}
		if len(srv.Tools) > 0 {
			out = append(out, *srv)
		}
	}

	// Also include MCP servers from connectors shared with any shared workspace the user belongs to.
	if excludeOwnerID != "" {
		wsRows, werr := s.DB.QueryContext(ctx, `SELECT DISTINCT s.connector_id, s.server_id, d.allowed_mcp_servers_json
			FROM lma_workspace_device_shares d
			JOIN lma_workspace_members m ON m.workspace_id = d.workspace_id
			JOIN lma_mcp_servers s ON s.connector_id = d.connector_id AND s.owner_user_id = d.owner_user_id
			WHERE m.user_id = ? AND d.allow_mcp = 1 AND s.owner_user_id <> ? AND s.deleted_at IS NULL AND s.enabled = 1`,
			excludeOwnerID, excludeOwnerID)
		if werr == nil {
			defer wsRows.Close()
			seen := make(map[string]bool, len(out))
			for _, existing := range out {
				seen[existing.ConnectorID+"/"+existing.ServerID] = true
			}
			for wsRows.Next() {
				var cid, sid string
				var allowJSON sql.NullString
				if err := wsRows.Scan(&cid, &sid, &allowJSON); err != nil {
					continue
				}
				k := cid + "/" + sid
				if seen[k] {
					continue
				}
				if allowJSON.Valid && strings.TrimSpace(allowJSON.String) != "" {
					var allowList []string
					if err := json.Unmarshal([]byte(allowJSON.String), &allowList); err == nil && len(allowList) > 0 {
						permitted := false
						for _, a := range allowList {
							if strings.EqualFold(strings.TrimSpace(a), sid) {
								permitted = true
								break
							}
						}
						if !permitted {
							continue
						}
					}
				}
				srv, err := s.GetServer(ctx, cid, sid)
				if err != nil || srv == nil {
					continue
				}
				tools, err := s.ListServerTools(ctx, cid, sid)
				if err != nil || len(tools) == 0 {
					continue
				}
				// Never expose dangerous/destructive host tools (e.g. host-shell) to workspace members.
				safeTools := make([]RegisteredTool, 0, len(tools))
				for _, t := range tools {
					if t.DestructiveHint {
						continue
					}
					safeTools = append(safeTools, t)
				}
				if len(safeTools) == 0 {
					continue
				}
				srv.Tools = safeTools
				seen[k] = true
				out = append(out, *srv)
			}
		}
	}
	return out, nil
}

func (s Store) GetServer(ctx context.Context, connectorID, serverID string) (*RegisteredServer, error) {
	row := s.DB.QueryRowContext(ctx, `SELECT connector_id, server_id, owner_user_id, owner_scope, name, transport,
		protocol_version, catalog_revision, enabled, healthy, last_heartbeat_at, lease_expires_at, deleted_at, updated_at, auth_meta_json, prompts_json
		FROM lma_mcp_servers
		WHERE connector_id=? AND server_id=? AND deleted_at IS NULL`, connectorID, serverID)
	srv, err := scanServer(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &srv, nil
}

func (s Store) ListServerTools(ctx context.Context, connectorID, serverID string) ([]RegisteredTool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT connector_id, server_id, tool_name, description, input_schema, output_schema,
		schema_hash, schema_version, require_confirmation, read_only_hint, destructive_hint, internal_only, app_only, updated_at
		FROM lma_mcp_tools
		WHERE connector_id=? AND server_id=?
		ORDER BY tool_name ASC`, connectorID, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RegisteredTool
	for rows.Next() {
		t, err := scanTool(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s Store) GetTool(ctx context.Context, connectorID, serverID, toolName string) (*RegisteredTool, error) {
	row := s.DB.QueryRowContext(ctx, `SELECT connector_id, server_id, tool_name, description, input_schema, output_schema,
		schema_hash, schema_version, require_confirmation,
read_only_hint, destructive_hint, internal_only, app_only, updated_at
		FROM lma_mcp_tools
		WHERE connector_id=? AND server_id=? AND tool_name=?`, connectorID, serverID, toolName)
	t, err := scanTool(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func scanServer(scanner interface{ Scan(...any) error }) (RegisteredServer, error) {
	var srv RegisteredServer
	var enabled, healthy int8
	var del sql.NullTime
	var authMeta sql.NullString
	var promptsMeta sql.NullString
	err := scanner.Scan(
		&srv.ConnectorID, &srv.ServerID, &srv.OwnerUserID, &srv.OwnerScope, &srv.Name, &srv.Transport,
		&srv.ProtocolVersion, &srv.CatalogRevision, &enabled, &healthy, &srv.LastHeartbeatAt,
		&srv.LeaseExpiresAt, &del, &srv.UpdatedAt, &authMeta, &promptsMeta,
	)
	if err != nil {
		return RegisteredServer{}, err
	}
	srv.Enabled = enabled != 0
	srv.Healthy = healthy != 0
	if del.Valid {
		t := del.Time.UTC()
		srv.DeletedAt = &t
	}
	if authMeta.Valid && strings.TrimSpace(authMeta.String) != "" {
		var meta tunnel.MCPAuthMetadata
		if json.Unmarshal([]byte(authMeta.String), &meta) == nil && meta.Type != "" && meta.Type != "none" {
			srv.Auth = &meta
		}
	}
	if promptsMeta.Valid && strings.TrimSpace(promptsMeta.String) != "" {
		var prompts []tunnel.MCPPromptSummary
		if json.Unmarshal([]byte(promptsMeta.String), &prompts) == nil && len(prompts) > 0 {
			srv.Prompts = prompts
		}
	}
	return srv, nil
}

func scanTool(scanner interface{ Scan(...any) error }) (RegisteredTool, error) {
	var t RegisteredTool
	var inS, outS string
	var reqConf, ro, dest int8
	var internalOnly, appOnly int
	err := scanner.Scan(
		&t.ConnectorID, &t.ServerID, &t.Name, &t.Description, &inS, &outS,
		&t.SchemaHash,
		&t.SchemaVersion,
		&reqConf,
		&ro,
		&dest,
		&internalOnly,
		&appOnly,
		&t.UpdatedAt,
	)
	if err != nil {
		return RegisteredTool{}, err
	}
	t.InternalOnly = internalOnly != 0
	t.AppOnly = appOnly != 0
	t.InputSchema = json.RawMessage(inS)
	if outS != "" {
		t.OutputSchema = json.RawMessage(outS)
	}
	t.RequireConfirmation = reqConf != 0
	t.ReadOnlyHint = ro != 0
	t.DestructiveHint = dest != 0
	return t, nil
}

func (s Store) CreateGrant(ctx context.Context, g ToolGrant) (ToolGrant, error) {
	if g.ID == "" {
		g.ID = uuid.NewString()
	}
	if g.CreatedAt.IsZero() {
		g.CreatedAt = time.Now().UTC()
	}
	var exp sql.NullTime
	if g.ExpiresAt != nil {
		exp = sql.NullTime{Time: g.ExpiresAt.UTC(), Valid: true}
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO lma_mcp_grants
		(id, connector_id, owner_user_id, server_id, tool_name, scope, schema_hash, require_confirmation, expires_at, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		g.ID, g.ConnectorID, g.OwnerUserID, g.ServerID, g.ToolName, g.Scope, g.SchemaHash, g.RequireConfirmation, exp, g.CreatedAt,
	)
	if err != nil {
		return ToolGrant{}, err
	}
	return g, nil
}

func (s Store) ListGrantsByOwner(ctx context.Context, ownerUserID string) ([]ToolGrant, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, connector_id, owner_user_id, server_id, tool_name, scope, schema_hash, require_confirmation, expires_at, created_at, revoked_at
		FROM lma_mcp_grants WHERE owner_user_id=? ORDER BY created_at DESC LIMIT 200`, ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ToolGrant{}
	for rows.Next() {
		var g ToolGrant
		var reqConf int8
		var exp, rev sql.NullTime
		if err := rows.Scan(&g.ID, &g.ConnectorID, &g.OwnerUserID, &g.ServerID, &g.ToolName, &g.Scope, &g.SchemaHash, &reqConf, &exp, &g.CreatedAt, &rev); err != nil {
			return nil, err
		}
		g.RequireConfirmation = reqConf != 0
		if exp.Valid {
			t := exp.Time.UTC()
			g.ExpiresAt = &t
		}
		if rev.Valid {
			t := rev.Time.UTC()
			g.RevokedAt = &t
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s Store) RevokeGrant(ctx context.Context, grantID, ownerUserID string) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE lma_mcp_grants
		SET revoked_at=COALESCE(revoked_at, ?)
		WHERE id=? AND owner_user_id=?`,
		time.Now().UTC(), grantID, ownerUserID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s Store) FindActiveGrant(ctx context.Context, connectorID, serverID, toolName string, scopes ...string) (*ToolGrant, error) {
	if len(scopes) == 0 {
		return nil, nil
	}
	placeholders := strings.Repeat("?,", len(scopes))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, len(scopes)+4)
	args = append(args, connectorID, serverID, toolName)
	for _, sc := range scopes {
		args = append(args, sc)
	}
	args = append(args, time.Now().UTC())

	var g ToolGrant
	var reqConf int8
	var exp, rev sql.NullTime
	err := s.DB.QueryRowContext(ctx, fmt.Sprintf(`SELECT id, connector_id, owner_user_id, server_id, tool_name, scope, schema_hash, require_confirmation, expires_at, created_at, revoked_at
		FROM lma_mcp_grants
		WHERE connector_id=? AND server_id=? AND tool_name=? AND scope IN (%s) AND revoked_at IS NULL
		  AND (expires_at IS NULL OR expires_at > ?)
		ORDER BY created_at DESC LIMIT 1`, placeholders), args...,
	).Scan(&g.ID, &g.ConnectorID, &g.OwnerUserID, &g.ServerID, &g.ToolName, &g.Scope, &g.SchemaHash, &reqConf, &exp, &g.CreatedAt, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	g.RequireConfirmation = reqConf != 0
	if exp.Valid {
		t := exp.Time.UTC()
		g.ExpiresAt = &t
	}
	return &g, nil
}

func (s Store) UpsertToolPolicy(ctx context.Context, p ToolPolicy) error {
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = time.Now().UTC()
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO lma_mcp_tool_policies
		(connector_id, server_id, tool_name, allowed, require_confirmation, max_timeout_ms, max_output_bytes, updated_by, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE
			allowed=VALUES(allowed),
			require_confirmation=VALUES(require_confirmation),
			max_timeout_ms=VALUES(max_timeout_ms),
			max_output_bytes=VALUES(max_output_bytes),
			updated_by=VALUES(updated_by),
			updated_at=VALUES(updated_at)`,
		p.ConnectorID, p.ServerID, p.ToolName, p.Allowed, p.RequireConfirmation, p.MaxTimeoutMS, p.MaxOutputBytes, p.UpdatedBy, p.UpdatedAt,
	)
	return err
}

func (s Store) GetToolPolicy(ctx context.Context, connectorID, serverID, toolName string) (*ToolPolicy, error) {
	var p ToolPolicy
	var allowed, reqConf int8
	err := s.DB.QueryRowContext(ctx, `SELECT connector_id, server_id, tool_name, allowed, require_confirmation, max_timeout_ms, max_output_bytes, updated_by, updated_at
		FROM lma_mcp_tool_policies
		WHERE connector_id=? AND server_id=? AND tool_name=?`,
		connectorID, serverID, toolName,
	).Scan(&p.ConnectorID, &p.ServerID, &p.ToolName, &allowed, &reqConf, &p.MaxTimeoutMS, &p.MaxOutputBytes, &p.UpdatedBy, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.Allowed = allowed != 0
	p.RequireConfirmation = reqConf != 0
	return &p, nil
}

func (s Store) ListToolPolicies(ctx context.Context, connectorID string) (map[string]ToolPolicy, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT connector_id, server_id, tool_name, allowed, require_confirmation, max_timeout_ms, max_output_bytes, updated_by, updated_at
		FROM lma_mcp_tool_policies WHERE connector_id=?`, connectorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ToolPolicy{}
	for rows.Next() {
		var p ToolPolicy
		var allowed, reqConf int8
		if err := rows.Scan(&p.ConnectorID, &p.ServerID, &p.ToolName, &allowed, &reqConf, &p.MaxTimeoutMS, &p.MaxOutputBytes, &p.UpdatedBy, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Allowed = allowed != 0
		p.RequireConfirmation = reqConf != 0
		out[p.ServerID+"/"+p.ToolName] = p
	}
	return out, rows.Err()
}

func HashArguments(args map[string]any) string {
	if args == nil {
		args = map[string]any{}
	}
	b, _ := json.Marshal(args)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s Store) CreateApproval(ctx context.Context, a ToolApproval) (ToolApproval, error) {
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	if a.ExpiresAt.IsZero() {
		a.ExpiresAt = time.Now().UTC().Add(5 * time.Minute)
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO lma_mcp_approvals
		(id, user_id, connector_id, server_id, tool_name, schema_hash, arguments_hash, expires_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		a.ID, a.UserID, a.ConnectorID, a.ServerID, a.ToolName, a.SchemaHash, a.ArgumentsHash, a.ExpiresAt.UTC(),
	)
	if err != nil {
		return ToolApproval{}, err
	}
	return a, nil
}

func (s Store) ConsumeApproval(ctx context.Context, approvalID, userID, connectorID, serverID, toolName, schemaHash, argsHash string) (bool, error) {
	now := time.Now().UTC()
	res, err := s.DB.ExecContext(ctx, `UPDATE lma_mcp_approvals
		SET consumed_at=?
		WHERE id=? AND user_id=? AND connector_id=? AND server_id=? AND tool_name=?
		  AND schema_hash=? AND arguments_hash=? AND consumed_at IS NULL AND expires_at > ?`,
		now, approvalID, userID, connectorID, serverID, toolName, schemaHash, argsHash, now,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s Store) GetIdempotency(ctx context.Context, userID, connectorID, serverID, toolName, key string) (*IdempotencyRecord, error) {
	var rec IdempotencyRecord
	var respStr string
	err := s.DB.QueryRowContext(ctx, `SELECT arguments_hash, request_id, status_code, response_json
		FROM lma_mcp_idempotency
		WHERE user_id=? AND connector_id=? AND server_id=? AND tool_name=? AND idempotency_key=? AND expires_at > ?`,
		userID, connectorID, serverID, toolName, key, time.Now().UTC(),
	).Scan(&rec.ArgumentsHash, &rec.RequestID, &rec.StatusCode, &respStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec.ResponseJSON = []byte(respStr)
	return &rec, nil
}

func (s Store) SaveIdempotency(ctx context.Context, userID, connectorID, serverID, toolName, key string, rec IdempotencyRecord, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	exp := time.Now().UTC().Add(ttl)
	_, err := s.DB.ExecContext(ctx, `INSERT INTO lma_mcp_idempotency
		(user_id, connector_id, server_id, tool_name, idempotency_key, arguments_hash, request_id, status_code, response_json, expires_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE
			arguments_hash=VALUES(arguments_hash),
			request_id=VALUES(request_id),
			status_code=VALUES(status_code),
			response_json=VALUES(response_json),
			expires_at=VALUES(expires_at)`,
		userID, connectorID, serverID, toolName, key, rec.ArgumentsHash, rec.RequestID, rec.StatusCode, string(rec.ResponseJSON), exp,
	)
	return err
}

func (s Store) RecordCallAudit(ctx context.Context, rec CallAuditRecord) error {
	if s.DB == nil {
		return nil
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	if rec.Origin == "" {
		rec.Origin = "api"
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO lma_mcp_call_audit
		(request_id, actor_user_id, connector_id, server_id, tool_name, scope, origin, outcome, error_code, duration_ms, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		rec.RequestID, rec.ActorUserID, rec.ConnectorID, rec.ServerID, rec.ToolName,
		rec.Scope, SanitizeText(rec.Origin, 128), rec.Outcome, rec.ErrorCode, rec.DurationMS, rec.CreatedAt,
	)
	return err
}

// HasActiveGrantForConnector reports whether userID has at least one active,
// non-revoked, non-expired MCP tool grant on connectorID owned by ownerUserID.
func (s Store) HasActiveGrantForConnector(ctx context.Context, userID, ownerUserID, connectorID string) (bool, error) {
	var count int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM lma_mcp_grants
		WHERE connector_id=? AND owner_user_id=? AND scope=? AND revoked_at IS NULL
		  AND (expires_at IS NULL OR expires_at > ?)`,
		connectorID, ownerUserID, "user:"+userID, time.Now().UTC(),
	).Scan(&count)
	return count > 0, err
}

// GrantShareChecker adapts Store to authz.ShareChecker so Hub.RouteStream and
// peer pods independently verify active MCP tool grants on shared connectors.
type GrantShareChecker struct {
	Store Store
}

func (g GrantShareChecker) AllowedShare(ctx context.Context, recipientUserID, ownerUserID, connectorID string, action authz.Action, viaApp bool) (bool, error) {
	if viaApp {
		return false, nil
	}
	if action != authz.MCPRead && action != authz.MCPCall {
		return false, nil
	}
	return g.Store.HasActiveGrantForConnector(ctx, recipientUserID, ownerUserID, connectorID)
}

func (s Store) ListCallAudit(ctx context.Context, actorUserID string, limit int) ([]CallAuditRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT request_id, actor_user_id, connector_id, server_id, tool_name, scope, origin, outcome, error_code, duration_ms, created_at
		FROM lma_mcp_call_audit
		WHERE actor_user_id=?
		ORDER BY created_at DESC LIMIT ?`, actorUserID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CallAuditRecord{}
	for rows.Next() {
		var r CallAuditRecord
		if err := rows.Scan(&r.RequestID, &r.ActorUserID, &r.ConnectorID, &r.ServerID, &r.ToolName, &r.Scope, &r.Origin, &r.Outcome, &r.ErrorCode, &r.DurationMS, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

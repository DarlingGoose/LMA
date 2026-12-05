package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

type WorkspaceKind string

const (
	KindPersonal WorkspaceKind = "personal"
	KindShared   WorkspaceKind = "shared"
)

type Role string

const (
	RoleOwner  Role = "owner"
	RoleEditor Role = "editor"
	RoleViewer Role = "viewer"
)

type StorageMode string

const (
	StorageHosted StorageMode = "hosted"
	StorageLocal  StorageMode = "local"
)

type InvitationStatus string

const (
	InvitePending  InvitationStatus = "pending"
	InviteAccepted InvitationStatus = "accepted"
	InviteDeclined InvitationStatus = "declined"
	InviteRevoked  InvitationStatus = "revoked"
)

var (
	ErrNotFound            = errors.New("workspace or project not found")
	ErrForbidden           = errors.New("forbidden")
	ErrInvalidInput        = errors.New("invalid workspace or project input")
	ErrConflict            = errors.New("conflict")
	ErrPolicyUnconfirmed   = errors.New("shared local storage requires confirmed backup, deletion, and transfer policy")
	ErrMigrationUnreviewed = errors.New("storage migration requires explicit review confirmation")
)

// StoragePolicy records the explicit owner-confirmed lifecycle rules required
// before a shared project can use a local data connector.
type StoragePolicy struct {
	BackupPolicy      string     `json:"backup_policy"`
	DeletionPolicy    string     `json:"deletion_policy"`
	TransferPolicy    string     `json:"transfer_policy"`
	ConfirmedByUserID string     `json:"confirmed_by_user_id,omitempty"`
	ConfirmedAt       *time.Time `json:"confirmed_at,omitempty"`
}

func (p StoragePolicy) Complete() bool {
	return strings.TrimSpace(p.BackupPolicy) != "" &&
		strings.TrimSpace(p.DeletionPolicy) != "" &&
		strings.TrimSpace(p.TransferPolicy) != ""
}

type Workspace struct {
	ID                string        `json:"id"`
	Kind              WorkspaceKind `json:"kind"`
	Name              string        `json:"name"`
	Description       string        `json:"description,omitempty"`
	OwnerUserID       string        `json:"owner_user_id"`
	MyRole            Role          `json:"my_role,omitempty"`
	AllProjectsAccess bool          `json:"all_projects_access,omitempty"`
	ArchivedAt        *time.Time    `json:"archived_at,omitempty"`
	CreatedAt         time.Time     `json:"created_at"`
	UpdatedAt         time.Time     `json:"updated_at"`
}

type WorkspaceMember struct {
	WorkspaceID       string    `json:"workspace_id"`
	UserID            string    `json:"user_id"`
	Username          string    `json:"username,omitempty"`
	Role              Role      `json:"role"`
	AllProjectsAccess bool      `json:"all_projects_access"`
	JoinedAt          time.Time `json:"joined_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type WorkspaceInvitation struct {
	ID                string           `json:"id"`
	WorkspaceID       string           `json:"workspace_id"`
	WorkspaceName     string           `json:"workspace_name"`
	InviterUserID     string           `json:"inviter_user_id"`
	InviteeUserID     string           `json:"invitee_user_id"`
	Role              Role             `json:"role"`
	AllProjectsAccess bool             `json:"all_projects_access"`
	Status            InvitationStatus `json:"status"`
	ExpiresAt         time.Time        `json:"expires_at"`
	CreatedAt         time.Time        `json:"created_at"`
	RespondedAt       *time.Time       `json:"responded_at,omitempty"`
}

type Project struct {
	ID                   string         `json:"id"`
	WorkspaceID          string         `json:"workspace_id"`
	WorkspaceKind        WorkspaceKind  `json:"workspace_kind"`
	Name                 string         `json:"name"`
	Description          string         `json:"description,omitempty"`
	IsDefault            bool           `json:"is_default"`
	StorageMode          StorageMode    `json:"storage_mode"`
	StorageOwnerUserID   string         `json:"storage_owner_user_id"`
	StorageConnectorID   string         `json:"storage_connector_id,omitempty"`
	StoragePolicy        *StoragePolicy `json:"storage_policy,omitempty"`
	Instructions         string         `json:"instructions,omitempty"`
	InstructionsRevision int64          `json:"instructions_revision"`
	RetentionDays        *int           `json:"retention_days,omitempty"`
	DefaultModel         string         `json:"default_model,omitempty"`
	AllowedModels        []string       `json:"allowed_models,omitempty"`
	AllowedMCPServers    []string       `json:"allowed_mcp_servers,omitempty"`
	MyRole               Role           `json:"my_role,omitempty"`
	ArchivedAt           *time.Time     `json:"archived_at,omitempty"`
	CreatedAt            time.Time      `json:"created_at"`
	UpdatedAt            time.Time      `json:"updated_at"`
}

// IsModelAllowed returns true when the project has no model allowlist or model matches an entry.
func (p Project) IsModelAllowed(model string) bool {
	if len(p.AllowedModels) == 0 {
		return true
	}
	target := strings.ToLower(strings.TrimSpace(model))
	if target == "" {
		return false
	}
	for _, m := range p.AllowedModels {
		if strings.ToLower(strings.TrimSpace(m)) == target {
			return true
		}
	}
	return false
}

// IsMCPServerAllowed returns true when the project has no MCP server allowlist or serverID matches an entry.
func (p Project) IsMCPServerAllowed(serverID string) bool {
	if len(p.AllowedMCPServers) == 0 {
		return true
	}
	target := strings.ToLower(strings.TrimSpace(serverID))
	if target == "" {
		return false
	}
	for _, s := range p.AllowedMCPServers {
		if strings.ToLower(strings.TrimSpace(s)) == target {
			return true
		}
	}
	return false
}

func normalizeStringList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		clean := strings.TrimSpace(raw)
		if clean == "" || len(clean) > 255 || strings.ContainsRune(clean, 0) {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func marshalStringListJSON(list []string) sql.NullString {
	if len(list) == 0 {
		return sql.NullString{}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return sql.NullString{}
	}
	return sql.NullString{String: string(b), Valid: true}
}

func unmarshalStringListJSON(raw sql.NullString) []string {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw.String), &out); err != nil {
		return nil
	}
	return normalizeStringList(out)
}

type ProjectMember struct {
	ProjectID       string    `json:"project_id"`
	UserID          string    `json:"user_id"`
	Role            Role      `json:"role"`
	GrantedByUserID string    `json:"granted_by_user_id"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type WorkspaceAccess struct {
	Workspace         Workspace
	Role              Role
	AllProjectsAccess bool
	CanManage         bool
}

type ProjectAccess struct {
	Project     Project
	Workspace   Workspace
	Role        Role
	CanRead     bool
	CanWrite    bool
	CanManage   bool
	IsArchived  bool
	IsShared    bool
	StorageMode StorageMode
}

type Store struct {
	DB *sql.DB
}

func Migrate(ctx context.Context, db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS lma_workspaces (
			id CHAR(36) PRIMARY KEY,
			kind VARCHAR(16) NOT NULL,
			name VARCHAR(128) NOT NULL,
			description VARCHAR(512) NOT NULL DEFAULT '',
			owner_user_id VARCHAR(36) NOT NULL,
			personal_owner_key VARCHAR(36) NULL UNIQUE,
			archived_at DATETIME(6) NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			INDEX (owner_user_id, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_workspace_members (
			workspace_id CHAR(36) NOT NULL,
			user_id VARCHAR(36) NOT NULL,
			role VARCHAR(16) NOT NULL,
			all_projects_access TINYINT(1) NOT NULL DEFAULT 0,
			joined_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (workspace_id, user_id),
			INDEX (user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_workspace_invitations (
			id CHAR(36) PRIMARY KEY,
			workspace_id CHAR(36) NOT NULL,
			inviter_user_id VARCHAR(36) NOT NULL,
			invitee_user_id VARCHAR(36) NOT NULL,
			role VARCHAR(16) NOT NULL,
			all_projects_access TINYINT(1) NOT NULL DEFAULT 0,
			status VARCHAR(16) NOT NULL,
			expires_at DATETIME(6) NOT NULL,
			created_at DATETIME(6) NOT NULL,
			responded_at DATETIME(6) NULL,
			INDEX (invitee_user_id, status),
			INDEX (workspace_id, status)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_workspace_invite_links (
			id CHAR(36) PRIMARY KEY,
			workspace_id CHAR(36) NOT NULL,
			code_hash CHAR(64) NOT NULL UNIQUE,
			code_prefix VARCHAR(24) NOT NULL,
			role VARCHAR(16) NOT NULL DEFAULT 'member',
			all_projects_access TINYINT(1) NOT NULL DEFAULT 1,
			max_uses INT NOT NULL DEFAULT 1,
			used_count INT NOT NULL DEFAULT 0,
			created_by VARCHAR(36) NOT NULL,
			expires_at DATETIME(6) NULL,
			revoked_at DATETIME(6) NULL,
			created_at DATETIME(6) NOT NULL,
			INDEX (workspace_id, created_at),
			INDEX (expires_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS lma_projects (
			id CHAR(36) PRIMARY KEY,
			workspace_id CHAR(36) NOT NULL,
			name VARCHAR(128) NOT NULL,
			description VARCHAR(512) NOT NULL DEFAULT '',
			is_default TINYINT(1) NOT NULL DEFAULT 0,
			default_workspace_key CHAR(36) NULL UNIQUE,
			storage_mode VARCHAR(16) NOT NULL DEFAULT 'hosted',
			storage_owner_user_id VARCHAR(36) NOT NULL,
			storage_connector_id VARCHAR(36) NOT NULL DEFAULT '',
			storage_policy_json MEDIUMTEXT NULL,
			instructions MEDIUMTEXT NOT NULL,
			instructions_revision BIGINT NOT NULL DEFAULT 0,
			retention_days INT NULL,
			default_model VARCHAR(255) NOT NULL DEFAULT '',
			allowed_models_json MEDIUMTEXT NULL,
			allowed_mcp_servers_json MEDIUMTEXT NULL,
			archived_at DATETIME(6) NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			INDEX (workspace_id, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`ALTER TABLE lma_projects ADD COLUMN IF NOT EXISTS default_model VARCHAR(255) NOT NULL DEFAULT ''`,
		`ALTER TABLE lma_projects ADD COLUMN IF NOT EXISTS allowed_models_json MEDIUMTEXT NULL`,
		`ALTER TABLE lma_projects ADD COLUMN IF NOT EXISTS allowed_mcp_servers_json MEDIUMTEXT NULL`,
		`CREATE TABLE IF NOT EXISTS lma_project_members (
			project_id CHAR(36) NOT NULL,
			user_id VARCHAR(36) NOT NULL,
			role VARCHAR(16) NOT NULL,
			granted_by_user_id VARCHAR(36) NOT NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (project_id, user_id),
			INDEX (user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate workspace schema: %w", err)
		}
	}
	return nil
}

func isDupKey(err error) bool {
	var me *mysql.MySQLError
	return errors.As(err, &me) && me.Number == 1062
}

func validName(s string) bool {
	t := strings.TrimSpace(s)
	return len(t) >= 1 && len(t) <= 128 && !strings.ContainsRune(t, 0)
}

func validMemberRole(r Role) bool {
	return r == RoleEditor || r == RoleViewer
}

func validStorageMode(m StorageMode) bool {
	return m == StorageHosted || m == StorageLocal
}

// EnsurePersonalWorkspace idempotently creates and returns the user's private
// personal workspace and its Default project. Safe across concurrent API pods.
func (s Store) EnsurePersonalWorkspace(ctx context.Context, userID string) (Workspace, Project, error) {
	if strings.TrimSpace(userID) == "" {
		return Workspace{}, Project{}, ErrInvalidInput
	}
	now := time.Now().UTC()
	wsID := uuid.NewString()
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO lma_workspaces (id, kind, name, description, owner_user_id, personal_owner_key, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?)`,
		wsID, string(KindPersonal), "Personal", "Private personal workspace", userID, userID, now, now,
	)
	if err != nil && !isDupKey(err) {
		return Workspace{}, Project{}, err
	}

	ws, err := s.getPersonalWorkspace(ctx, userID)
	if err != nil {
		return Workspace{}, Project{}, err
	}

	// Ensure owner membership row exists.
	_, _ = s.DB.ExecContext(ctx,
		`INSERT IGNORE INTO lma_workspace_members (workspace_id, user_id, role, all_projects_access, joined_at, updated_at)
		 VALUES (?,?,?,?,?,?)`,
		ws.ID, userID, string(RoleOwner), 1, now, now,
	)

	// Ensure Default project exists in the personal workspace.
	projID := uuid.NewString()
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO lma_projects (id, workspace_id, name, description, is_default, default_workspace_key, storage_mode, storage_owner_user_id, storage_connector_id, instructions, instructions_revision, created_at, updated_at)
		 VALUES (?,?,?,?,1,?,?,?,?,?,0,?,?)`,
		projID, ws.ID, "Default", "Default personal project", ws.ID, string(StorageHosted), userID, "", "", now, now,
	)
	if err != nil && !isDupKey(err) {
		return Workspace{}, Project{}, err
	}

	proj, err := s.getDefaultProject(ctx, ws.ID)
	if err != nil {
		return Workspace{}, Project{}, err
	}
	proj.WorkspaceKind = ws.Kind
	proj.MyRole = RoleOwner
	ws.MyRole = RoleOwner
	ws.AllProjectsAccess = true
	return ws, proj, nil
}

func (s Store) getPersonalWorkspace(ctx context.Context, userID string) (Workspace, error) {
	row := s.DB.QueryRowContext(ctx,
		`SELECT id, kind, name, description, owner_user_id, archived_at, created_at, updated_at
		 FROM lma_workspaces WHERE personal_owner_key = ?`,
		userID,
	)
	return scanWorkspace(row)
}

func (s Store) getDefaultProject(ctx context.Context, workspaceID string) (Project, error) {
	row := s.DB.QueryRowContext(ctx,
		`SELECT p.id, p.workspace_id, w.kind, p.name, p.description, p.is_default, p.storage_mode, p.storage_owner_user_id,
		        p.storage_connector_id, p.storage_policy_json, p.instructions, p.instructions_revision, p.retention_days,
		        p.default_model, p.allowed_models_json, p.allowed_mcp_servers_json,
		        p.archived_at, p.created_at, p.updated_at
		 FROM lma_projects p
		 JOIN lma_workspaces w ON w.id = p.workspace_id
		 WHERE p.default_workspace_key = ?`,
		workspaceID,
	)
	return scanProject(row)
}

func (s Store) GetWorkspace(ctx context.Context, workspaceID string) (Workspace, error) {
	row := s.DB.QueryRowContext(ctx,
		`SELECT id, kind, name, description, owner_user_id, archived_at, created_at, updated_at
		 FROM lma_workspaces WHERE id = ?`,
		workspaceID,
	)
	return scanWorkspace(row)
}

func (s Store) GetProject(ctx context.Context, projectID string) (Project, error) {
	row := s.DB.QueryRowContext(ctx,
		`SELECT p.id, p.workspace_id, w.kind, p.name, p.description, p.is_default, p.storage_mode, p.storage_owner_user_id,
		        p.storage_connector_id, p.storage_policy_json, p.instructions, p.instructions_revision, p.retention_days,
		        p.default_model, p.allowed_models_json, p.allowed_mcp_servers_json,
		        p.archived_at, p.created_at, p.updated_at
		 FROM lma_projects p
		 JOIN lma_workspaces w ON w.id = p.workspace_id
		 WHERE p.id = ?`,
		projectID,
	)
	return scanProject(row)
}

func (s Store) CreateSharedWorkspace(ctx context.Context, ownerUserID, name, description string) (Workspace, error) {
	if strings.TrimSpace(ownerUserID) == "" || !validName(name) || len(description) > 512 {
		return Workspace{}, ErrInvalidInput
	}
	now := time.Now().UTC()
	ws := Workspace{
		ID:                uuid.NewString(),
		Kind:              KindShared,
		Name:              strings.TrimSpace(name),
		Description:       strings.TrimSpace(description),
		OwnerUserID:       ownerUserID,
		MyRole:            RoleOwner,
		AllProjectsAccess: true,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Workspace{}, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO lma_workspaces (id, kind, name, description, owner_user_id, personal_owner_key, created_at, updated_at)
		 VALUES (?,?,?,?,?,NULL,?,?)`,
		ws.ID, string(ws.Kind), ws.Name, ws.Description, ws.OwnerUserID, now, now,
	); err != nil {
		return Workspace{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO lma_workspace_members (workspace_id, user_id, role, all_projects_access, joined_at, updated_at)
		 VALUES (?,?,?,?,?,?)`,
		ws.ID, ownerUserID, string(RoleOwner), 1, now, now,
	); err != nil {
		return Workspace{}, err
	}
	if err := tx.Commit(); err != nil {
		return Workspace{}, err
	}
	return ws, nil
}

func (s Store) UpdateWorkspace(ctx context.Context, workspaceID, actorUserID string, name, description *string, archive *bool) (Workspace, error) {
	acc, err := s.CheckWorkspaceAccess(ctx, actorUserID, workspaceID)
	if err != nil {
		return Workspace{}, err
	}
	if !acc.CanManage {
		return Workspace{}, ErrForbidden
	}
	ws := acc.Workspace
	if name != nil {
		if !validName(*name) {
			return Workspace{}, ErrInvalidInput
		}
		ws.Name = strings.TrimSpace(*name)
	}
	if description != nil {
		if len(*description) > 512 {
			return Workspace{}, ErrInvalidInput
		}
		ws.Description = strings.TrimSpace(*description)
	}
	if archive != nil {
		if ws.Kind == KindPersonal && *archive {
			return Workspace{}, fmt.Errorf("%w: personal workspace cannot be archived", ErrInvalidInput)
		}
		if *archive {
			t := time.Now().UTC()
			ws.ArchivedAt = &t
		} else {
			ws.ArchivedAt = nil
		}
	}
	ws.UpdatedAt = time.Now().UTC()
	_, err = s.DB.ExecContext(ctx,
		`UPDATE lma_workspaces SET name=?, description=?, archived_at=?, updated_at=? WHERE id=?`,
		ws.Name, ws.Description, ws.ArchivedAt, ws.UpdatedAt, ws.ID,
	)
	if err != nil {
		return Workspace{}, err
	}
	ws.MyRole = acc.Role
	ws.AllProjectsAccess = acc.AllProjectsAccess
	return ws, nil
}

func (s Store) ListWorkspacesForUser(ctx context.Context, userID string) ([]Workspace, error) {
	if _, _, err := s.EnsurePersonalWorkspace(ctx, userID); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT w.id, w.kind, w.name, w.description, w.owner_user_id, w.archived_at, w.created_at, w.updated_at,
		        m.role, m.all_projects_access
		 FROM lma_workspaces w
		 JOIN lma_workspace_members m ON m.workspace_id = w.id
		 WHERE m.user_id = ?
		 ORDER BY (w.kind = 'personal') DESC, w.created_at ASC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workspace
	for rows.Next() {
		var w Workspace
		var kindStr, roleStr string
		var archived sql.NullTime
		var allProj int
		if err := rows.Scan(&w.ID, &kindStr, &w.Name, &w.Description, &w.OwnerUserID, &archived, &w.CreatedAt, &w.UpdatedAt, &roleStr, &allProj); err != nil {
			return nil, err
		}
		w.Kind = WorkspaceKind(kindStr)
		w.MyRole = Role(roleStr)
		w.AllProjectsAccess = allProj != 0
		if archived.Valid {
			t := archived.Time
			w.ArchivedAt = &t
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s Store) CheckWorkspaceAccess(ctx context.Context, userID, workspaceID string) (WorkspaceAccess, error) {
	ws, err := s.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return WorkspaceAccess{}, err
	}
	var roleStr string
	var allProj int
	err = s.DB.QueryRowContext(ctx,
		`SELECT role, all_projects_access FROM lma_workspace_members WHERE workspace_id=? AND user_id=?`,
		workspaceID, userID,
	).Scan(&roleStr, &allProj)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkspaceAccess{}, ErrForbidden
	}
	if err != nil {
		return WorkspaceAccess{}, err
	}
	role := Role(roleStr)
	ws.MyRole = role
	ws.AllProjectsAccess = allProj != 0
	return WorkspaceAccess{
		Workspace:         ws,
		Role:              role,
		AllProjectsAccess: allProj != 0,
		CanManage:         role == RoleOwner,
	}, nil
}

// CreateInvitation creates a pending invitation to a shared workspace.
// Personal workspaces never accept invitations.
func (s Store) CreateInvitation(ctx context.Context, workspaceID, inviterUserID, inviteeUserID string, role Role, allProjectsAccess bool, ttl time.Duration) (WorkspaceInvitation, error) {
	if !validMemberRole(role) || strings.TrimSpace(inviteeUserID) == "" || inviteeUserID == inviterUserID {
		return WorkspaceInvitation{}, ErrInvalidInput
	}
	acc, err := s.CheckWorkspaceAccess(ctx, inviterUserID, workspaceID)
	if err != nil {
		return WorkspaceInvitation{}, err
	}
	if !acc.CanManage {
		return WorkspaceInvitation{}, ErrForbidden
	}
	if acc.Workspace.Kind == KindPersonal {
		return WorkspaceInvitation{}, fmt.Errorf("%w: cannot invite members to a personal workspace", ErrForbidden)
	}
	if acc.Workspace.ArchivedAt != nil {
		return WorkspaceInvitation{}, fmt.Errorf("%w: workspace is archived", ErrConflict)
	}
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	now := time.Now().UTC()
	inv := WorkspaceInvitation{
		ID:                uuid.NewString(),
		WorkspaceID:       workspaceID,
		WorkspaceName:     acc.Workspace.Name,
		InviterUserID:     inviterUserID,
		InviteeUserID:     inviteeUserID,
		Role:              role,
		AllProjectsAccess: allProjectsAccess,
		Status:            InvitePending,
		ExpiresAt:         now.Add(ttl),
		CreatedAt:         now,
	}
	allFlag := 0
	if allProjectsAccess {
		allFlag = 1
	}
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO lma_workspace_invitations (id, workspace_id, inviter_user_id, invitee_user_id, role, all_projects_access, status, expires_at, created_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		inv.ID, inv.WorkspaceID, inv.InviterUserID, inv.InviteeUserID, string(inv.Role), allFlag, string(inv.Status), inv.ExpiresAt, inv.CreatedAt,
	)
	if err != nil {
		return WorkspaceInvitation{}, err
	}
	return inv, nil
}

// ListInvitationsForUser returns pending invitations for the invitee, exposing
// only safe workspace metadata (never projects, members, or content).
func (s Store) ListInvitationsForUser(ctx context.Context, inviteeUserID string) ([]WorkspaceInvitation, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT i.id, i.workspace_id, w.name, i.inviter_user_id, i.invitee_user_id, i.role, i.all_projects_access, i.status, i.expires_at, i.created_at, i.responded_at
		 FROM lma_workspace_invitations i
		 JOIN lma_workspaces w ON w.id = i.workspace_id
		 WHERE i.invitee_user_id = ? AND i.status = 'pending' AND i.expires_at > ?
		 ORDER BY i.created_at DESC`,
		inviteeUserID, time.Now().UTC(),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkspaceInvitation
	for rows.Next() {
		inv, err := scanInvitation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (s Store) RespondInvitation(ctx context.Context, workspaceID, invitationID, inviteeUserID string, accept bool) (WorkspaceInvitation, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return WorkspaceInvitation{}, err
	}
	defer tx.Rollback()

	row := tx.QueryRowContext(ctx,
		`SELECT i.id, i.workspace_id, w.name, i.inviter_user_id, i.invitee_user_id, i.role, i.all_projects_access, i.status, i.expires_at, i.created_at, i.responded_at
		 FROM lma_workspace_invitations i
		 JOIN lma_workspaces w ON w.id = i.workspace_id
		 WHERE i.id = ? AND i.workspace_id = ? FOR UPDATE`,
		invitationID, workspaceID,
	)
	inv, err := scanInvitation(row)
	if err != nil {
		return WorkspaceInvitation{}, err
	}
	if inv.InviteeUserID != inviteeUserID {
		return WorkspaceInvitation{}, ErrForbidden
	}
	if inv.Status != InvitePending {
		return WorkspaceInvitation{}, fmt.Errorf("%w: invitation is no longer pending", ErrConflict)
	}
	now := time.Now().UTC()
	if now.After(inv.ExpiresAt) {
		return WorkspaceInvitation{}, fmt.Errorf("%w: invitation has expired", ErrConflict)
	}
	newStatus := InviteDeclined
	if accept {
		newStatus = InviteAccepted
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE lma_workspace_invitations SET status=?, responded_at=? WHERE id=?`,
		string(newStatus), now, inv.ID,
	); err != nil {
		return WorkspaceInvitation{}, err
	}
	if accept {
		allFlag := 0
		if inv.AllProjectsAccess {
			allFlag = 1
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO lma_workspace_members (workspace_id, user_id, role, all_projects_access, joined_at, updated_at)
			 VALUES (?,?,?,?,?,?)
			 ON DUPLICATE KEY UPDATE role=VALUES(role), all_projects_access=VALUES(all_projects_access), updated_at=VALUES(updated_at)`,
			inv.WorkspaceID, inviteeUserID, string(inv.Role), allFlag, now, now,
		); err != nil {
			return WorkspaceInvitation{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return WorkspaceInvitation{}, err
	}
	inv.Status = newStatus
	inv.RespondedAt = &now
	return inv, nil
}

func (s Store) ListWorkspaceMembers(ctx context.Context, workspaceID, actorUserID string) ([]WorkspaceMember, error) {
	if _, err := s.CheckWorkspaceAccess(ctx, actorUserID, workspaceID); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT workspace_id, user_id, role, all_projects_access, joined_at, updated_at
		 FROM lma_workspace_members WHERE workspace_id=? ORDER BY joined_at ASC`,
		workspaceID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkspaceMember
	for rows.Next() {
		var m WorkspaceMember
		var roleStr string
		var allProj int
		if err := rows.Scan(&m.WorkspaceID, &m.UserID, &roleStr, &allProj, &m.JoinedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		m.Role = Role(roleStr)
		m.AllProjectsAccess = allProj != 0
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s Store) UpdateWorkspaceMember(ctx context.Context, workspaceID, actorUserID, targetUserID string, role Role, allProjectsAccess bool) (WorkspaceMember, error) {
	if !validMemberRole(role) {
		return WorkspaceMember{}, ErrInvalidInput
	}
	acc, err := s.CheckWorkspaceAccess(ctx, actorUserID, workspaceID)
	if err != nil {
		return WorkspaceMember{}, err
	}
	if !acc.CanManage {
		return WorkspaceMember{}, ErrForbidden
	}
	if acc.Workspace.OwnerUserID == targetUserID {
		return WorkspaceMember{}, fmt.Errorf("%w: cannot demote workspace owner", ErrConflict)
	}
	now := time.Now().UTC()
	allFlag := 0
	if allProjectsAccess {
		allFlag = 1
	}
	res, err := s.DB.ExecContext(ctx,
		`UPDATE lma_workspace_members SET role=?, all_projects_access=?, updated_at=? WHERE workspace_id=? AND user_id=?`,
		string(role), allFlag, now, workspaceID, targetUserID,
	)
	if err != nil {
		return WorkspaceMember{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return WorkspaceMember{}, ErrNotFound
	}
	return WorkspaceMember{
		WorkspaceID:       workspaceID,
		UserID:            targetUserID,
		Role:              role,
		AllProjectsAccess: allProjectsAccess,
		UpdatedAt:         now,
	}, nil
}

// RemoveWorkspaceMember removes a member from a workspace and immediately
// revokes all explicit project memberships in that workspace.
func (s Store) RemoveWorkspaceMember(ctx context.Context, workspaceID, actorUserID, targetUserID string) error {
	acc, err := s.CheckWorkspaceAccess(ctx, actorUserID, workspaceID)
	if err != nil {
		return err
	}
	if !acc.CanManage && actorUserID != targetUserID {
		return ErrForbidden
	}
	if acc.Workspace.OwnerUserID == targetUserID {
		return fmt.Errorf("%w: cannot remove workspace owner", ErrConflict)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`DELETE pm FROM lma_project_members pm
		 JOIN lma_projects p ON p.id = pm.project_id
		 WHERE p.workspace_id = ? AND pm.user_id = ?`,
		workspaceID, targetUserID,
	); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`DELETE FROM lma_workspace_members WHERE workspace_id=? AND user_id=?`,
		workspaceID, targetUserID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

type CreateProjectInput struct {
	WorkspaceID        string
	ActorUserID        string
	Name               string
	Description        string
	StorageMode        StorageMode
	StorageConnectorID string
	StoragePolicy      *StoragePolicy
	Instructions       string
	RetentionDays      *int
	DefaultModel       string
	AllowedModels      []string
	AllowedMCPServers  []string
}

func (s Store) CreateProject(ctx context.Context, in CreateProjectInput) (Project, error) {
	if !validName(in.Name) || len(in.Description) > 512 {
		return Project{}, ErrInvalidInput
	}
	if err := ValidateInstructions(in.Instructions); err != nil {
		return Project{}, err
	}
	if in.RetentionDays != nil && (*in.RetentionDays < 1 || *in.RetentionDays > 3650) {
		return Project{}, ErrInvalidInput
	}
	acc, err := s.CheckWorkspaceAccess(ctx, in.ActorUserID, in.WorkspaceID)
	if err != nil {
		return Project{}, err
	}
	if !acc.CanManage {
		return Project{}, ErrForbidden
	}
	if acc.Workspace.ArchivedAt != nil {
		return Project{}, fmt.Errorf("%w: workspace is archived", ErrConflict)
	}
	mode := in.StorageMode
	if mode == "" {
		mode = StorageHosted
	}
	if !validStorageMode(mode) {
		return Project{}, ErrInvalidInput
	}
	connID := strings.TrimSpace(in.StorageConnectorID)
	var policyJSON sql.NullString
	var confirmedPolicy *StoragePolicy
	now := time.Now().UTC()
	if mode == StorageLocal {
		if connID == "" {
			return Project{}, fmt.Errorf("%w: storage_connector_id is required for local storage", ErrInvalidInput)
		}
		if acc.Workspace.Kind == KindShared {
			if in.StoragePolicy == nil || !in.StoragePolicy.Complete() {
				return Project{}, ErrPolicyUnconfirmed
			}
			cp := *in.StoragePolicy
			cp.ConfirmedByUserID = in.ActorUserID
			cp.ConfirmedAt = &now
			confirmedPolicy = &cp
			b, _ := json.Marshal(cp)
			policyJSON = sql.NullString{String: string(b), Valid: true}
		} else if in.StoragePolicy != nil {
			cp := *in.StoragePolicy
			cp.ConfirmedByUserID = in.ActorUserID
			cp.ConfirmedAt = &now
			confirmedPolicy = &cp
			b, _ := json.Marshal(cp)
			policyJSON = sql.NullString{String: string(b), Valid: true}
		}
	} else {
		connID = ""
	}

	var instrRev int64
	if strings.TrimSpace(in.Instructions) != "" {
		instrRev = 1
	}
	defModel := strings.TrimSpace(in.DefaultModel)
	if len(defModel) > 255 || strings.ContainsRune(defModel, 0) {
		return Project{}, ErrInvalidInput
	}
	allowedModels := normalizeStringList(in.AllowedModels)
	allowedMCP := normalizeStringList(in.AllowedMCPServers)
	proj := Project{
		ID:                   uuid.NewString(),
		WorkspaceID:          in.WorkspaceID,
		WorkspaceKind:        acc.Workspace.Kind,
		Name:                 strings.TrimSpace(in.Name),
		Description:          strings.TrimSpace(in.Description),
		IsDefault:            false,
		StorageMode:          mode,
		StorageOwnerUserID:   acc.Workspace.OwnerUserID,
		StorageConnectorID:   connID,
		StoragePolicy:        confirmedPolicy,
		Instructions:         in.Instructions,
		InstructionsRevision: instrRev,
		RetentionDays:        in.RetentionDays,
		DefaultModel:         defModel,
		AllowedModels:        allowedModels,
		AllowedMCPServers:    allowedMCP,
		MyRole:               RoleOwner,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	if defModel != "" && !proj.IsModelAllowed(defModel) {
		return Project{}, fmt.Errorf("%w: default_model must be in allowed_models", ErrInvalidInput)
	}
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO lma_projects (id, workspace_id, name, description, is_default, default_workspace_key, storage_mode, storage_owner_user_id, storage_connector_id, storage_policy_json, instructions, instructions_revision, retention_days, default_model, allowed_models_json, allowed_mcp_servers_json, created_at, updated_at)
		 VALUES (?,?,?,?,0,NULL,?,?,?,?,?,?,?,?,?,?,?,?)`,
		proj.ID, proj.WorkspaceID, proj.Name, proj.Description, string(proj.StorageMode),
		proj.StorageOwnerUserID, proj.StorageConnectorID, policyJSON,
		proj.Instructions, proj.InstructionsRevision, proj.RetentionDays,
		proj.DefaultModel, marshalStringListJSON(proj.AllowedModels), marshalStringListJSON(proj.AllowedMCPServers),
		now, now,
	)
	if err != nil {
		return Project{}, err
	}
	return proj, nil
}

// CheckProjectAccess verifies whether userID can access projectID and returns
// the effective role and storage metadata.
// Access rules:
//   - Personal workspace: owner only.
//   - Shared workspace: workspace owner -> RoleOwner; active workspace member with
//     explicit lma_project_members row -> that project role; active workspace member
//     with all_projects_access -> workspace role.
//   - Workspace membership without all_projects_access and without an explicit
//     project membership row is denied.
func (s Store) CheckProjectAccess(ctx context.Context, userID, projectID string) (ProjectAccess, error) {
	proj, err := s.GetProject(ctx, projectID)
	if err != nil {
		return ProjectAccess{}, err
	}
	wsAcc, err := s.CheckWorkspaceAccess(ctx, userID, proj.WorkspaceID)
	if err != nil {
		return ProjectAccess{}, err
	}
	if wsAcc.Workspace.Kind == KindPersonal {
		if wsAcc.Workspace.OwnerUserID != userID {
			return ProjectAccess{}, ErrForbidden
		}
		proj.MyRole = RoleOwner
		return ProjectAccess{
			Project:     proj,
			Workspace:   wsAcc.Workspace,
			Role:        RoleOwner,
			CanRead:     true,
			CanWrite:    proj.ArchivedAt == nil,
			CanManage:   true,
			IsArchived:  proj.ArchivedAt != nil,
			IsShared:    false,
			StorageMode: proj.StorageMode,
		}, nil
	}

	if wsAcc.Role == RoleOwner {
		proj.MyRole = RoleOwner
		return ProjectAccess{
			Project:     proj,
			Workspace:   wsAcc.Workspace,
			Role:        RoleOwner,
			CanRead:     true,
			CanWrite:    proj.ArchivedAt == nil && wsAcc.Workspace.ArchivedAt == nil,
			CanManage:   true,
			IsArchived:  proj.ArchivedAt != nil || wsAcc.Workspace.ArchivedAt != nil,
			IsShared:    true,
			StorageMode: proj.StorageMode,
		}, nil
	}

	// Check explicit project membership first.
	var projRoleStr string
	err = s.DB.QueryRowContext(ctx,
		`SELECT role FROM lma_project_members WHERE project_id=? AND user_id=?`,
		projectID, userID,
	).Scan(&projRoleStr)
	var effectiveRole Role
	if err == nil {
		effectiveRole = Role(projRoleStr)
	} else if errors.Is(err, sql.ErrNoRows) {
		if !wsAcc.AllProjectsAccess {
			return ProjectAccess{}, ErrForbidden
		}
		effectiveRole = wsAcc.Role
	} else {
		return ProjectAccess{}, err
	}

	proj.MyRole = effectiveRole
	isArchived := proj.ArchivedAt != nil || wsAcc.Workspace.ArchivedAt != nil
	return ProjectAccess{
		Project:     proj,
		Workspace:   wsAcc.Workspace,
		Role:        effectiveRole,
		CanRead:     true,
		CanWrite:    effectiveRole == RoleEditor && !isArchived,
		CanManage:   false,
		IsArchived:  isArchived,
		IsShared:    true,
		StorageMode: proj.StorageMode,
	}, nil
}

func (s Store) ListProjectsForWorkspace(ctx context.Context, workspaceID, userID string) ([]Project, error) {
	wsAcc, err := s.CheckWorkspaceAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	var rows *sql.Rows
	if wsAcc.Role == RoleOwner || wsAcc.AllProjectsAccess {
		rows, err = s.DB.QueryContext(ctx,
			`SELECT p.id, p.workspace_id, w.kind, p.name, p.description, p.is_default, p.storage_mode, p.storage_owner_user_id,
			        p.storage_connector_id, p.storage_policy_json, p.instructions, p.instructions_revision, p.retention_days,
			        p.default_model, p.allowed_models_json, p.allowed_mcp_servers_json,
			        p.archived_at, p.created_at, p.updated_at, COALESCE(pm.role, ?) AS eff_role
			 FROM lma_projects p
			 JOIN lma_workspaces w ON w.id = p.workspace_id
			 LEFT JOIN lma_project_members pm ON pm.project_id = p.id AND pm.user_id = ?
			 WHERE p.workspace_id = ?
			 ORDER BY p.is_default DESC, p.created_at ASC`,
			string(wsAcc.Role), userID, workspaceID,
		)
	} else {
		rows, err = s.DB.QueryContext(ctx,
			`SELECT p.id, p.workspace_id, w.kind, p.name, p.description, p.is_default, p.storage_mode, p.storage_owner_user_id,
			        p.storage_connector_id, p.storage_policy_json, p.instructions, p.instructions_revision, p.retention_days,
			        p.default_model, p.allowed_models_json, p.allowed_mcp_servers_json,
			        p.archived_at, p.created_at, p.updated_at, pm.role AS eff_role
			 FROM lma_projects p
			 JOIN lma_workspaces w ON w.id = p.workspace_id
			 JOIN lma_project_members pm ON pm.project_id = p.id AND pm.user_id = ?
			 WHERE p.workspace_id = ?
			 ORDER BY p.is_default DESC, p.created_at ASC`,
			userID, workspaceID,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		p, err := scanProjectWithRole(rows)
		if err != nil {
			return nil, err
		}
		if wsAcc.Role == RoleOwner {
			p.MyRole = RoleOwner
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s Store) ListAllProjectsForUser(ctx context.Context, userID string) ([]Project, error) {
	workspaces, err := s.ListWorkspacesForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	var all []Project
	for _, ws := range workspaces {
		projs, err := s.ListProjectsForWorkspace(ctx, ws.ID, userID)
		if err != nil {
			return nil, err
		}
		all = append(all, projs...)
	}
	return all, nil
}

type UpdateProjectInput struct {
	ProjectID         string
	ActorUserID       string
	Name              *string
	Description       *string
	Instructions      *string
	RetentionDays     *int
	DefaultModel      *string
	AllowedModels     *[]string
	AllowedMCPServers *[]string
	Archive           *bool
}

func (s Store) UpdateProject(ctx context.Context, in UpdateProjectInput) (Project, error) {
	acc, err := s.CheckProjectAccess(ctx, in.ActorUserID, in.ProjectID)
	if err != nil {
		return Project{}, err
	}
	if !acc.CanWrite && !acc.CanManage {
		return Project{}, ErrForbidden
	}
	p := acc.Project
	if in.Name != nil {
		if !acc.CanManage {
			return Project{}, ErrForbidden
		}
		if !validName(*in.Name) {
			return Project{}, ErrInvalidInput
		}
		p.Name = strings.TrimSpace(*in.Name)
	}
	if in.Description != nil {
		if !acc.CanManage {
			return Project{}, ErrForbidden
		}
		if len(*in.Description) > 512 {
			return Project{}, ErrInvalidInput
		}
		p.Description = strings.TrimSpace(*in.Description)
	}
	if in.Instructions != nil {
		if err := ValidateInstructions(*in.Instructions); err != nil {
			return Project{}, err
		}
		if *in.Instructions != p.Instructions {
			p.Instructions = *in.Instructions
			p.InstructionsRevision++
		}
	}
	if in.RetentionDays != nil {
		if !acc.CanManage {
			return Project{}, ErrForbidden
		}
		if *in.RetentionDays < 1 || *in.RetentionDays > 3650 {
			return Project{}, ErrInvalidInput
		}
		p.RetentionDays = in.RetentionDays
	}
	if in.AllowedModels != nil {
		if !acc.CanManage {
			return Project{}, ErrForbidden
		}
		p.AllowedModels = normalizeStringList(*in.AllowedModels)
		if in.DefaultModel == nil && p.DefaultModel != "" && !p.IsModelAllowed(p.DefaultModel) {
			p.DefaultModel = ""
		}
	}
	if in.AllowedMCPServers != nil {
		if !acc.CanManage {
			return Project{}, ErrForbidden
		}
		p.AllowedMCPServers = normalizeStringList(*in.AllowedMCPServers)
	}
	if in.DefaultModel != nil {
		dm := strings.TrimSpace(*in.DefaultModel)
		if len(dm) > 255 || strings.ContainsRune(dm, 0) {
			return Project{}, ErrInvalidInput
		}
		if dm != "" && !p.IsModelAllowed(dm) {
			return Project{}, fmt.Errorf("%w: default_model must be in allowed_models", ErrInvalidInput)
		}
		p.DefaultModel = dm
	}
	if in.Archive != nil {
		if !acc.CanManage {
			return Project{}, ErrForbidden
		}
		if p.IsDefault && *in.Archive {
			return Project{}, fmt.Errorf("%w: default project cannot be archived", ErrInvalidInput)
		}
		if *in.Archive {
			t := time.Now().UTC()
			p.ArchivedAt = &t
		} else {
			p.ArchivedAt = nil
		}
	}
	p.UpdatedAt = time.Now().UTC()
	_, err = s.DB.ExecContext(ctx,
		`UPDATE lma_projects SET name=?, description=?, instructions=?, instructions_revision=?, retention_days=?, default_model=?, allowed_models_json=?, allowed_mcp_servers_json=?, archived_at=?, updated_at=? WHERE id=?`,
		p.Name, p.Description, p.Instructions, p.InstructionsRevision, p.RetentionDays,
		p.DefaultModel, marshalStringListJSON(p.AllowedModels), marshalStringListJSON(p.AllowedMCPServers),
		p.ArchivedAt, p.UpdatedAt, p.ID,
	)
	if err != nil {
		return Project{}, err
	}
	return p, nil
}

// MoveProject moves a non-default project to another workspace owned by the
// same actor without silently changing its storage binding.
func (s Store) MoveProject(ctx context.Context, projectID, actorUserID, targetWorkspaceID string) (Project, error) {
	acc, err := s.CheckProjectAccess(ctx, actorUserID, projectID)
	if err != nil {
		return Project{}, err
	}
	if !acc.CanManage {
		return Project{}, ErrForbidden
	}
	if acc.Project.IsDefault {
		return Project{}, fmt.Errorf("%w: default project cannot be moved", ErrInvalidInput)
	}
	targetAcc, err := s.CheckWorkspaceAccess(ctx, actorUserID, targetWorkspaceID)
	if err != nil {
		return Project{}, err
	}
	if !targetAcc.CanManage {
		return Project{}, ErrForbidden
	}
	if targetAcc.Workspace.ArchivedAt != nil {
		return Project{}, fmt.Errorf("%w: target workspace is archived", ErrConflict)
	}
	if acc.Project.StorageMode == StorageLocal && targetAcc.Workspace.Kind == KindShared {
		if acc.Project.StoragePolicy == nil || !acc.Project.StoragePolicy.Complete() {
			return Project{}, ErrPolicyUnconfirmed
		}
	}
	now := time.Now().UTC()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()

	// Remove project members who are not members of the target workspace (and all members if moving to personal).
	if targetAcc.Workspace.Kind == KindPersonal {
		if _, err := tx.ExecContext(ctx, `DELETE FROM lma_project_members WHERE project_id=?`, projectID); err != nil {
			return Project{}, err
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			`DELETE pm FROM lma_project_members pm
			 LEFT JOIN lma_workspace_members wm ON wm.workspace_id=? AND wm.user_id=pm.user_id
			 WHERE pm.project_id=? AND wm.user_id IS NULL`,
			targetWorkspaceID, projectID,
		); err != nil {
			return Project{}, err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE lma_projects SET workspace_id=?, updated_at=? WHERE id=?`,
		targetWorkspaceID, now, projectID,
	); err != nil {
		return Project{}, err
	}
	if err := tx.Commit(); err != nil {
		return Project{}, err
	}
	p := acc.Project
	p.WorkspaceID = targetWorkspaceID
	p.WorkspaceKind = targetAcc.Workspace.Kind
	p.UpdatedAt = now
	return p, nil
}

// MigrateProjectStorage changes a project's storage location only after
// explicit owner confirmation (never silently).
func (s Store) MigrateProjectStorage(ctx context.Context, projectID, actorUserID string, targetMode StorageMode, targetConnectorID string, policy *StoragePolicy, confirmMigration bool) (Project, error) {
	if !confirmMigration {
		return Project{}, ErrMigrationUnreviewed
	}
	if !validStorageMode(targetMode) {
		return Project{}, ErrInvalidInput
	}
	acc, err := s.CheckProjectAccess(ctx, actorUserID, projectID)
	if err != nil {
		return Project{}, err
	}
	if !acc.CanManage {
		return Project{}, ErrForbidden
	}
	connID := strings.TrimSpace(targetConnectorID)
	now := time.Now().UTC()
	var policyJSON sql.NullString
	var savedPolicy *StoragePolicy
	if targetMode == StorageLocal {
		if connID == "" {
			return Project{}, fmt.Errorf("%w: storage_connector_id is required for local storage", ErrInvalidInput)
		}
		if acc.Workspace.Kind == KindShared {
			if policy == nil || !policy.Complete() {
				return Project{}, ErrPolicyUnconfirmed
			}
			cp := *policy
			cp.ConfirmedByUserID = actorUserID
			cp.ConfirmedAt = &now
			savedPolicy = &cp
			b, _ := json.Marshal(cp)
			policyJSON = sql.NullString{String: string(b), Valid: true}
		} else if policy != nil {
			cp := *policy
			cp.ConfirmedByUserID = actorUserID
			cp.ConfirmedAt = &now
			savedPolicy = &cp
			b, _ := json.Marshal(cp)
			policyJSON = sql.NullString{String: string(b), Valid: true}
		}
	} else {
		connID = ""
	}
	_, err = s.DB.ExecContext(ctx,
		`UPDATE lma_projects SET storage_mode=?, storage_connector_id=?, storage_policy_json=?, updated_at=? WHERE id=?`,
		string(targetMode), connID, policyJSON, now, projectID,
	)
	if err != nil {
		return Project{}, err
	}
	p := acc.Project
	p.StorageMode = targetMode
	p.StorageConnectorID = connID
	p.StoragePolicy = savedPolicy
	p.UpdatedAt = now
	return p, nil
}

// SetProjectMember grants an active member of a shared workspace explicit
// access to a single project without exposing other projects.
func (s Store) SetProjectMember(ctx context.Context, projectID, actorUserID, targetUserID string, role Role) (ProjectMember, error) {
	if !validMemberRole(role) || strings.TrimSpace(targetUserID) == "" {
		return ProjectMember{}, ErrInvalidInput
	}
	acc, err := s.CheckProjectAccess(ctx, actorUserID, projectID)
	if err != nil {
		return ProjectMember{}, err
	}
	if !acc.CanManage {
		return ProjectMember{}, ErrForbidden
	}
	if acc.Workspace.Kind == KindPersonal {
		return ProjectMember{}, fmt.Errorf("%w: cannot add members to a personal project", ErrForbidden)
	}
	if acc.Workspace.OwnerUserID == targetUserID {
		return ProjectMember{}, fmt.Errorf("%w: workspace owner already has full access", ErrConflict)
	}
	// Target must already be an active member of the parent workspace.
	if _, err := s.CheckWorkspaceAccess(ctx, targetUserID, acc.Workspace.ID); err != nil {
		return ProjectMember{}, fmt.Errorf("%w: user must accept a workspace invitation first", ErrConflict)
	}
	now := time.Now().UTC()
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO lma_project_members (project_id, user_id, role, granted_by_user_id, created_at, updated_at)
		 VALUES (?,?,?,?,?,?)
		 ON DUPLICATE KEY UPDATE role=VALUES(role), granted_by_user_id=VALUES(granted_by_user_id), updated_at=VALUES(updated_at)`,
		projectID, targetUserID, string(role), actorUserID, now, now,
	)
	if err != nil {
		return ProjectMember{}, err
	}
	return ProjectMember{
		ProjectID:       projectID,
		UserID:          targetUserID,
		Role:            role,
		GrantedByUserID: actorUserID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}, nil
}

func (s Store) RemoveProjectMember(ctx context.Context, projectID, actorUserID, targetUserID string) error {
	acc, err := s.CheckProjectAccess(ctx, actorUserID, projectID)
	if err != nil {
		return err
	}
	if !acc.CanManage && actorUserID != targetUserID {
		return ErrForbidden
	}
	res, err := s.DB.ExecContext(ctx,
		`DELETE FROM lma_project_members WHERE project_id=? AND user_id=?`,
		projectID, targetUserID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s Store) ListProjectMembers(ctx context.Context, projectID, actorUserID string) ([]ProjectMember, error) {
	if _, err := s.CheckProjectAccess(ctx, actorUserID, projectID); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT project_id, user_id, role, granted_by_user_id, created_at, updated_at
		 FROM lma_project_members WHERE project_id=? ORDER BY created_at ASC`,
		projectID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProjectMember
	for rows.Next() {
		var m ProjectMember
		var roleStr string
		if err := rows.Scan(&m.ProjectID, &m.UserID, &roleStr, &m.GrantedByUserID, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		m.Role = Role(roleStr)
		out = append(out, m)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanWorkspace(r rowScanner) (Workspace, error) {
	var w Workspace
	var kindStr string
	var archived sql.NullTime
	err := r.Scan(&w.ID, &kindStr, &w.Name, &w.Description, &w.OwnerUserID, &archived, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Workspace{}, ErrNotFound
	}
	if err != nil {
		return Workspace{}, err
	}
	w.Kind = WorkspaceKind(kindStr)
	if archived.Valid {
		t := archived.Time
		w.ArchivedAt = &t
	}
	return w, nil
}

func scanInvitation(r rowScanner) (WorkspaceInvitation, error) {
	var inv WorkspaceInvitation
	var roleStr, statusStr string
	var allProj int
	var responded sql.NullTime
	err := r.Scan(
		&inv.ID, &inv.WorkspaceID, &inv.WorkspaceName, &inv.InviterUserID, &inv.InviteeUserID,
		&roleStr, &allProj, &statusStr, &inv.ExpiresAt, &inv.CreatedAt, &responded,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkspaceInvitation{}, ErrNotFound
	}
	if err != nil {
		return WorkspaceInvitation{}, err
	}
	inv.Role = Role(roleStr)
	inv.AllProjectsAccess = allProj != 0
	inv.Status = InvitationStatus(statusStr)
	if responded.Valid {
		t := responded.Time
		inv.RespondedAt = &t
	}
	return inv, nil
}

func scanProject(r rowScanner) (Project, error) {
	var p Project
	var wsKindStr, modeStr string
	var isDef int
	var policyJSON sql.NullString
	var retention sql.NullInt64
	var allowedModelsJSON, allowedMCPJSON sql.NullString
	var archived sql.NullTime
	err := r.Scan(
		&p.ID, &p.WorkspaceID, &wsKindStr, &p.Name, &p.Description, &isDef, &modeStr, &p.StorageOwnerUserID,
		&p.StorageConnectorID, &policyJSON, &p.Instructions, &p.InstructionsRevision, &retention,
		&p.DefaultModel, &allowedModelsJSON, &allowedMCPJSON,
		&archived, &p.CreatedAt, &p.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, err
	}
	p.WorkspaceKind = WorkspaceKind(wsKindStr)
	p.IsDefault = isDef != 0
	p.StorageMode = StorageMode(modeStr)
	p.AllowedModels = unmarshalStringListJSON(allowedModelsJSON)
	p.AllowedMCPServers = unmarshalStringListJSON(allowedMCPJSON)
	if policyJSON.Valid && strings.TrimSpace(policyJSON.String) != "" {
		var sp StoragePolicy
		if err := json.Unmarshal([]byte(policyJSON.String), &sp); err == nil {
			p.StoragePolicy = &sp
		}
	}
	if retention.Valid {
		v := int(retention.Int64)
		p.RetentionDays = &v
	}
	if archived.Valid {
		t := archived.Time
		p.ArchivedAt = &t
	}
	return p, nil
}

func scanProjectWithRole(r rowScanner) (Project, error) {
	var p Project
	var wsKindStr, modeStr, roleStr string
	var isDef int
	var policyJSON sql.NullString
	var retention sql.NullInt64
	var allowedModelsJSON, allowedMCPJSON sql.NullString
	var archived sql.NullTime
	err := r.Scan(
		&p.ID, &p.WorkspaceID, &wsKindStr, &p.Name, &p.Description, &isDef, &modeStr, &p.StorageOwnerUserID,
		&p.StorageConnectorID, &policyJSON, &p.Instructions, &p.InstructionsRevision, &retention,
		&p.DefaultModel, &allowedModelsJSON, &allowedMCPJSON,
		&archived, &p.CreatedAt, &p.UpdatedAt, &roleStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, err
	}
	p.WorkspaceKind = WorkspaceKind(wsKindStr)
	p.IsDefault = isDef != 0
	p.StorageMode = StorageMode(modeStr)
	p.MyRole = Role(roleStr)
	p.AllowedModels = unmarshalStringListJSON(allowedModelsJSON)
	p.AllowedMCPServers = unmarshalStringListJSON(allowedMCPJSON)
	if policyJSON.Valid && strings.TrimSpace(policyJSON.String) != "" {
		var sp StoragePolicy
		if err := json.Unmarshal([]byte(policyJSON.String), &sp); err == nil {
			p.StoragePolicy = &sp
		}
	}
	if retention.Valid {
		v := int(retention.Int64)
		p.RetentionDays = &v
	}
	if archived.Valid {
		t := archived.Time
		p.ArchivedAt = &t
	}
	return p, nil
}

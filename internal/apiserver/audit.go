package apiserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/deviceauth"
	"github.com/google/uuid"
)

type AuditStore struct {
	DB      *sql.DB
	Metrics *Metrics
}

type AuditRecord struct {
	ID         string    `json:"id"`
	ActorKind  string    `json:"actor_kind"`
	ActorID    string    `json:"actor_id"`
	ScopeKind  string    `json:"scope_kind"`
	ScopeID    string    `json:"scope_id"`
	Operation  string    `json:"operation"`
	TargetID   string    `json:"target_id"`
	Decision   string    `json:"decision"`
	StatusCode int       `json:"status_code"`
	CreatedAt  time.Time `json:"created_at"`
}

func MigrateAudit(ctx context.Context, db *sql.DB) error {
	auditCtx, cancel := context.WithTimeout(
		context.WithoutCancel(ctx),
		3*time.Second,
	)
	defer cancel()
	_, err := db.ExecContext(auditCtx, `CREATE TABLE IF NOT EXISTS lma_audit_events (
		id CHAR(36) PRIMARY KEY,
		actor_kind VARCHAR(32) NOT NULL,
		actor_id VARCHAR(64) NOT NULL,
		scope_kind VARCHAR(32) NOT NULL,
		scope_id VARCHAR(64) NOT NULL,
		operation VARCHAR(64) NOT NULL,
		target_id VARCHAR(64) NOT NULL,
		decision VARCHAR(16) NOT NULL,
		status_code INT NOT NULL,
		created_at DATETIME(6) NOT NULL,
		INDEX (created_at),
		INDEX (actor_id, created_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return fmt.Errorf("migrate audit events: %w", err)
	}
	return nil
}

func (a *AuditStore) Record(ctx context.Context, ev deviceauth.AuditEvent) {
	if a == nil || a.DB == nil {
		return
	}
	auditCtx, cancel := context.WithTimeout(
		context.WithoutCancel(ctx),
		3*time.Second,
	)
	defer cancel()
	if a.Metrics != nil {
		switch ev.Operation {
		case string(authz.ConnectorRegister):
			a.Metrics.RecordDeviceTokenIssued()
		case string(authz.ConnectorRevoke):
			a.Metrics.RecordDeviceTokenRevoked()
		}
	}
	_, err := a.DB.ExecContext(
		auditCtx,
		`INSERT INTO lma_audit_events (id,actor_kind,actor_id,scope_kind,scope_id,operation,target_id,decision,status_code,created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?)`,
		uuid.NewString(), ev.ActorKind, ev.ActorID, ev.ScopeKind, ev.ScopeID,
		ev.Operation, ev.TargetID, ev.Decision, ev.StatusCode, time.Now().UTC(),
	)
	if err != nil {
		slog.Warn("failed to record audit event", "operation", ev.Operation, "error", err)
	}
}

func (a *AuditStore) ListHandler(policy authz.Policy, keys *session.RotatingKeyRing) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
			http.Error(w, "browser session required", http.StatusUnauthorized)
			return
		}
		ses, err := session.GetSessionFromCookieWithKeyRing(r, keys)
		if err != nil || ses == nil || !ses.SignedIn || ses.UserID == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		principal := authz.Principal{Kind: authz.BrowserPrincipal, UserID: ses.UserID}
		resource := authz.Resource{ScopeKind: authz.PlatformScope, ScopeID: authz.PlatformScopeID}
		if err := policy.Check(r.Context(), principal, resource, authz.AuditRead); err != nil {
			a.Record(r.Context(), deviceauth.AuditEvent{
				ActorKind: string(authz.BrowserPrincipal), ActorID: ses.UserID,
				ScopeKind: string(authz.PlatformScope), ScopeID: authz.PlatformScopeID,
				Operation: string(authz.AuditRead), TargetID: authz.PlatformScopeID,
				Decision: "deny", StatusCode: http.StatusForbidden,
			})
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		limit := 50
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
				limit = n
			}
		}
		rows, err := a.DB.QueryContext(
			r.Context(),
			`SELECT id,actor_kind,actor_id,scope_kind,scope_id,operation,target_id,decision,status_code,created_at
			 FROM lma_audit_events ORDER BY created_at DESC LIMIT ?`,
			limit,
		)
		if err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		defer rows.Close()
		items := []AuditRecord{}
		for rows.Next() {
			var rec AuditRecord
			if err := rows.Scan(&rec.ID, &rec.ActorKind, &rec.ActorID, &rec.ScopeKind, &rec.ScopeID, &rec.Operation, &rec.TargetID, &rec.Decision, &rec.StatusCode, &rec.CreatedAt); err != nil {
				http.Error(w, "database unavailable", http.StatusServiceUnavailable)
				return
			}
			items = append(items, rec)
		}
		if rows.Err() != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	}
}

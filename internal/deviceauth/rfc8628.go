package deviceauth

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/google/uuid"
)

const (
	deviceAuthLifetime     = 10 * time.Minute
	devicePollIntervalSecs = 2
	userCodeAlphabet       = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

func generateUserCode() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	chars := make([]byte, 8)
	for i := 0; i < 8; i++ {
		chars[i] = userCodeAlphabet[int(b[i])%len(userCodeAlphabet)]
	}
	return string(chars[:4]) + "-" + string(chars[4:]), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// DeviceAuthorize handles POST /v1/auth/device/authorize (RFC 8628 headless enrollment start).
func (s Service) DeviceAuthorize(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceName   string   `json:"device_name"`
		Capabilities []string `json:"capabilities"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	if strings.TrimSpace(req.DeviceName) == "" {
		req.DeviceName = "headless-connector"
	}
	if len(req.Capabilities) == 0 {
		req.Capabilities = []string{"ollama"}
	}

	deviceCode, err := randomString()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	userCode, err := generateUserCode()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	now := time.Now().UTC()
	exp := now.Add(deviceAuthLifetime)
	codeHash := sha256.Sum256([]byte(deviceCode))
	capsJSON, _ := json.Marshal(req.Capabilities)

	_, err = s.DB.ExecContext(r.Context(),
		`INSERT INTO lma_device_authorizations
		 (device_code_hash, user_code, device_name, capabilities_json, status, interval_seconds, expires_at, created_at)
		 VALUES (?,?,?,?, 'pending', ?, ?, ?)`,
		codeHash[:], userCode, strings.TrimSpace(req.DeviceName), string(capsJSON), devicePollIntervalSecs, exp, now,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}

	verifyURI := strings.TrimRight(s.Origin, "/") + "/v1/auth/device/verify"
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code":               deviceCode,
		"user_code":                 userCode,
		"verification_uri":          verifyURI,
		"verification_uri_complete": verifyURI + "?user_code=" + userCode,
		"expires_in":                int(deviceAuthLifetime.Seconds()),
		"interval":                  devicePollIntervalSecs,
		"origin":                    s.Origin,
	})
}

// DeviceVerify handles GET/POST /v1/auth/device/verify for an authenticated browser owner
// to inspect and explicitly approve or deny a headless connector's user_code.
func (s Service) DeviceVerify(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return
	}
	var ses *session.UserSessionData
	var err error
	if s.SessionKeys != nil {
		ses, err = session.GetSessionFromCookieWithKeyRing(r, s.SessionKeys)
	} else {
		ses, err = session.GetSessionFromCookie(r, s.SessionSecret)
	}
	if err != nil || ses == nil || !ses.SignedIn || ses.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	if r.Method == http.MethodGet {
		code := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("user_code")))
		if code == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "user_code is required"})
			return
		}
		var devName, capsStr, status string
		var exp time.Time
		err := s.DB.QueryRowContext(r.Context(),
			`SELECT device_name, capabilities_json, status, expires_at FROM lma_device_authorizations WHERE user_code=?`, code,
		).Scan(&devName, &capsStr, &status, &exp)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "user_code not found"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		var caps []string
		_ = json.Unmarshal([]byte(capsStr), &caps)
		writeJSON(w, http.StatusOK, map[string]any{
			"user_code":    code,
			"device_name":  devName,
			"capabilities": caps,
			"status":       status,
			"origin":       s.Origin,
			"expires_at":   exp.UTC(),
		})
		return
	}

	var req struct {
		UserCode string `json:"user_code"`
		Decision string `json:"decision"` // approve | deny
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	code := strings.ToUpper(strings.TrimSpace(req.UserCode))
	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	if code == "" || (decision != "approve" && decision != "deny") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "user_code and decision (approve|deny) are required"})
		return
	}

	now := time.Now().UTC()
	nextStatus := "denied"
	var connectorID string
	if decision == "approve" {
		nextStatus = "approved"
		connectorID = uuid.NewString()
	}

	res, err := s.DB.ExecContext(r.Context(),
		`UPDATE lma_device_authorizations
		 SET status=?, approving_user_id=?, connector_id=?
		 WHERE user_code=? AND status='pending' AND expires_at > ?`,
		nextStatus, ses.UserID, connectorID, code, now,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "user_code is invalid, expired, or already used"})
		return
	}
	if s.OnAudit != nil {
		s.OnAudit(r.Context(), AuditEvent{
			ActorKind:  string(authz.BrowserPrincipal),
			ActorID:    ses.UserID,
			ScopeKind:  string(authz.UserScope),
			ScopeID:    ses.UserID,
			Operation:  "device.verify." + decision,
			TargetID:   connectorID,
			Decision:   decision,
			StatusCode: http.StatusOK,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       nextStatus,
		"connector_id": connectorID,
		"origin":       s.Origin,
	})
}

// DeviceToken handles POST /v1/auth/device/token (RFC 8628 polling endpoint).
func (s Service) DeviceToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		GrantType  string `json:"grant_type"`
		DeviceCode string `json:"device_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	if strings.TrimSpace(req.DeviceCode) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}

	codeHash := sha256.Sum256([]byte(req.DeviceCode))
	var status, userID, connectorID string
	var intervalSecs int
	var lastPoll sql.NullTime
	var exp time.Time
	err := s.DB.QueryRowContext(r.Context(),
		`SELECT status, COALESCE(approving_user_id,''), COALESCE(connector_id,''), interval_seconds, last_poll_at, expires_at
		 FROM lma_device_authorizations WHERE device_code_hash=?`,
		codeHash[:],
	).Scan(&status, &userID, &connectorID, &intervalSecs, &lastPoll, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}

	now := time.Now().UTC()
	if !now.Before(exp) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expired_token"})
		return
	}
	if status == "consumed" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "device_code already consumed"})
		return
	}
	if status == "denied" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "access_denied"})
		return
	}
	if status == "pending" {
		if lastPoll.Valid && now.Sub(lastPoll.Time) < time.Duration(intervalSecs)*time.Second {
			_, _ = s.DB.ExecContext(r.Context(), `UPDATE lma_device_authorizations SET last_poll_at=? WHERE device_code_hash=?`, now, codeHash[:])
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "slow_down"})
			return
		}
		_, _ = s.DB.ExecContext(r.Context(), `UPDATE lma_device_authorizations SET last_poll_at=? WHERE device_code_hash=?`, now, codeHash[:])
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "authorization_pending"})
		return
	}

	// Atomically consume the approved device_code so it cannot be replayed.
	res, err := s.DB.ExecContext(r.Context(),
		`UPDATE lma_device_authorizations SET status='consumed', last_poll_at=? WHERE device_code_hash=? AND status='approved'`,
		now, codeHash[:],
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}

	// Issue connector-bound 43-char device credential in lma_devices (matching Token()).
	plainToken, err := randomString()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	tokHash := sha256.Sum256([]byte(plainToken))
	tokExp := now.Add(tokenLifetime)

	_, err = s.DB.ExecContext(r.Context(),
		`INSERT INTO lma_devices (id, user_id, token_hash, created_at, expires_at) VALUES (?,?,?,?,?)`,
		connectorID, userID, tokHash[:], now, tokExp,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("issue device token: %v", err)})
		return
	}

	if s.OnAudit != nil {
		s.OnAudit(r.Context(), AuditEvent{
			ActorKind:  string(authz.ConnectorPrincipal),
			ActorID:    connectorID,
			ScopeKind:  string(authz.UserScope),
			ScopeID:    userID,
			Operation:  "device.token.rfc8628",
			TargetID:   connectorID,
			Decision:   "allow",
			StatusCode: http.StatusOK,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"token_type":   "Bearer",
		"access_token": plainToken,
		"connector_id": connectorID,
		"origin":       s.Origin,
		"expires_at":   tokExp.Format(time.RFC3339),
	})
}

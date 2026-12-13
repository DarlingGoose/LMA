package datastore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"
)

func (s HostedStore) sealPluginCredential(c PluginCredential) ([]byte, error) {
	if len(s.EncryptionKey) != 32 {
		return nil, errors.New("hosted plugin credential encryption key not configured")
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return encryptIfNeeded(raw, s.EncryptionKey)
}

func (s HostedStore) openPluginCredential(enc []byte) (PluginCredential, error) {
	if len(s.EncryptionKey) != 32 {
		return PluginCredential{}, errors.New("hosted plugin credential encryption key not configured")
	}
	raw, err := decryptIfNeeded(enc, s.EncryptionKey)
	if err != nil {
		return PluginCredential{}, err
	}
	var c PluginCredential
	if err := json.Unmarshal(raw, &c); err != nil {
		return PluginCredential{}, err
	}
	return c, nil
}

func (s HostedStore) GetPluginCredential(ctx context.Context, userID, key, projectID, connectorID string) (PluginCredential, error) {
	if userID == "" || key == "" {
		return PluginCredential{}, ErrInvalidInput
	}
	var enc []byte
	var ver int64
	var created, updated time.Time
	err := s.DB.QueryRowContext(ctx, `SELECT payload_enc, version, created_at, updated_at FROM lma_plugin_credentials
		WHERE user_id=? AND credential_key=? AND project_id=? AND connector_id=?`, userID, key, projectID, connectorID).Scan(&enc, &ver, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return PluginCredential{}, ErrNotFound
	}
	if err != nil {
		return PluginCredential{}, err
	}
	c, err := s.openPluginCredential(enc)
	if err != nil {
		return PluginCredential{}, err
	}
	if c.UserID != userID || c.Key != key || c.ProjectID != projectID || c.ConnectorID != connectorID {
		return PluginCredential{}, errors.New("plugin credential scope mismatch")
	}
	c.Version, c.CreatedAt, c.UpdatedAt = ver, created, updated
	return c, nil
}

func (s HostedStore) ListPluginCredentials(ctx context.Context, userID string) ([]PluginCredential, error) {
	if userID == "" {
		return nil, ErrInvalidInput
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT credential_key, project_id, connector_id, payload_enc, version, created_at, updated_at
		FROM lma_plugin_credentials WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PluginCredential, 0)
	for rows.Next() {
		var key, projectID, connectorID string
		var enc []byte
		var ver int64
		var created, updated time.Time
		if err := rows.Scan(&key, &projectID, &connectorID, &enc, &ver, &created, &updated); err != nil {
			return nil, err
		}
		c, err := s.openPluginCredential(enc)
		if err != nil {
			return nil, err
		}
		if c.UserID != userID || c.Key != key || c.ProjectID != projectID || c.ConnectorID != connectorID {
			return nil, errors.New("plugin credential scope mismatch")
		}
		c.Version, c.CreatedAt, c.UpdatedAt = ver, created, updated
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		return pluginCredentialMapKey(out[i].UserID, out[i].Key, out[i].ProjectID, out[i].ConnectorID) < pluginCredentialMapKey(out[j].UserID, out[j].Key, out[j].ProjectID, out[j].ConnectorID)
	})
	return out, nil
}

func (s HostedStore) UpsertPluginCredential(ctx context.Context, cred PluginCredential, expectedVersion int64) (PluginCredential, error) {
	if !validPluginCredential(cred) || expectedVersion < 0 {
		return PluginCredential{}, ErrInvalidInput
	}
	now := time.Now().UTC()
	if expectedVersion > 0 {
		old, err := s.GetPluginCredential(ctx, cred.UserID, cred.Key, cred.ProjectID, cred.ConnectorID)
		if errors.Is(err, ErrNotFound) {
			return PluginCredential{}, ErrVersionConflict
		}
		if err != nil {
			return PluginCredential{}, err
		}
		if old.Version != expectedVersion {
			return PluginCredential{}, ErrVersionConflict
		}
		cred.Version, cred.CreatedAt, cred.UpdatedAt = old.Version+1, old.CreatedAt, now
		enc, err := s.sealPluginCredential(cred)
		if err != nil {
			return PluginCredential{}, err
		}
		res, err := s.DB.ExecContext(ctx, `UPDATE lma_plugin_credentials SET payload_enc=?, version=?, updated_at=?
			WHERE user_id=? AND credential_key=? AND project_id=? AND connector_id=? AND version=?`,
			enc, cred.Version, now, cred.UserID, cred.Key, cred.ProjectID, cred.ConnectorID, expectedVersion)
		if err != nil {
			return PluginCredential{}, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return PluginCredential{}, ErrVersionConflict
		}
		return cred, nil
	}
	cred.Version, cred.CreatedAt, cred.UpdatedAt = 1, now, now
	enc, err := s.sealPluginCredential(cred)
	if err != nil {
		return PluginCredential{}, err
	}
	res, err := s.DB.ExecContext(ctx, `INSERT IGNORE INTO lma_plugin_credentials
		(user_id, credential_key, project_id, connector_id, payload_enc, version, created_at, updated_at)
		VALUES (?,?,?,?,?,1,?,?)`,
		cred.UserID, cred.Key, cred.ProjectID, cred.ConnectorID, enc, now, now)
	if err != nil {
		return PluginCredential{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return PluginCredential{}, ErrVersionConflict
	}
	return s.GetPluginCredential(ctx, cred.UserID, cred.Key, cred.ProjectID, cred.ConnectorID)
}

func (s HostedStore) DeletePluginCredential(ctx context.Context, userID, key, projectID, connectorID string) error {
	if userID == "" || key == "" {
		return ErrInvalidInput
	}
	res, err := s.DB.ExecContext(ctx, `DELETE FROM lma_plugin_credentials WHERE user_id=? AND credential_key=? AND project_id=? AND connector_id=?`, userID, key, projectID, connectorID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

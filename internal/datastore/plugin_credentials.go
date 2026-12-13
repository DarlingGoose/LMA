package datastore

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"
	"time"
)

func pluginCredentialMapKey(userID, key, projectID, connectorID string) string {
	return userID + "\x00" + key + "\x00" + projectID + "\x00" + connectorID
}

func validPluginCredential(c PluginCredential) bool {
	if strings.TrimSpace(c.UserID) == "" || strings.TrimSpace(c.Key) == "" || len(c.Secret) < 4 {
		return false
	}
	if strings.ContainsAny(c.UserID+c.Key+c.ProjectID+c.ConnectorID, "\x00\r\n") || strings.ContainsAny(c.Secret, "\r\n") || len(c.UserID) > 36 || len(c.Key) > 128 || len(c.ProjectID) > 36 || len(c.ConnectorID) > 128 || len(c.Secret) > 8192 || len(c.AccountLabel) > 80 || len(c.TrustedConnectors) > 32 {
		return false
	}
	if c.AllowedOrigin != "" {
		u, err := url.Parse(c.AllowedOrigin)
		if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
			(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
			return false
		}
	}
	switch c.Kind {
	case "api_key", "bearer":
		return c.Username == ""
	case "basic":
		return c.Username != "" && len(c.Username) <= 256 && !strings.ContainsAny(c.Username, "\r\n")
	default:
		return false
	}
}

func (ls *LocalStore) GetPluginCredential(_ context.Context, userID, key, projectID, connectorID string) (PluginCredential, error) {
	if userID == "" || key == "" {
		return PluginCredential{}, ErrInvalidInput
	}
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	if ls.closed {
		return PluginCredential{}, errors.New("local data store closed")
	}
	c, ok := ls.data.PluginCredentials[pluginCredentialMapKey(userID, key, projectID, connectorID)]
	if !ok {
		return PluginCredential{}, ErrNotFound
	}
	return c, nil
}

// FindDefaultPluginCredential is for a single-owner offline connector. It
// rejects ambiguous keys instead of silently selecting another user's account.
func (ls *LocalStore) FindDefaultPluginCredential(_ context.Context, key string) (PluginCredential, error) {
	if key == "" {
		return PluginCredential{}, ErrInvalidInput
	}
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	if ls.closed {
		return PluginCredential{}, errors.New("local data store closed")
	}
	var found PluginCredential
	for _, c := range ls.data.PluginCredentials {
		if c.Key != key || c.ProjectID != "" || c.ConnectorID != "" {
			continue
		}
		if found.UserID != "" {
			return PluginCredential{}, errors.New("ambiguous local plugin credential key")
		}
		found = c
	}
	if found.UserID == "" {
		return PluginCredential{}, ErrNotFound
	}
	return found, nil
}

func (ls *LocalStore) ListPluginCredentials(_ context.Context, userID string) ([]PluginCredential, error) {
	if userID == "" {
		return nil, ErrInvalidInput
	}
	ls.mu.RLock()
	defer ls.mu.RUnlock()
	if ls.closed {
		return nil, errors.New("local data store closed")
	}
	out := make([]PluginCredential, 0)
	for _, c := range ls.data.PluginCredentials {
		if c.UserID == userID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return pluginCredentialMapKey(out[i].UserID, out[i].Key, out[i].ProjectID, out[i].ConnectorID) < pluginCredentialMapKey(out[j].UserID, out[j].Key, out[j].ProjectID, out[j].ConnectorID)
	})
	return out, nil
}

func (ls *LocalStore) UpsertPluginCredential(_ context.Context, cred PluginCredential, expectedVersion int64) (PluginCredential, error) {
	if !validPluginCredential(cred) || expectedVersion < 0 {
		return PluginCredential{}, ErrInvalidInput
	}
	// A secret may never be written to an unencrypted local data snapshot.
	if len(ls.encKey) != 32 {
		return PluginCredential{}, errors.New("encrypted local data storage is required for plugin credentials")
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return PluginCredential{}, errors.New("local data store closed")
	}
	k := pluginCredentialMapKey(cred.UserID, cred.Key, cred.ProjectID, cred.ConnectorID)
	existing, exists := ls.data.PluginCredentials[k]
	if expectedVersion == 0 && exists {
		return PluginCredential{}, ErrVersionConflict
	}
	if expectedVersion > 0 && (!exists || existing.Version != expectedVersion) {
		return PluginCredential{}, ErrVersionConflict
	}
	now := time.Now().UTC()
	if exists {
		cred.CreatedAt, cred.Version = existing.CreatedAt, existing.Version+1
	} else {
		cred.CreatedAt, cred.Version = now, 1
	}
	cred.UpdatedAt = now
	if ls.data.PluginCredentials == nil {
		ls.data.PluginCredentials = make(map[string]PluginCredential)
	}
	ls.data.PluginCredentials[k] = cred
	if err := ls.saveLocked(); err != nil {
		return PluginCredential{}, err
	}
	return cred, nil
}

func (ls *LocalStore) DeletePluginCredential(_ context.Context, userID, key, projectID, connectorID string) error {
	if userID == "" || key == "" {
		return ErrInvalidInput
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return errors.New("local data store closed")
	}
	k := pluginCredentialMapKey(userID, key, projectID, connectorID)
	if _, ok := ls.data.PluginCredentials[k]; !ok {
		return ErrNotFound
	}
	delete(ls.data.PluginCredentials, k)
	return ls.saveLocked()
}

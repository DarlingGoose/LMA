package broker

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

const (
	VaultSchemaVersion = "1"
)

// SecretStatus tracks the lifecycle state of a stored credential.
type SecretStatus string

const (
	SecretStatusActive  SecretStatus = "active"
	SecretStatusRevoked SecretStatus = "revoked"
	SecretStatusExpired SecretStatus = "expired"
)

// SecretRef is an opaque reference to a vaulted credential. Passing a SecretRef
// alone is NEVER a grant; the broker always re-verifies actor, project,
// destination, operation, policy, and expiry at dispatch.
type SecretRef struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

// SecretMetadata is the safe, redacted view of a vaulted credential.
// Raw secret bytes are NEVER included in metadata, API responses, SSE, or exports.
type SecretMetadata struct {
	SchemaVersion      string               `json:"schema_version"`
	ID                 string               `json:"id"`
	OwnerPrincipalID   string               `json:"owner_principal_id"`
	ProjectID          string               `json:"project_id"`
	StorageMode        workflow.StorageMode `json:"storage_mode"`
	StorageConnectorID string               `json:"storage_connector_id,omitempty"`
	Provider           string               `json:"provider"`
	AllowedOrigins     []string             `json:"allowed_origins"`
	AllowedTargets     []string             `json:"allowed_targets"` // immutable repo/resource IDs
	AllowedOperations  []string             `json:"allowed_operations"`
	Version            int                  `json:"version"`
	PolicyVersion      int                  `json:"policy_version"`
	KeyVersion         string               `json:"key_version"`
	Status             SecretStatus         `json:"status"`
	ExpiresAt          *time.Time           `json:"expires_at,omitempty"`
	CreatedAt          time.Time            `json:"created_at"`
	UpdatedAt          time.Time            `json:"updated_at"`
	RevokedAt          *time.Time           `json:"revoked_at,omitempty"`
}

// CreateSecretRequest writes a new encrypted credential (write-only for secret bytes).
type CreateSecretRequest struct {
	OwnerPrincipalID   string
	ProjectID          string
	StorageMode        workflow.StorageMode
	StorageConnectorID string
	Provider           string
	AllowedOrigins     []string
	AllowedTargets     []string
	AllowedOperations  []string
	ExpiresAt          *time.Time
	SecretBytes        []byte
}

// UpdateSecretRequest changes the scope of an active credential and optionally
// replaces its token. ExpectedVersion prevents stale settings from overwriting
// a newer edit or rotation.
type UpdateSecretRequest struct {
	ProjectID         string
	OwnerPrincipalID  string
	SecretID          string
	ExpectedVersion   int
	AllowedOrigins    []string
	AllowedTargets    []string
	AllowedOperations []string
	NewSecretBytes    []byte
}

type vaultRecord struct {
	Meta       SecretMetadata
	Nonce      []byte
	Ciphertext []byte
}

// KeyRing manages versioned 32-byte AES-256-GCM keys with rotation support.
// Missing keys always fail closed (no plaintext fallback).
type KeyRing struct {
	mu            sync.RWMutex
	activeVersion string
	keys          map[string][]byte
}

// NewKeyRing creates a KeyRing initialized with one active 32-byte key.
func NewKeyRing(version string, key []byte) (*KeyRing, error) {
	if strings.TrimSpace(version) == "" {
		return nil, workflow.FieldError(workflow.ErrCodeInvalidContract, "key_version", "key version is required")
	}
	if len(key) != 32 {
		return nil, workflow.FieldError(workflow.ErrCodeInvalidContract, "key", "AES-256-GCM key must be exactly 32 bytes")
	}
	cp := make([]byte, 32)
	copy(cp, key)
	return &KeyRing{
		activeVersion: version,
		keys:          map[string][]byte{version: cp},
	}, nil
}

// AddKey registers a new key version and optionally promotes it to active.
func (k *KeyRing) AddKey(version string, key []byte, setActive bool) error {
	if len(key) != 32 || strings.TrimSpace(version) == "" {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "key", "valid version and 32-byte key required")
	}
	cp := make([]byte, 32)
	copy(cp, key)
	k.mu.Lock()
	defer k.mu.Unlock()
	k.keys[version] = cp
	if setActive {
		k.activeVersion = version
	}
	return nil
}

func (k *KeyRing) active() (string, []byte, error) {
	if k == nil {
		return "", nil, workflow.NewError(workflow.ErrCodeInternal, "vault encryption key ring not configured")
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	key, ok := k.keys[k.activeVersion]
	if !ok || len(key) != 32 {
		return "", nil, workflow.NewError(workflow.ErrCodeInternal, "active vault encryption key unavailable")
	}
	return k.activeVersion, key, nil
}

func (k *KeyRing) get(version string) ([]byte, error) {
	if k == nil {
		return nil, workflow.NewError(workflow.ErrCodeInternal, "vault encryption key ring not configured")
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	key, ok := k.keys[version]
	if !ok || len(key) != 32 {
		return nil, workflow.NewError(workflow.ErrCodeInternal, fmt.Sprintf("vault key version %q not found", version))
	}
	return key, nil
}

// SecretVault stores authenticated-encrypted credentials scoped by project,
// owner, and storage host (local connector vs hosted). Local secrets never fall
// back to hosted storage when their connector is offline.
type SecretVault struct {
	mu          sync.Mutex
	keyRing     *KeyRing
	records     map[string]*vaultRecord
	localOnline map[string]bool // connectorID -> online (defaults true if unset unless marked offline)
	clock       workflow.Clock
}

// NewSecretVault creates a generic encrypted SecretVault.
func NewSecretVault(keyRing *KeyRing, clock workflow.Clock) (*SecretVault, error) {
	if keyRing == nil {
		return nil, workflow.NewError(workflow.ErrCodeInvalidContract, "secret vault requires an encryption KeyRing")
	}
	if clock == nil {
		clock = workflow.RealClock{}
	}
	return &SecretVault{
		keyRing:     keyRing,
		records:     make(map[string]*vaultRecord),
		localOnline: make(map[string]bool),
		clock:       clock,
	}, nil
}

// SetConnectorOnline toggles simulated/observed local vault host availability.
func (v *SecretVault) SetConnectorOnline(connectorID string, online bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.localOnline[connectorID] = online
}

func (v *SecretVault) checkStorageHostLocked(mode workflow.StorageMode, connectorID string) error {
	if mode == workflow.StorageModeLocal {
		if strings.TrimSpace(connectorID) == "" {
			return workflow.FieldError(workflow.ErrCodeInvalidContract, "storage_connector_id", "local secret requires designated connector_id")
		}
		if online, tracked := v.localOnline[connectorID]; tracked && !online {
			return workflow.NewError(workflow.ErrCodeStorageOffline, fmt.Sprintf("local secret vault connector %q is offline; hosted fallback is forbidden", connectorID))
		}
	}
	return nil
}

// Create stores a new secret encrypted with AES-256-GCM and scoped AAD.
// Returns safe SecretMetadata (zero secret bytes).
func (v *SecretVault) Create(req CreateSecretRequest) (SecretMetadata, error) {
	if strings.TrimSpace(req.OwnerPrincipalID) == "" || strings.TrimSpace(req.ProjectID) == "" || strings.TrimSpace(req.Provider) == "" {
		return SecretMetadata{}, workflow.FieldError(workflow.ErrCodeInvalidContract, "secret", "owner_principal_id, project_id, and provider are required")
	}
	if len(req.SecretBytes) == 0 {
		return SecretMetadata{}, workflow.FieldError(workflow.ErrCodeInvalidContract, "secret_bytes", "secret bytes cannot be empty")
	}
	if req.StorageMode == "" {
		req.StorageMode = workflow.StorageModeLocal
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.checkStorageHostLocked(req.StorageMode, req.StorageConnectorID); err != nil {
		return SecretMetadata{}, err
	}

	keyVer, key, err := v.keyRing.active()
	if err != nil {
		return SecretMetadata{}, err
	}

	now := v.clock.Now().UTC()
	id := "sec_" + uuid.NewString()[:12]
	meta := SecretMetadata{
		SchemaVersion:      VaultSchemaVersion,
		ID:                 id,
		OwnerPrincipalID:   req.OwnerPrincipalID,
		ProjectID:          req.ProjectID,
		StorageMode:        req.StorageMode,
		StorageConnectorID: req.StorageConnectorID,
		Provider:           strings.ToLower(strings.TrimSpace(req.Provider)),
		AllowedOrigins:     normalizeSlice(req.AllowedOrigins),
		AllowedTargets:     normalizeSlice(req.AllowedTargets),
		AllowedOperations:  normalizeSlice(req.AllowedOperations),
		Version:            1,
		PolicyVersion:      1,
		KeyVersion:         keyVer,
		Status:             SecretStatusActive,
		ExpiresAt:          req.ExpiresAt,
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	nonce, ct, err := sealWithAAD(key, req.SecretBytes, buildAAD(meta))
	if err != nil {
		return SecretMetadata{}, err
	}
	v.records[id] = &vaultRecord{Meta: meta, Nonce: nonce, Ciphertext: ct}
	return cloneMeta(meta), nil
}

// Rotate replaces the secret material and re-encrypts with the current active
// key without modifying unrelated grants.
func (v *SecretVault) Rotate(projectID, ownerPrincipalID, secretID string, newSecret []byte) (SecretMetadata, error) {
	if len(newSecret) == 0 {
		return SecretMetadata{}, workflow.FieldError(workflow.ErrCodeInvalidContract, "secret_bytes", "new secret bytes required")
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	rec, err := v.lookupOwnerLocked(projectID, ownerPrincipalID, secretID)
	if err != nil {
		return SecretMetadata{}, err
	}
	if rec.Meta.Status == SecretStatusRevoked {
		return SecretMetadata{}, workflow.NewError(workflow.ErrCodeForbidden, "cannot rotate revoked secret")
	}
	if err := v.checkStorageHostLocked(rec.Meta.StorageMode, rec.Meta.StorageConnectorID); err != nil {
		return SecretMetadata{}, err
	}
	keyVer, key, err := v.keyRing.active()
	if err != nil {
		return SecretMetadata{}, err
	}

	rec.Meta.Version++
	rec.Meta.KeyVersion = keyVer
	rec.Meta.UpdatedAt = v.clock.Now().UTC()
	nonce, ct, err := sealWithAAD(key, newSecret, buildAAD(rec.Meta))
	if err != nil {
		return SecretMetadata{}, err
	}
	rec.Nonce = nonce
	rec.Ciphertext = ct
	return cloneMeta(rec.Meta), nil
}

// Update changes an active credential's policy without exposing its token.
// Re-encryption and metadata replacement are committed together under the lock.
func (v *SecretVault) Update(req UpdateSecretRequest) (SecretMetadata, error) {
	origins := normalizeSlice(req.AllowedOrigins)
	targets := normalizeSlice(req.AllowedTargets)
	operations := normalizeSlice(req.AllowedOperations)
	if req.ExpectedVersion < 1 || len(origins) == 0 || len(targets) == 0 || len(operations) == 0 {
		return SecretMetadata{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "secret", "version, origin, repository, and operation are required")
	}
	for i, origin := range origins {
		canonical, err := ValidateCanonicalOrigin(origin)
		if err != nil {
			return SecretMetadata{}, err
		}
		origins[i] = canonical
	}
	origins = normalizeSlice(origins)
	v.mu.Lock()
	defer v.mu.Unlock()
	rec, err := v.lookupOwnerLocked(req.ProjectID, req.OwnerPrincipalID, req.SecretID)
	if err != nil {
		return SecretMetadata{}, err
	}
	if rec.Meta.Status != SecretStatusActive || (rec.Meta.ExpiresAt != nil && v.clock.Now().UTC().After(*rec.Meta.ExpiresAt)) {
		return SecretMetadata{}, workflow.NewError(workflow.ErrCodeForbidden, "only active credentials can be edited")
	}
	if rec.Meta.Version != req.ExpectedVersion {
		return SecretMetadata{}, workflow.NewError(workflow.ErrCodeConflict, "credential changed; reload before editing")
	}
	if err := v.checkStorageHostLocked(rec.Meta.StorageMode, rec.Meta.StorageConnectorID); err != nil {
		return SecretMetadata{}, err
	}
	oldKey, err := v.keyRing.get(rec.Meta.KeyVersion)
	if err != nil {
		return SecretMetadata{}, err
	}
	plain, err := openWithAAD(oldKey, rec.Nonce, rec.Ciphertext, buildAAD(rec.Meta))
	if err != nil {
		return SecretMetadata{}, workflow.WrapError(workflow.ErrCodeValidationFailed, "secret ciphertext authentication failed", err)
	}
	defer func() {
		for i := range plain {
			plain[i] = 0
		}
	}()
	if len(req.NewSecretBytes) > 0 {
		for i := range plain {
			plain[i] = 0
		}
		plain = append([]byte(nil), req.NewSecretBytes...)
	}
	keyVersion, newKey, err := v.keyRing.active()
	if err != nil {
		return SecretMetadata{}, err
	}
	next := cloneMeta(rec.Meta)
	next.AllowedOrigins = origins
	next.AllowedTargets = targets
	next.AllowedOperations = operations
	next.Version++
	next.PolicyVersion++
	next.KeyVersion = keyVersion
	next.UpdatedAt = v.clock.Now().UTC()
	nonce, ciphertext, err := sealWithAAD(newKey, plain, buildAAD(next))
	if err != nil {
		return SecretMetadata{}, err
	}
	rec.Meta = next
	rec.Nonce = nonce
	rec.Ciphertext = ciphertext
	return cloneMeta(next), nil
}

// Revoke permanently invalidates a credential and wipes its ciphertext from memory.
func (v *SecretVault) Revoke(projectID, ownerPrincipalID, secretID string) (SecretMetadata, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	rec, err := v.lookupOwnerLocked(projectID, ownerPrincipalID, secretID)
	if err != nil {
		return SecretMetadata{}, err
	}
	now := v.clock.Now().UTC()
	rec.Meta.Status = SecretStatusRevoked
	rec.Meta.RevokedAt = &now
	rec.Meta.UpdatedAt = now
	rec.Meta.PolicyVersion++
	for i := range rec.Ciphertext {
		rec.Ciphertext[i] = 0
	}
	rec.Ciphertext = nil
	rec.Nonce = nil
	return cloneMeta(rec.Meta), nil
}

// ListMetadata returns redacted metadata for a project/owner. Never returns secret bytes.
func (v *SecretVault) ListMetadata(projectID, ownerPrincipalID string) []SecretMetadata {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []SecretMetadata
	for _, rec := range v.records {
		if rec.Meta.ProjectID == projectID && rec.Meta.OwnerPrincipalID == ownerPrincipalID {
			out = append(out, cloneMeta(rec.Meta))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// GetMetadata returns safe metadata for a single secret. Never returns secret bytes.
func (v *SecretVault) GetMetadata(projectID, ownerPrincipalID, secretID string) (SecretMetadata, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	rec, err := v.lookupOwnerLocked(projectID, ownerPrincipalID, secretID)
	if err != nil {
		return SecretMetadata{}, err
	}
	return cloneMeta(rec.Meta), nil
}

// CorruptCiphertextForTest flips a byte in stored ciphertext to verify AEAD tamper detection.
func (v *SecretVault) CorruptCiphertextForTest(secretID string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if rec, ok := v.records[secretID]; ok && len(rec.Ciphertext) > 0 {
		rec.Ciphertext[0] ^= 0xFF
	}
}

// openForBroker decrypts the secret strictly inside the trusted broker boundary.
// Unexported so no external package, model, or API handler can call "get_secret".
func (v *SecretVault) openForBroker(projectID, actorPrincipalID, secretID string) (SecretMetadata, []byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	rec, err := v.lookupOwnerLocked(projectID, actorPrincipalID, secretID)
	if err != nil {
		return SecretMetadata{}, nil, err
	}
	if rec.Meta.Status != SecretStatusActive {
		return SecretMetadata{}, nil, workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("credential %s is %s", secretID, rec.Meta.Status))
	}
	if rec.Meta.ExpiresAt != nil && v.clock.Now().UTC().After(*rec.Meta.ExpiresAt) {
		rec.Meta.Status = SecretStatusExpired
		return SecretMetadata{}, nil, workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("credential %s has expired", secretID))
	}
	if err := v.checkStorageHostLocked(rec.Meta.StorageMode, rec.Meta.StorageConnectorID); err != nil {
		return SecretMetadata{}, nil, err
	}
	key, err := v.keyRing.get(rec.Meta.KeyVersion)
	if err != nil {
		return SecretMetadata{}, nil, err
	}
	plain, err := openWithAAD(key, rec.Nonce, rec.Ciphertext, buildAAD(rec.Meta))
	if err != nil {
		return SecretMetadata{}, nil, workflow.WrapError(workflow.ErrCodeValidationFailed, "secret ciphertext authentication failed", err)
	}
	return cloneMeta(rec.Meta), plain, nil
}

func (v *SecretVault) lookupOwnerLocked(projectID, principalID, secretID string) (*vaultRecord, error) {
	rec, ok := v.records[secretID]
	if !ok {
		return nil, workflow.NewError(workflow.ErrCodeNotFound, fmt.Sprintf("secret %q not found", secretID))
	}
	if rec.Meta.ProjectID != projectID {
		return nil, workflow.NewError(workflow.ErrCodeCrossProjectRef, "cross-project secret access forbidden")
	}
	if rec.Meta.OwnerPrincipalID != principalID {
		return nil, workflow.NewError(workflow.ErrCodeForbidden, "secret belongs to another principal")
	}
	return rec, nil
}

func buildAAD(meta SecretMetadata) []byte {
	return []byte(fmt.Sprintf("%s|%s|%s|%s|%s|%s|%d",
		meta.SchemaVersion, meta.ID, meta.OwnerPrincipalID, meta.ProjectID, meta.StorageMode, meta.KeyVersion, meta.Version))
}

func sealWithAAD(key, plain, aad []byte) ([]byte, []byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	ct := gcm.Seal(nil, nonce, plain, aad)
	return nonce, ct, nil
}

func openWithAAD(key, nonce, ct, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() || len(ct) == 0 {
		return nil, errors.New("corrupt encrypted payload")
	}
	return gcm.Open(nil, nonce, ct, aad)
}

func normalizeSlice(in []string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, s := range in {
		t := strings.TrimSpace(s)
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

func cloneMeta(m SecretMetadata) SecretMetadata {
	cp := m
	cp.AllowedOrigins = append([]string(nil), m.AllowedOrigins...)
	cp.AllowedTargets = append([]string(nil), m.AllowedTargets...)
	cp.AllowedOperations = append([]string(nil), m.AllowedOperations...)
	return cp
}

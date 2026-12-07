package store

import (
	"context"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/DarlingGoose/lma/internal/workflow"
)

// ProjectStoragePolicy represents the authoritative project storage binding
// resolved from workspace/project authorization on every operation.
type ProjectStoragePolicy struct {
	ProjectID          string
	Mode               workflow.StorageMode
	StorageConnectorID string
}

// ProjectPolicyResolver validates principal access to projectID and returns
// its current storage binding. Revoked grants fail closed with ErrCodeForbidden.
type ProjectPolicyResolver interface {
	ResolveProjectPolicy(ctx context.Context, principalID, projectID string) (ProjectStoragePolicy, error)
}

// LocalConnectorResolver returns the live local workflow store and advertised
// DataCapability for a connectorID. When offline, returns ErrCodeStorageOffline.
type LocalConnectorResolver interface {
	ResolveLocalStore(ctx context.Context, connectorID string) (workflow.RunStore, *tunnel.DataCapability, error)
}

// OpaqueLocalCoordination holds ONLY non-sensitive metadata for a local-mode
// run. It MUST NEVER contain objectives, plans, task bodies, filenames, or evidence.
type OpaqueLocalCoordination struct {
	RunID       string             `json:"run_id"`
	ProjectID   string             `json:"project_id"`
	ConnectorID string             `json:"connector_id"`
	Status      workflow.RunStatus `json:"status"`
	UpdatedAt   time.Time          `json:"updated_at"`
}

// ProjectRoutedStore routes workflow persistence strictly according to each
// project's hosted vs local storage policy. Local-mode runs NEVER spill
// private content into hosted storage when the local connector is offline or
// unsupported.
type ProjectRoutedStore struct {
	Hosted   workflow.RunStore
	Policies ProjectPolicyResolver
	Local    LocalConnectorResolver

	coordMu sync.RWMutex
	coord   map[string]OpaqueLocalCoordination
}

// NewProjectRoutedStore constructs a policy-enforcing workflow store router.
func NewProjectRoutedStore(hosted workflow.RunStore, policies ProjectPolicyResolver, local LocalConnectorResolver) *ProjectRoutedStore {
	return &ProjectRoutedStore{
		Hosted:   hosted,
		Policies: policies,
		Local:    local,
		coord:    make(map[string]OpaqueLocalCoordination),
	}
}

// ResolveBackend returns the authorized RunStore for (principalID, projectID).
// It enforces project access, negotiates local workflow schema version, and
// fails closed on revoked access, offline local connector, or older connector.
func (p *ProjectRoutedStore) ResolveBackend(ctx context.Context, principalID, projectID string) (workflow.RunStore, ProjectStoragePolicy, error) {
	if p.Policies == nil {
		return nil, ProjectStoragePolicy{}, workflow.NewError(workflow.ErrCodeInternal, "project policy resolver is required")
	}
	pol, err := p.Policies.ResolveProjectPolicy(ctx, principalID, projectID)
	if err != nil {
		return nil, ProjectStoragePolicy{}, err
	}
	if pol.Mode == workflow.StorageModeLocal {
		if p.Local == nil {
			return nil, pol, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow connector resolver is unavailable")
		}
		ls, capInfo, err := p.Local.ResolveLocalStore(ctx, pol.StorageConnectorID)
		if err != nil {
			return nil, pol, err
		}
		if err := NegotiateWorkflowCapability(capInfo); err != nil {
			return nil, pol, err
		}
		return ls, pol, nil
	}
	if p.Hosted == nil {
		return nil, pol, workflow.NewError(workflow.ErrCodeInternal, "hosted workflow store is unavailable")
	}
	return p.Hosted, pol, nil
}

// RecordOpaqueCoordination updates only non-sensitive scheduling metadata for a
// local-mode run. Private content is never accepted or stored here.
func (p *ProjectRoutedStore) RecordOpaqueCoordination(runID, projectID, connectorID string, status workflow.RunStatus, now time.Time) {
	p.coordMu.Lock()
	defer p.coordMu.Unlock()
	p.coord[runID] = OpaqueLocalCoordination{
		RunID:       runID,
		ProjectID:   projectID,
		ConnectorID: connectorID,
		Status:      status,
		UpdatedAt:   now,
	}
}

// GetOpaqueCoordination returns the minimal coordination record for runID.
func (p *ProjectRoutedStore) GetOpaqueCoordination(runID string) (OpaqueLocalCoordination, bool) {
	p.coordMu.RLock()
	defer p.coordMu.RUnlock()
	c, ok := p.coord[runID]
	return c, ok
}

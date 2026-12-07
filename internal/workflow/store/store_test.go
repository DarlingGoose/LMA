package store_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/store"
)

func makeTestRunAndPlan(t *testing.T, runID, projectID string, mode workflow.StorageMode, connID string, now time.Time) (workflow.Run, workflow.PlanRevision) {
	t.Helper()
	pol, _ := reliability.PresetPolicy(reliability.ModeFast)
	run := workflow.Run{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               runID,
		IdempotencyKey:   "idem-" + runID,
		SubmissionHash:   "subhash-" + runID,
		Status:           workflow.RunStatusCreated,
		ValidationStatus: workflow.ValidationStatusNotRun,
		SourceCoverage:   workflow.SourceCoverageUnknown,
		Scope: workflow.Scope{
			ProjectID:          projectID,
			PrincipalID:        "user-1",
			PrincipalKind:      workflow.PrincipalBrowser,
			StorageMode:        mode,
			StorageConnectorID: connID,
		},
		Snapshot: workflow.RunSnapshot{
			Objective:         "Private secret objective for " + runID,
			ReliabilityPolicy: pol,
			Budget:            workflow.DefaultBudget(),
			CreatedAt:         now,
		},
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	plan := workflow.PlanRevision{
		SchemaVersion: workflow.SchemaVersion,
		ID:            "plan-" + runID,
		RunID:         runID,
		Revision:      1,
		CreatedAt:     now,
		Tasks: []workflow.TaskSpec{
			{
				ID:         "t1",
				Name:       "Step 1",
				Kind:       workflow.TaskKindGenerate,
				RetryClass: workflow.RetryTransient,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "out",
					MediaType:  "application/json",
				},
			},
		},
	}
	return run, plan
}

func runStoreContractSuite(t *testing.T, newStore func(t *testing.T) workflow.RunStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)

	t.Run("create_idempotency_scoping_and_list", func(t *testing.T) {
		s := newStore(t)
		run, plan := makeTestRunAndPlan(t, "run-1", "proj-1", workflow.StorageModeHosted, "", now)

		createdRun, created, err := s.CreateRun(ctx, run, &plan)
		if err != nil || !created {
			t.Fatalf("CreateRun: err=%v created=%v", err, created)
		}

		// Duplicate submission with identical hash returns same run
		dupRun, created2, err := s.CreateRun(ctx, run, &plan)
		if err != nil || created2 || dupRun.ID != createdRun.ID {
			t.Fatalf("expected idempotent hit, got run=%+v created=%v err=%v", dupRun, created2, err)
		}

		// Duplicate key with different payload hash fails closed
		diff := run
		diff.ID = "run-1-diff"
		diff.SubmissionHash = "different-hash"
		diffPlan := plan
		diffPlan.RunID = diff.ID
		if _, _, err := s.CreateRun(ctx, diff, &diffPlan); workflow.CodeOf(err) != workflow.ErrCodeIdempotencyMismatch {
			t.Fatalf("expected idempotency mismatch, got %v", err)
		}

		// Cross-project GetRun fails closed
		if _, err := s.GetRun(ctx, "proj-other", "run-1"); workflow.CodeOf(err) != workflow.ErrCodeNotFound {
			t.Fatalf("expected not_found across projects, got %v", err)
		}

		// ListRuns scoped to project
		runs, err := s.ListRuns(ctx, workflow.ListRunsFilter{ProjectID: "proj-1", Limit: 10})
		if err != nil || len(runs) != 1 {
			t.Fatalf("ListRuns: len=%d err=%v", len(runs), err)
		}
	})

	t.Run("cas_transition_and_outbox", func(t *testing.T) {
		s := newStore(t)
		run, plan := makeTestRunAndPlan(t, "run-cas", "proj-1", workflow.StorageModeHosted, "", now)
		cur, _, err := s.CreateRun(ctx, run, &plan)
		if err != nil {
			t.Fatalf("CreateRun: %v", err)
		}

		next := cur
		next.Status = workflow.RunStatusQueued
		next.UpdatedAt = now.Add(time.Second)
		updated, err := s.TransitionRun(ctx, "proj-1", cur.ID, cur.Version, next, &workflow.OutboxEvent{
			Type:      "run.queued",
			Status:    string(workflow.RunStatusQueued),
			CreatedAt: next.UpdatedAt,
		})
		if err != nil || updated.Version != cur.Version+1 {
			t.Fatalf("TransitionRun: err=%v updated=%+v", err, updated)
		}

		// Stale version fails CAS
		if _, err := s.TransitionRun(ctx, "proj-1", cur.ID, cur.Version, next, nil); workflow.CodeOf(err) != workflow.ErrCodeConflict {
			t.Fatalf("expected CAS conflict, got %v", err)
		}

		events, err := s.ListEvents(ctx, "proj-1", cur.ID, 0, 10)
		if err != nil || len(events) != 2 {
			t.Fatalf("expected 2 outbox events (created + queued), got %d err=%v", len(events), err)
		}
		if events[1].Sequence <= events[0].Sequence {
			t.Fatalf("expected strictly increasing outbox sequence: %+v", events)
		}
	})

	t.Run("concurrent_lease_fencing_and_staged_payload_visibility", func(t *testing.T) {
		s := newStore(t)
		run, plan := makeTestRunAndPlan(t, "run-lease", "proj-1", workflow.StorageModeHosted, "", now)
		if _, _, err := s.CreateRun(ctx, run, &plan); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}

		// Concurrent workers race to lease t1: exactly one must win
		var wg sync.WaitGroup
		var mu sync.Mutex
		var winners []workflow.TaskAttempt
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				att, err := s.LeaseTaskAttempt(ctx, "proj-1", run.ID, "t1", 1, "worker-"+string(rune('a'+idx)), "att-"+string(rune('a'+idx)), now)
				if err == nil {
					mu.Lock()
					winners = append(winners, att)
					mu.Unlock()
				}
			}(i)
		}
		wg.Wait()
		if len(winners) != 1 {
			t.Fatalf("expected exactly 1 lease winner, got %d", len(winners))
		}
		att := winners[0]

		// Transition leased -> running -> validating
		att, err := s.UpdateAttemptStatus(ctx, "proj-1", run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusRunning, workflow.TaskStatusRunning, "", "", now)
		if err != nil {
			t.Fatalf("UpdateAttemptStatus running: %v", err)
		}
		att, err = s.UpdateAttemptStatus(ctx, "proj-1", run.ID, att.ID, att.LeaseEpoch, workflow.AttemptStatusValidating, workflow.TaskStatusValidating, "", "", now)
		if err != nil {
			t.Fatalf("UpdateAttemptStatus validating: %v", err)
		}

		// Stage payload privately
		payloadBytes := []byte(`{"result":"ok"}`)
		staged, err := s.StagePayload(ctx, workflow.PayloadRecord{
			PayloadID: "pay-1",
			RunID:     run.ID,
			ProjectID: "proj-1",
			TaskID:    "t1",
			AttemptID: att.ID,
			MediaType: "application/json",
			CreatedAt: now,
		}, payloadBytes)
		if err != nil {
			t.Fatalf("StagePayload: %v", err)
		}

		// Unpublished staged payload must not be publicly readable
		if _, _, err := s.ReadPayload(ctx, "proj-1", "pay-1", false); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected forbidden for unpublished staged payload, got %v", err)
		}
		// Internal validator read with allowStaged=true succeeds
		if _, got, err := s.ReadPayload(ctx, "proj-1", "pay-1", true); err != nil || string(got) != string(payloadBytes) {
			t.Fatalf("ReadPayload(allowStaged=true) failed: err=%v got=%q", err, string(got))
		}

		// Stale lease epoch cannot commit acceptance
		staleAtt := att
		staleAtt.LeaseEpoch = att.LeaseEpoch + 99
		staleAtt.Status = workflow.AttemptStatusAccepted
		staleAtt.ValidationStatus = workflow.ValidationStatusPassed
		staleAtt.Output = &workflow.OutputRef{
			Name:        "out",
			TaskID:      "t1",
			AttemptID:   att.ID,
			PayloadID:   "pay-1",
			ContentHash: staged.ContentHash,
			MediaType:   "application/json",
			ByteSize:    staged.ByteSize,
			Published:   true,
		}
		if _, err := s.CommitAttemptAcceptance(ctx, "proj-1", staleAtt, nil); workflow.CodeOf(err) != workflow.ErrCodeStaleLease {
			t.Fatalf("expected stale_lease on wrong epoch, got %v", err)
		}

		// Valid lease epoch commits atomically and makes payload publicly readable
		att.Status = workflow.AttemptStatusAccepted
		att.ValidationStatus = workflow.ValidationStatusPassed
		att.Output = staleAtt.Output
		att.UpdatedAt = now.Add(2 * time.Second)
		if _, err := s.CommitAttemptAcceptance(ctx, "proj-1", att, &workflow.OutboxEvent{
			Type:      "task.accepted",
			Status:    string(workflow.TaskStatusAccepted),
			CreatedAt: att.UpdatedAt,
		}); err != nil {
			t.Fatalf("CommitAttemptAcceptance: %v", err)
		}

		if rec, got, err := s.ReadPayload(ctx, "proj-1", "pay-1", false); err != nil || !rec.Published || string(got) != string(payloadBytes) {
			t.Fatalf("expected published payload after commit, got rec=%+v err=%v", rec, err)
		}

		// Stage an orphan payload and verify CleanupStagedOrphans removes only unpublished ones
		if _, err := s.StagePayload(ctx, workflow.PayloadRecord{
			PayloadID: "pay-orphan",
			RunID:     run.ID,
			ProjectID: "proj-1",
			MediaType: "text/plain",
			CreatedAt: now.Add(-time.Hour),
		}, []byte("abandoned")); err != nil {
			t.Fatalf("StagePayload orphan: %v", err)
		}
		removed, err := s.CleanupStagedOrphans(ctx, "proj-1", now)
		if err != nil || removed != 1 {
			t.Fatalf("CleanupStagedOrphans: removed=%d err=%v", removed, err)
		}
		if _, _, err := s.ReadPayload(ctx, "proj-1", "pay-1", false); err != nil {
			t.Fatalf("committed payload must survive orphan cleanup: %v", err)
		}

		// DeleteRun removes everything
		if err := s.DeleteRun(ctx, "proj-1", run.ID); err != nil {
			t.Fatalf("DeleteRun: %v", err)
		}
		if _, err := s.GetRun(ctx, "proj-1", run.ID); workflow.CodeOf(err) != workflow.ErrCodeNotFound {
			t.Fatalf("expected not_found after DeleteRun, got %v", err)
		}
	})
}

func TestMemoryStoreContract(t *testing.T) {
	runStoreContractSuite(t, func(t *testing.T) workflow.RunStore {
		return store.NewMemoryStore()
	})
}

func TestEncryptedLocalStoreContractAndRestartRecovery(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)

	runStoreContractSuite(t, func(t *testing.T) workflow.RunStore {
		dir := t.TempDir()
		ls, err := store.OpenLocalStore(dir, key)
		if err != nil {
			t.Fatalf("OpenLocalStore: %v", err)
		}
		t.Cleanup(func() { _ = ls.Close() })
		return ls
	})

	// Crash/restart recovery + encryption at rest check
	dir := t.TempDir()
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	ls1, err := store.OpenLocalStore(dir, key)
	if err != nil {
		t.Fatalf("OpenLocalStore 1: %v", err)
	}
	run, plan := makeTestRunAndPlan(t, "run-local-1", "proj-local", workflow.StorageModeLocal, "conn-1", now)
	if _, _, err := ls1.CreateRun(context.Background(), run, &plan); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	gen1 := ls1.WriterGeneration()
	if err := ls1.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}

	// Verify on-disk file is encrypted and does not contain plaintext objective
	rawFile, err := os.ReadFile(filepath.Join(dir, "lma-workflows.db"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(rawFile), "Private secret objective") {
		t.Fatalf("encrypted local workflow store leaked plaintext objective on disk")
	}

	// Wrong key must fail closed
	wrongKey := make([]byte, 32)
	if _, err := store.OpenLocalStore(dir, wrongKey); err == nil {
		t.Fatalf("expected wrong encryption key to fail")
	}

	// Reopen with correct key recovers run and increments writer generation
	ls2, err := store.OpenLocalStore(dir, key)
	if err != nil {
		t.Fatalf("OpenLocalStore 2: %v", err)
	}
	defer func() { _ = ls2.Close() }()
	if ls2.WriterGeneration() != gen1+1 {
		t.Fatalf("expected writer generation %d, got %d", gen1+1, ls2.WriterGeneration())
	}
	recovered, err := ls2.GetRun(context.Background(), "proj-local", "run-local-1")
	if err != nil || recovered.Snapshot.Objective != run.Snapshot.Objective {
		t.Fatalf("recovered run mismatch: err=%v run=%+v", err, recovered)
	}
}

type stubPolicyResolver struct {
	policies map[string]store.ProjectStoragePolicy
	revoked  map[string]bool
}

func (s *stubPolicyResolver) ResolveProjectPolicy(_ context.Context, principalID, projectID string) (store.ProjectStoragePolicy, error) {
	if s.revoked[principalID+":"+projectID] {
		return store.ProjectStoragePolicy{}, workflow.NewError(workflow.ErrCodeForbidden, "project grant revoked")
	}
	pol, ok := s.policies[projectID]
	if !ok {
		return store.ProjectStoragePolicy{}, workflow.NewError(workflow.ErrCodeNotFound, "project not found")
	}
	return pol, nil
}

type stubLocalResolver struct {
	online bool
	cap    *tunnel.DataCapability
	store  workflow.RunStore
}

func (s *stubLocalResolver) ResolveLocalStore(_ context.Context, _ string) (workflow.RunStore, *tunnel.DataCapability, error) {
	if !s.online {
		return nil, nil, workflow.NewError(workflow.ErrCodeStorageOffline, "local connector offline")
	}
	return s.store, s.cap, nil
}

func TestProjectRoutedStoreLocalPrivacyOfflineAndOlderConnector(t *testing.T) {
	ctx := context.Background()
	hosted := store.NewMemoryStore()
	local := store.NewMemoryStore()

	pols := &stubPolicyResolver{
		policies: map[string]store.ProjectStoragePolicy{
			"proj-local": {ProjectID: "proj-local", Mode: workflow.StorageModeLocal, StorageConnectorID: "conn-1"},
		},
		revoked: map[string]bool{},
	}
	localRes := &stubLocalResolver{
		online: false,
		store:  local,
	}
	routed := store.NewProjectRoutedStore(hosted, pols, localRes)

	// 1. Offline local connector must fail closed with ErrCodeStorageOffline, never falling back to hosted
	if _, _, err := routed.ResolveBackend(ctx, "user-1", "proj-local"); workflow.CodeOf(err) != workflow.ErrCodeStorageOffline {
		t.Fatalf("expected storage_offline when local connector offline, got %v", err)
	}

	// 2. Older local connector without WorkflowSchemaVersion fails explicitly with ErrCodeProtocolUnsupported
	localRes.online = true
	localRes.cap = &tunnel.DataCapability{Healthy: true, SchemaVersion: 1, WorkflowSchemaVersion: 0}
	if _, _, err := routed.ResolveBackend(ctx, "user-1", "proj-local"); workflow.CodeOf(err) != workflow.ErrCodeProtocolUnsupported {
		t.Fatalf("expected protocol_unsupported for older connector, got %v", err)
	}

	// 3. Upgraded connector succeeds and writes ONLY to local store
	localRes.cap = &tunnel.DataCapability{Healthy: true, SchemaVersion: 1, WorkflowSchemaVersion: store.WorkflowStoreSchemaVersion}
	backend, _, err := routed.ResolveBackend(ctx, "user-1", "proj-local")
	if err != nil {
		t.Fatalf("ResolveBackend upgraded: %v", err)
	}
	now := time.Now().UTC()
	run, plan := makeTestRunAndPlan(t, "run-priv", "proj-local", workflow.StorageModeLocal, "conn-1", now)
	if _, _, err := backend.CreateRun(ctx, run, &plan); err != nil {
		t.Fatalf("CreateRun local: %v", err)
	}
	routed.RecordOpaqueCoordination(run.ID, run.Scope.ProjectID, "conn-1", run.Status, now)

	// Verify hosted store has ZERO runs for proj-local
	hostedRuns, _ := hosted.ListRuns(ctx, workflow.ListRunsFilter{ProjectID: "proj-local"})
	if len(hostedRuns) != 0 {
		t.Fatalf("private local run spilled into hosted store: %+v", hostedRuns)
	}

	// Verify opaque coordination contains zero private content
	coord, ok := routed.GetOpaqueCoordination(run.ID)
	if !ok {
		t.Fatalf("expected opaque coordination record")
	}
	coordJSON, _ := json.Marshal(coord)
	if strings.Contains(string(coordJSON), "Private secret objective") {
		t.Fatalf("opaque coordination leaked private objective: %s", string(coordJSON))
	}

	// 4. Revoked project grant fails closed immediately
	pols.revoked["user-1:proj-local"] = true
	if _, _, err := routed.ResolveBackend(ctx, "user-1", "proj-local"); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden after project grant revocation, got %v", err)
	}
}

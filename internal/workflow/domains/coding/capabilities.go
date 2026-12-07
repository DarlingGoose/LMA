package coding

import (
	"context"
	"encoding/json"
	"io/fs"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
)

// RegisterCapabilities registers typed isolated coding session capabilities into
// the existing general-purpose capability.Registry.
func RegisterCapabilities(
	reg *capability.Registry,
	mgr *SessionManager,
	connectorID, projectID string,
	sourceResolver func(repoID string) (fs.FS, RepoIdentity, error),
) error {
	bindings := capability.ResourceBindings{
		ConnectorID: connectorID,
		ProjectID:   projectID,
	}

	// 1. coding.session.open
	if err := reg.Register(capability.Descriptor{
		ID:                 "coding.session.open",
		Version:            "1",
		Name:               "Open Isolated Coding Session",
		Description:        "Open an isolated, pinned-snapshot coding session without mounting the original repository writable.",
		InputSchema:        json.RawMessage(`{"type":"object","required":["repo_id"],"properties":{"repo_id":{"type":"string"},"autonomy":{"type":"string","enum":["read_only","suggest","implement","autonomous"]}}}`),
		EffectClass:        workflow.EffectStagedWrite,
		Locality:           capability.LocalityConnector,
		IdempotencySupport: capability.IdempotencyNone,
		Bindings:           bindings,
	}, capability.HandlerFunc(func(_ context.Context, _ reliability.AuthContext, _ capability.Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
		repoID, _ := args["repo_id"].(string)
		autonomyStr, _ := args["autonomy"].(string)
		srcFS, identity, err := sourceResolver(repoID)
		if err != nil {
			return "", nil, err
		}
		sess, err := mgr.OpenSession(OpenSessionRequest{
			RunID:    req.RunID,
			Scope:    req.Scope,
			Repo:     identity,
			SourceFS: srcFS,
			Autonomy: AutonomyLevel(autonomyStr),
		})
		if err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(sess)
		return "application/json", b, nil
	})); err != nil {
		return err
	}

	// 2. coding.file.apply
	if err := reg.Register(capability.Descriptor{
		ID:                 "coding.file.apply",
		Version:            "1",
		Name:               "Apply Isolated File Edit",
		Description:        "Stage or apply a precondition-checked create, edit, rename, or delete inside an isolated coding session.",
		InputSchema:        json.RawMessage(`{"type":"object","required":["session_id","op","path","expected_session_revision"],"properties":{"session_id":{"type":"string"},"op":{"type":"string","enum":["create","edit","delete","rename"]},"path":{"type":"string"},"new_path":{"type":"string"},"expected_base_hash":{"type":"string"},"expected_session_revision":{"type":"integer"},"content":{"type":"string"},"worker_id":{"type":"string"}}}`),
		EffectClass:        workflow.EffectStagedWrite,
		Locality:           capability.LocalityConnector,
		IdempotencySupport: capability.IdempotencyNone,
		Bindings:           bindings,
	}, capability.HandlerFunc(func(_ context.Context, _ reliability.AuthContext, _ capability.Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
		sessID, _ := args["session_id"].(string)
		op, _ := args["op"].(string)
		p, _ := args["path"].(string)
		newPath, _ := args["new_path"].(string)
		baseHash, _ := args["expected_base_hash"].(string)
		content, _ := args["content"].(string)
		workerID, _ := args["worker_id"].(string)
		var rev int
		if rf, ok := args["expected_session_revision"].(float64); ok {
			rev = int(rf)
		}
		receipt, err := mgr.ApplyEdit(req.Scope, sessID, FileEditRequest{
			Op:                      FileChangeOp(op),
			Path:                    p,
			NewPath:                 newPath,
			ExpectedBaseHash:        baseHash,
			ExpectedSessionRevision: rev,
			Content:                 content,
			WorkerID:                workerID,
		})
		if err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(receipt)
		return "application/json", b, nil
	})); err != nil {
		return err
	}

	// 3. coding.session.diff
	if err := reg.Register(capability.Descriptor{
		ID:                 "coding.session.diff",
		Version:            "1",
		Name:               "Export Isolated Session Unified Diff",
		Description:        "Export a canonical unified diff and SHA-256 hash of changes in an isolated coding session.",
		InputSchema:        json.RawMessage(`{"type":"object","required":["session_id"],"properties":{"session_id":{"type":"string"}}}`),
		EffectClass:        workflow.EffectReadOnly,
		Locality:           capability.LocalityConnector,
		IdempotencySupport: capability.IdempotencyKeyed,
		Bindings:           bindings,
	}, capability.HandlerFunc(func(_ context.Context, _ reliability.AuthContext, _ capability.Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
		sessID, _ := args["session_id"].(string)
		exp, err := mgr.ExportDiff(req.Scope, sessID)
		if err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(exp)
		return "application/json", b, nil
	})); err != nil {
		return err
	}

	// 4. coding.session.close
	return reg.Register(capability.Descriptor{
		ID:                 "coding.session.close",
		Version:            "1",
		Name:               "Close Isolated Coding Session",
		Description:        "Close an isolated coding session and remove its temporary workspace.",
		InputSchema:        json.RawMessage(`{"type":"object","required":["session_id"],"properties":{"session_id":{"type":"string"}}}`),
		EffectClass:        workflow.EffectStagedWrite,
		Locality:           capability.LocalityConnector,
		IdempotencySupport: capability.IdempotencyKeyed,
		Bindings:           bindings,
	}, capability.HandlerFunc(func(_ context.Context, _ reliability.AuthContext, _ capability.Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
		sessID, _ := args["session_id"].(string)
		if err := mgr.CloseSession(req.Scope, sessID); err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(map[string]any{"session_id": sessID, "status": SessionClosed})
		return "application/json", b, nil
	}))
}

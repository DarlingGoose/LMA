package engine

import (
	"context"
	"fmt"
	"sort"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
)

// DAGLimits bounds plan complexity to keep execution deterministic and bounded.
type DAGLimits struct {
	MaxTasks       int
	MaxDepth       int
	MaxFanOut      int
	MaxSchemaBytes int
}

// DefaultDAGLimits returns conservative default plan limits.
func DefaultDAGLimits() DAGLimits {
	return DAGLimits{
		MaxTasks:       workflow.DefaultMaxTasksPerPlan,
		MaxDepth:       workflow.DefaultMaxPlanDepth,
		MaxFanOut:      workflow.DefaultMaxFanOut,
		MaxSchemaBytes: workflow.DefaultMaxSchemaBytes,
	}
}

func (l DAGLimits) withDefaults() DAGLimits {
	def := DefaultDAGLimits()
	if l.MaxTasks <= 0 {
		l.MaxTasks = def.MaxTasks
	}
	if l.MaxDepth <= 0 {
		l.MaxDepth = def.MaxDepth
	}
	if l.MaxFanOut <= 0 {
		l.MaxFanOut = def.MaxFanOut
	}
	if l.MaxSchemaBytes <= 0 {
		l.MaxSchemaBytes = def.MaxSchemaBytes
	}
	return l
}

// ValidatedDAG is an immutable, pre-validated representation of a PlanRevision.
type ValidatedDAG struct {
	Plan       workflow.PlanRevision
	TasksByID  map[string]workflow.TaskSpec
	Dependents map[string][]string        // taskID -> sorted downstream taskIDs
	Ancestors  map[string]map[string]bool // taskID -> set of transitive ancestor taskIDs
	Depth      map[string]int             // taskID -> longest path depth (root = 1)
	TopoOrder  []string                   // deterministic topological order
}

// ValidatePlan performs fail-closed structural, graph, reference, capability,
// and deliverable validation before any execution effect may occur.
func ValidatePlan(
	ctx context.Context,
	auth reliability.AuthContext,
	scope workflow.Scope,
	plan workflow.PlanRevision,
	catalog workflow.CapabilityCatalog,
	limits DAGLimits,
) (*ValidatedDAG, error) {
	limits = limits.withDefaults()
	if err := scope.Validate(); err != nil {
		return nil, err
	}
	if err := plan.Validate(scope.ProjectID); err != nil {
		return nil, err
	}
	if len(plan.Tasks) > limits.MaxTasks {
		return nil, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("plan has %d tasks, exceeding limit %d", len(plan.Tasks), limits.MaxTasks))
	}

	tasksByID := make(map[string]workflow.TaskSpec, len(plan.Tasks))
	inDegree := make(map[string]int, len(plan.Tasks))
	dependents := make(map[string][]string, len(plan.Tasks))

	for _, t := range plan.Tasks {
		if _, dup := tasksByID[t.ID]; dup {
			return nil, workflow.FieldError(workflow.ErrCodePlanInvalid, "plan.tasks", fmt.Sprintf("duplicate task id %q", t.ID))
		}
		if len(t.ExpectedOutput.Schema) > limits.MaxSchemaBytes {
			return nil, workflow.FieldError(workflow.ErrCodePayloadTooLarge, "task.expected_output.schema", fmt.Sprintf("task %q schema exceeds %d bytes", t.ID, limits.MaxSchemaBytes))
		}
		tasksByID[t.ID] = t
		inDegree[t.ID] = 0
	}

	// Verify dependencies exist, no self-deps, no duplicate deps, bounded fan-out.
	for _, t := range plan.Tasks {
		seenDep := make(map[string]bool, len(t.Dependencies))
		for _, dep := range t.Dependencies {
			if dep == t.ID {
				return nil, workflow.NewError(workflow.ErrCodeCycleDetected, fmt.Sprintf("task %q cannot depend on itself", t.ID))
			}
			if _, ok := tasksByID[dep]; !ok {
				return nil, workflow.FieldError(workflow.ErrCodePlanInvalid, "task.dependencies", fmt.Sprintf("task %q depends on unknown task %q", t.ID, dep))
			}
			if seenDep[dep] {
				continue
			}
			seenDep[dep] = true
			inDegree[t.ID]++
			dependents[dep] = append(dependents[dep], t.ID)
		}
	}

	for id, deps := range dependents {
		sort.Strings(deps)
		dependents[id] = deps
		if len(deps) > limits.MaxFanOut {
			return nil, workflow.NewError(workflow.ErrCodePlanInvalid, fmt.Sprintf("task %q fan-out %d exceeds limit %d", id, len(deps), limits.MaxFanOut))
		}
	}

	// Deterministic Kahn's topological sort with lexicographical tie-break.
	ready := make([]string, 0, len(plan.Tasks))
	for id, deg := range inDegree {
		if deg == 0 {
			ready = append(ready, id)
		}
	}
	sort.Strings(ready)

	topo := make([]string, 0, len(plan.Tasks))
	for len(ready) > 0 {
		curr := ready[0]
		ready = ready[1:]
		topo = append(topo, curr)
		for _, next := range dependents[curr] {
			inDegree[next]--
			if inDegree[next] == 0 {
				ready = insertSorted(ready, next)
			}
		}
	}
	if len(topo) != len(plan.Tasks) {
		return nil, workflow.NewError(workflow.ErrCodeCycleDetected, "workflow plan contains a dependency cycle")
	}

	// Compute transitive ancestors and depth along topological order.
	ancestors := make(map[string]map[string]bool, len(plan.Tasks))
	depth := make(map[string]int, len(plan.Tasks))
	for _, id := range topo {
		t := tasksByID[id]
		anc := make(map[string]bool)
		maxParentDepth := 0
		for _, dep := range t.Dependencies {
			anc[dep] = true
			for a := range ancestors[dep] {
				anc[a] = true
			}
			if depth[dep] > maxParentDepth {
				maxParentDepth = depth[dep]
			}
		}
		ancestors[id] = anc
		depth[id] = maxParentDepth + 1
		if depth[id] > limits.MaxDepth {
			return nil, workflow.NewError(workflow.ErrCodePlanInvalid, fmt.Sprintf("plan depth %d at task %q exceeds limit %d", depth[id], id, limits.MaxDepth))
		}
	}

	// Validate typed InputRefs are restricted to ancestors or valid initial inputs,
	// and capabilities are known and authorized when a catalog is supplied.
	for _, id := range topo {
		t := tasksByID[id]
		for _, in := range t.Inputs {
			if err := in.Validate(scope.ProjectID); err != nil {
				return nil, err
			}
			if in.Kind == workflow.InputRefUpstreamOutput {
				if !ancestors[id][in.TaskID] {
					return nil, workflow.FieldError(
						workflow.ErrCodeMalformedRef,
						"task.inputs",
						fmt.Sprintf("task %q input %q references non-ancestor task %q", id, in.Name, in.TaskID),
					)
				}
				srcTask := tasksByID[in.TaskID]
				if srcTask.ExpectedOutput.OutputName != in.OutputName {
					return nil, workflow.FieldError(
						workflow.ErrCodeMalformedRef,
						"task.inputs",
						fmt.Sprintf("task %q input %q expects output %q from task %q, which produces %q", id, in.Name, in.OutputName, in.TaskID, srcTask.ExpectedOutput.OutputName),
					)
				}
			}
		}
		if t.Capability != nil && catalog != nil {
			summary, ok, err := catalog.Resolve(ctx, auth, scope, t.Capability.CapabilityID)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, workflow.NewError(workflow.ErrCodeCapabilityNotFound, fmt.Sprintf("task %q references unknown capability %q", id, t.Capability.CapabilityID))
			}
			if t.Capability.Version != "" && summary.Version != t.Capability.Version {
				return nil, workflow.NewError(workflow.ErrCodeUnsupportedVersion, fmt.Sprintf("task %q capability %q version mismatch", id, t.Capability.CapabilityID))
			}
		}
	}

	// Validate deliverable reachability.
	for _, del := range plan.Deliverables {
		src, ok := tasksByID[del.SourceTaskID]
		if !ok {
			return nil, workflow.FieldError(workflow.ErrCodeDeliverableMissing, "plan.deliverables", fmt.Sprintf("deliverable %q references unknown task %q", del.Name, del.SourceTaskID))
		}
		if src.ExpectedOutput.OutputName != del.OutputName {
			return nil, workflow.FieldError(workflow.ErrCodeDeliverableMissing, "plan.deliverables", fmt.Sprintf("deliverable %q expects output %q from task %q (produces %q)", del.Name, del.OutputName, src.ID, src.ExpectedOutput.OutputName))
		}
		if del.Required && src.Optional {
			return nil, workflow.FieldError(workflow.ErrCodePlanInvalid, "plan.deliverables", fmt.Sprintf("required deliverable %q cannot be produced by optional task %q", del.Name, src.ID))
		}
	}

	return &ValidatedDAG{
		Plan:       plan,
		TasksByID:  tasksByID,
		Dependents: dependents,
		Ancestors:  ancestors,
		Depth:      depth,
		TopoOrder:  topo,
	}, nil
}

// ReadyTasks returns deterministically ordered (lexicographical by TaskID)
// tasks whose dependencies are satisfied and are eligible to be leased.
func (d *ValidatedDAG) ReadyTasks(states map[string]workflow.TaskState) []string {
	ready := make([]string, 0)
	for _, id := range d.TopoOrder {
		st, ok := states[id]
		if !ok {
			continue
		}
		if st.Status != workflow.TaskStatusPending && st.Status != workflow.TaskStatusReady {
			continue
		}
		t := d.TasksByID[id]
		allSatisfied := true
		for _, depID := range t.Dependencies {
			depState := states[depID]
			depSpec := d.TasksByID[depID]
			if depState.Status == workflow.TaskStatusAccepted {
				continue
			}
			if depSpec.Optional && depState.Status == workflow.TaskStatusSkipped {
				continue
			}
			allSatisfied = false
			break
		}
		if allSatisfied {
			ready = append(ready, id)
		}
	}
	sort.Strings(ready)
	return ready
}

// SkippableOptionalTasks returns optional pending/ready tasks whose upstream
// dependency has terminally failed, been skipped, canceled, or entered unknown_effect.
func (d *ValidatedDAG) SkippableOptionalTasks(states map[string]workflow.TaskState) []string {
	out := make([]string, 0)
	for _, id := range d.TopoOrder {
		st, ok := states[id]
		if !ok || (st.Status != workflow.TaskStatusPending && st.Status != workflow.TaskStatusReady) {
			continue
		}
		t := d.TasksByID[id]
		if !t.Optional {
			continue
		}
		for _, depID := range t.Dependencies {
			depSt := states[depID].Status
			if depSt == workflow.TaskStatusFailed || depSt == workflow.TaskStatusSkipped || depSt == workflow.TaskStatusCanceled || depSt == workflow.TaskStatusUnknownEffect {
				out = append(out, id)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

func insertSorted(sorted []string, val string) []string {
	i := sort.SearchStrings(sorted, val)
	sorted = append(sorted, "")
	copy(sorted[i+1:], sorted[i:])
	sorted[i] = val
	return sorted
}

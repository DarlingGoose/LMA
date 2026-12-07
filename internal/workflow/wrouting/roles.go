package wrouting

import (
	"fmt"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/routing"
	"github.com/DarlingGoose/lma/internal/workflow"
)

// RoleConstraints defines routing hints and minimum capabilities for a workflow ModelRole.
type RoleConstraints struct {
	Role                    workflow.ModelRole
	ReliabilityRole         reliability.WorkloadRole
	RoutingRole             routing.WorkloadRole
	RequiredCapabilities    []string
	RequireStructuredOutput bool
	RequireToolCalling      bool
	MinContextTokens        int
	AllowNoToolsFallback    bool
}

// DefaultConstraintsForRole returns conservative capability hints for a workflow ModelRole.
// It maps strictly to known reliability.WorkloadRole values and fails closed on unknown roles.
func DefaultConstraintsForRole(role workflow.ModelRole) (RoleConstraints, error) {
	relRole, ok := role.ToReliabilityRole()
	if !ok {
		return RoleConstraints{}, workflow.FieldError(workflow.ErrCodeInvalidContract, "model.role", fmt.Sprintf("unknown workflow model role %q", role))
	}
	rc := RoleConstraints{
		Role:                 role,
		ReliabilityRole:      relRole,
		RoutingRole:          routing.WorkloadRole(relRole),
		AllowNoToolsFallback: true,
	}
	switch role {
	case workflow.ModelRolePlanner:
		rc.RequireStructuredOutput = true
		rc.MinContextTokens = 4096
	case workflow.ModelRoleExtractor:
		rc.RequireStructuredOutput = true
		rc.MinContextTokens = 4096
	case workflow.ModelRoleReviewer:
		rc.RequireStructuredOutput = true
		rc.MinContextTokens = 4096
	case workflow.ModelRoleRepairer:
		rc.RequireStructuredOutput = true
		rc.MinContextTokens = 4096
	case workflow.ModelRoleResearcher:
		rc.MinContextTokens = 4096
	case workflow.ModelRoleGenerator, workflow.ModelRoleSynthesizer:
		rc.MinContextTokens = 4096
	}
	return rc, nil
}

// MergeTaskRequirement merges explicit TaskSpec.ModelRequirement constraints onto
// the role defaults, preserving any stricter requirement from the task.
func MergeTaskRequirement(req *workflow.ModelRequirement) (RoleConstraints, error) {
	role := workflow.ModelRoleGenerator
	if req != nil && req.Role != "" {
		role = req.Role
	}
	rc, err := DefaultConstraintsForRole(role)
	if err != nil {
		return RoleConstraints{}, err
	}
	if req == nil {
		return rc, nil
	}
	if req.RequireStructuredOutput {
		rc.RequireStructuredOutput = true
	}
	if req.RequireToolCalling {
		rc.RequireToolCalling = true
		rc.AllowNoToolsFallback = false
		rc.RequiredCapabilities = appendUnique(rc.RequiredCapabilities, "tools")
	}
	if req.MinContextTokens > rc.MinContextTokens {
		rc.MinContextTokens = req.MinContextTokens
	}
	return rc, nil
}

func appendUnique(list []string, val string) []string {
	for _, existing := range list {
		if existing == val {
			return list
		}
	}
	return append(list, val)
}

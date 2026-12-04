package routing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	DefaultMaxSubtasks = 6
	MaxAllowedSubtasks = 12
)

type DividedRoleSpec struct {
	Name        string `json:"name"`
	Prompt      string `json:"prompt"`
	ConnectorID string `json:"connector_id"` // explicit ID or "auto"
	Model       string `json:"model"`
}

type DividedBudget struct {
	MaxSubtasks    int `json:"max_subtasks,omitempty"`
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

type DividedTaskRequest struct {
	Mode          string            `json:"mode"` // "sequential" | "parallel"
	Prompt        string            `json:"prompt"`
	Roles         []DividedRoleSpec `json:"roles"`
	Synthesizer   *DividedRoleSpec  `json:"synthesizer,omitempty"`
	Budget        DividedBudget     `json:"budget,omitempty"`
	ProjectID     string            `json:"project_id,omitempty"`
	TurnID        string            `json:"turn_id,omitempty"`
}

type DividedSubtaskResult struct {
	Role        string `json:"role"`
	ConnectorID string `json:"connector_id"`
	DeviceName  string `json:"device_name,omitempty"`
	Model       string `json:"model"`
	Status      string `json:"status"` // completed | failed | cancelled
	Output      string `json:"output,omitempty"`
	Error       string `json:"error,omitempty"`
	DurationMs  int64  `json:"duration_ms"`
}

type DividedTaskResult struct {
	Mode             string                 `json:"mode"`
	Subtasks         []DividedSubtaskResult `json:"subtasks"`
	FinalAnswer      string                 `json:"final_answer"`
	FinalModel       string                 `json:"final_model"`
	FinalConnectorID string                 `json:"final_connector_id"`
	Cancelled        bool                   `json:"cancelled,omitempty"`
}

// SubtaskExecutor runs a single role's prompt against the chosen connector & model.
type SubtaskExecutor func(ctx context.Context, role DividedRoleSpec, input string) (output string, actualConnectorID string, deviceName string, err error)

// SubtaskObserver receives lifecycle events for live SSE streaming.
type SubtaskObserver func(event string, payload map[string]any)

func RunDividedTask(ctx context.Context, req DividedTaskRequest, exec SubtaskExecutor, observe SubtaskObserver) (DividedTaskResult, error) {
	if len(req.Roles) == 0 {
		return DividedTaskResult{}, errors.New("at least one role is required for divided work")
	}
	maxSub := req.Budget.MaxSubtasks
	if maxSub <= 0 {
		maxSub = DefaultMaxSubtasks
	}
	if maxSub > MaxAllowedSubtasks {
		maxSub = MaxAllowedSubtasks
	}
	if len(req.Roles) > maxSub {
		return DividedTaskResult{}, fmt.Errorf("role count %d exceeds orchestration budget max_subtasks=%d", len(req.Roles), maxSub)
	}

	timeout := time.Duration(req.Budget.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "parallel" {
		mode = "sequential"
	}

	emit := func(event string, payload map[string]any) {
		if observe != nil {
			observe(event, payload)
		}
	}

	results := make([]DividedSubtaskResult, len(req.Roles))

	if mode == "parallel" {
		var wg sync.WaitGroup
		for i, role := range req.Roles {
			wg.Add(1)
			go func(idx int, r DividedRoleSpec) {
				defer wg.Done()
				start := time.Now()
				emit("subtask_started", map[string]any{
					"index":        idx,
					"role":         r.Name,
					"model":        r.Model,
					"connector_id": r.ConnectorID,
				})
				subPrompt := composeRolePrompt(r, req.Prompt, "")
				out, connID, devName, err := exec(runCtx, r, subPrompt)
				dur := time.Since(start).Milliseconds()
				if err != nil {
					status := "failed"
					if errors.Is(err, context.Canceled) || runCtx.Err() != nil {
						status = "cancelled"
					}
					results[idx] = DividedSubtaskResult{
						Role:        r.Name,
						ConnectorID: connID,
						DeviceName:  devName,
						Model:       r.Model,
						Status:      status,
						Error:       err.Error(),
						DurationMs:  dur,
					}
					emit("subtask_"+status, map[string]any{
						"index":        idx,
						"role":         r.Name,
						"model":        r.Model,
						"connector_id": connID,
						"error":        err.Error(),
					})
					return
				}
				results[idx] = DividedSubtaskResult{
					Role:        r.Name,
					ConnectorID: connID,
					DeviceName:  devName,
					Model:       r.Model,
					Status:      "completed",
					Output:      out,
					DurationMs:  dur,
				}
				emit("subtask_finished", map[string]any{
					"index":        idx,
					"role":         r.Name,
					"model":        r.Model,
					"connector_id": connID,
					"device_name":  devName,
					"output":       out,
					"duration_ms":  dur,
				})
			}(i, role)
		}
		wg.Wait()
	} else {
		var priorContext strings.Builder
		for i, r := range req.Roles {
			if runCtx.Err() != nil {
				results[i] = DividedSubtaskResult{
					Role:   r.Name,
					Model:  r.Model,
					Status: "cancelled",
					Error:  runCtx.Err().Error(),
				}
				emit("subtask_cancelled", map[string]any{"index": i, "role": r.Name, "model": r.Model})
				continue
			}
			start := time.Now()
			emit("subtask_started", map[string]any{
				"index":        i,
				"role":         r.Name,
				"model":        r.Model,
				"connector_id": r.ConnectorID,
			})
			subPrompt := composeRolePrompt(r, req.Prompt, priorContext.String())
			out, connID, devName, err := exec(runCtx, r, subPrompt)
			dur := time.Since(start).Milliseconds()
			if err != nil {
				status := "failed"
				if errors.Is(err, context.Canceled) || runCtx.Err() != nil {
					status = "cancelled"
				}
				results[i] = DividedSubtaskResult{
					Role:        r.Name,
					ConnectorID: connID,
					DeviceName:  devName,
					Model:       r.Model,
					Status:      status,
					Error:       err.Error(),
					DurationMs:  dur,
				}
				emit("subtask_"+status, map[string]any{
					"index":        i,
					"role":         r.Name,
					"model":        r.Model,
					"connector_id": connID,
					"error":        err.Error(),
				})
				if status == "cancelled" {
					break
				}
				continue
			}
			results[i] = DividedSubtaskResult{
				Role:        r.Name,
				ConnectorID: connID,
				DeviceName:  devName,
				Model:       r.Model,
				Status:      "completed",
				Output:      out,
				DurationMs:  dur,
			}
			priorContext.WriteString(fmt.Sprintf("\n[%s (%s)]:\n%s\n", r.Name, r.Model, out))
			emit("subtask_finished", map[string]any{
				"index":        i,
				"role":         r.Name,
				"model":        r.Model,
				"connector_id": connID,
				"device_name":  devName,
				"output":       out,
				"duration_ms":  dur,
			})
		}
	}

	if runCtx.Err() != nil {
		return DividedTaskResult{
			Mode:      mode,
			Subtasks:  results,
			Cancelled: true,
		}, runCtx.Err()
	}

	// Produce final answer with explicit model provenance.
	var finalAnswer, finalModel, finalConn string
	if req.Synthesizer != nil && strings.TrimSpace(req.Synthesizer.Model) != "" {
		var combined strings.Builder
		for _, sub := range results {
			combined.WriteString(fmt.Sprintf("### %s (%s)\n%s\n\n", sub.Role, sub.Model, sub.Output))
		}
		synthPrompt := composeRolePrompt(*req.Synthesizer, req.Prompt, combined.String())
		out, connID, _, err := exec(runCtx, *req.Synthesizer, synthPrompt)
		if err != nil {
			return DividedTaskResult{Mode: mode, Subtasks: results}, err
		}
		finalModel = req.Synthesizer.Model
		finalConn = connID
		finalAnswer = fmt.Sprintf("%s\n\n---\n*Synthesized by `%s` on connector `%s`.*", out, finalModel, finalConn)
	} else {
		var sb strings.Builder
		for _, sub := range results {
			if sub.Status == "completed" {
				finalModel = sub.Model
				finalConn = sub.ConnectorID
				sb.WriteString(fmt.Sprintf("### %s (`%s`)\n%s\n\n", sub.Role, sub.Model, sub.Output))
			}
		}
		finalAnswer = strings.TrimSpace(sb.String())
	}

	return DividedTaskResult{
		Mode:             mode,
		Subtasks:         results,
		FinalAnswer:      finalAnswer,
		FinalModel:       finalModel,
		FinalConnectorID: finalConn,
	}, nil
}

func composeRolePrompt(role DividedRoleSpec, userPrompt, prior string) string {
	var sb strings.Builder
	if role.Name != "" {
		sb.WriteString(fmt.Sprintf("Role: %s\n", role.Name))
	}
	if strings.TrimSpace(role.Prompt) != "" {
		sb.WriteString(strings.TrimSpace(role.Prompt) + "\n\n")
	}
	sb.WriteString("Task:\n" + userPrompt)
	if strings.TrimSpace(prior) != "" {
		sb.WriteString("\n\nPrior subtask outputs:\n" + prior)
	}
	return sb.String()
}

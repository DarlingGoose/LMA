package chat

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/contextsize"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/DarlingGoose/lma/internal/workspace"
)

func (s *Service) listOnlineModelConnectors(ctx context.Context, actor authz.Principal) ([]tunnel.ConnectorRecord, error) {
	recs, err := s.Connectors.ListByOwner(ctx, actor.UserID)
	if err != nil {
		return nil, err
	}
	seenID := make(map[string]bool, len(recs))
	for _, r := range recs {
		seenID[r.ID] = true
	}
	if s.Shares != nil {
		if sharedRecs, serr := s.Shares.ListAccessibleSharedConnectors(ctx, actor.UserID); serr == nil {
			for _, sr := range sharedRecs {
				if !seenID[sr.ID] {
					seenID[sr.ID] = true
					recs = append(recs, sr)
				}
			}
		}
	}
	now := time.Now().UTC()
	out := make([]tunnel.ConnectorRecord, 0, len(recs))
	for _, rec := range recs {
		if !rec.IsRoutable(now) || rec.Capabilities.Ollama == nil || len(rec.Capabilities.Ollama.Models) == 0 {
			continue
		}
		if err := s.Policy.Check(ctx, actor, authz.Resource{
			ScopeKind:   authz.UserScope,
			ScopeID:     rec.OwnerUserID,
			ConnectorID: rec.ID,
		}, authz.ModelUse); err != nil {
			continue
		}
		if rec.OwnerUserID != actor.UserID && s.Shares != nil {
			allowed, allModels := s.Shares.AllowedModelsForRecipient(ctx, actor.UserID, rec.ID)
			if !allModels {
				filtered := make([]tunnel.ModelInfo, 0, len(rec.Capabilities.Ollama.Models))
				for _, m := range rec.Capabilities.Ollama.Models {
					if allowed[strings.ToLower(strings.TrimSpace(m.Name))] {
						filtered = append(filtered, m)
					}
				}
				if len(filtered) == 0 {
					continue
				}
				ollamaCopy := *rec.Capabilities.Ollama
				ollamaCopy.Models = filtered
				rec.Capabilities.Ollama = &ollamaCopy
			}
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].DeviceName) < strings.ToLower(out[j].DeviceName)
	})
	return out, nil
}

func (s *Service) runBuiltinListDevices(
	ctx context.Context,
	actor authz.Principal,
	activeConnectorID string,
) (string, error) {
	recs, err := s.Connectors.ListByOwner(ctx, actor.UserID)
	if err != nil {
		return "", err
	}
	seenID := make(map[string]bool, len(recs))
	for _, r := range recs {
		seenID[r.ID] = true
	}
	if s.Shares != nil {
		if sharedRecs, serr := s.Shares.ListAccessibleSharedConnectors(ctx, actor.UserID); serr == nil {
			for _, sr := range sharedRecs {
				if !seenID[sr.ID] {
					seenID[sr.ID] = true
					recs = append(recs, sr)
				}
			}
		}
	}
	now := time.Now().UTC()
	var online []tunnel.ConnectorRecord
	for _, rec := range recs {
		if rec.IsRoutable(now) {
			online = append(online, rec)
		}
	}
	if len(online) == 0 {
		return "No online connected devices were found.", nil
	}
	sort.Slice(online, func(i, j int) bool {
		return strings.ToLower(online[i].DeviceName) < strings.ToLower(online[j].DeviceName)
	})

	var sb strings.Builder
	fmt.Fprintf(&sb, "Online connected devices (%d):\n", len(online))
	for _, rec := range online {
		capVal := rec.Capacity
		if capVal <= 0 {
			capVal = 1
		}
		ownerTag := "owned"
		if rec.OwnerUserID != actor.UserID {
			ownerTag = "shared"
		}
		activeTag := ""
		if rec.ID == activeConnectorID {
			activeTag = " [CURRENT CHAT DEVICE]"
		}
		var hwParts []string
		if hw := rec.Capabilities.Hardware; hw != nil {
			if hw.VRAMTotalBytes != nil && *hw.VRAMTotalBytes > 0 {
				hwParts = append(hwParts, fmt.Sprintf("%.1f GB VRAM", float64(*hw.VRAMTotalBytes)/(1024*1024*1024)))
			}
			if hw.RAMTotalBytes != nil && *hw.RAMTotalBytes > 0 {
				hwParts = append(hwParts, fmt.Sprintf("%.1f GB RAM", float64(*hw.RAMTotalBytes)/(1024*1024*1024)))
			}
		}
		hwStr := ""
		if len(hwParts) > 0 {
			hwStr = ", " + strings.Join(hwParts, ", ")
		}

		var svcs []string
		if rec.Capabilities.Ollama != nil && len(rec.Capabilities.Ollama.Models) > 0 {
			svcs = append(svcs, fmt.Sprintf("ollama(%d models, %d loaded)", len(rec.Capabilities.Ollama.Models), len(rec.Capabilities.Ollama.RunningModels)))
		}
		if rec.Capabilities.Files != nil && rec.Capabilities.Files.Enabled {
			flags := []string{"read"}
			if rec.Capabilities.Files.AllowWrite {
				flags = append(flags, "write")
			}
			if rec.Capabilities.Files.AllowExecute {
				flags = append(flags, "sandbox-exec")
			}
			svcs = append(svcs, fmt.Sprintf("files(%s)", strings.Join(flags, "/")))
		}
		if rec.Capabilities.OpenCode != nil && rec.Capabilities.OpenCode.Enabled {
			if len(rec.Capabilities.OpenCode.Repos) > 0 {
				svcs = append(svcs, fmt.Sprintf("opencode(%s)", strings.Join(rec.Capabilities.OpenCode.Repos, ", ")))
			} else {
				svcs = append(svcs, "opencode")
			}
		}
		if rec.Capabilities.MCP != nil && len(rec.Capabilities.MCP.Servers) > 0 {
			svcs = append(svcs, fmt.Sprintf("mcp/plugins(%d servers)", len(rec.Capabilities.MCP.Servers)))
		}
		if rec.Capabilities.Data != nil && rec.Capabilities.Data.Healthy {
			svcs = append(svcs, "data")
		}
		if len(svcs) == 0 && len(rec.Capabilities.Services) > 0 {
			svcs = append(svcs, rec.Capabilities.Services...)
		}
		fmt.Fprintf(&sb, "- %q (connector_id=%s, %s, load=%d/%d%s)%s — services: %s\n",
			rec.DeviceName, rec.ID, ownerTag, rec.ActiveCount, capVal, hwStr, activeTag, strings.Join(svcs, "; "))
	}
	return strings.TrimSpace(sb.String()), nil
}

func formatTokensShort(tokens int) string {
	if tokens <= 0 {
		return "unknown"
	}
	if tokens >= 1024 {
		return fmt.Sprintf("%dk", tokens/1024)
	}
	return fmt.Sprintf("%d", tokens)
}

func (s *Service) runBuiltinListModels(
	ctx context.Context,
	actor authz.Principal,
	proj workspace.Project,
	activeConnectorID, activeModel string,
	activeCtxTokens int,
) (string, error) {
	recs, err := s.listOnlineModelConnectors(ctx, actor)
	if err != nil {
		return "", err
	}
	if len(recs) == 0 {
		return "No online Ollama devices with available models were found.", nil
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Current turn: model=%s, connector_id=%s, context=%s\n\nOnline devices and models:\n",
		activeModel, activeConnectorID, formatTokensShort(activeCtxTokens))
	for _, rec := range recs {
		capVal := rec.Capacity
		if capVal <= 0 {
			capVal = 1
		}
		hwNote := ""
		if hw := rec.Capabilities.Hardware; hw != nil {
			var parts []string
			if hw.VRAMTotalBytes != nil && *hw.VRAMTotalBytes > 0 {
				parts = append(parts, fmt.Sprintf("%.1f GB VRAM", float64(*hw.VRAMTotalBytes)/(1024*1024*1024)))
			}
			if hw.RAMTotalBytes != nil && *hw.RAMTotalBytes > 0 {
				parts = append(parts, fmt.Sprintf("%.1f GB RAM", float64(*hw.RAMTotalBytes)/(1024*1024*1024)))
			}
			if len(parts) > 0 {
				hwNote = " · " + strings.Join(parts, ", ")
			}
		}
		activeTag := ""
		if rec.ID == activeConnectorID {
			activeTag = " [CURRENT DEVICE]"
		}
		fmt.Fprintf(&sb, "- Device %q (connector_id=%s, load=%d/%d%s)%s:\n",
			rec.DeviceName, rec.ID, rec.ActiveCount, capVal, hwNote, activeTag)

		loadedSet := make(map[string]tunnel.RunningModel)
		for _, rm := range rec.Capabilities.Ollama.RunningModels {
			loadedSet[rm.Name] = rm
		}
		shown := 0
		for _, m := range rec.Capabilities.Ollama.Models {
			if !proj.IsModelAllowed(m.Name) {
				continue
			}
			shown++
			var rmPtr *tunnel.RunningModel
			if rm, ok := loadedSet[m.Name]; ok {
				rmCopy := rm
				rmPtr = &rmCopy
			}
			recCtx := m.RecommendedContextLength
			if recCtx <= 0 {
				recCtx = contextsize.RecommendMax(rec.Capabilities.Hardware, m, rmPtr)
			}
			var meta []string
			if m.ParameterSize != "" {
				meta = append(meta, m.ParameterSize)
			}
			if m.Quantization != "" {
				meta = append(meta, m.Quantization)
			}
			if m.Size > 0 {
				meta = append(meta, fmt.Sprintf("%.1f GB", float64(m.Size)/(1024*1024*1024)))
			}
			if recCtx > 0 {
				meta = append(meta, "rec_ctx="+formatTokensShort(recCtx))
			}
			if m.MaxContextLength > 0 {
				meta = append(meta, "max_ctx="+formatTokensShort(m.MaxContextLength))
			}
			if rmPtr != nil {
				meta = append(meta, "LOADED")
			}
			if rec.ID == activeConnectorID && m.Name == activeModel {
				meta = append(meta, "CURRENT")
			}
			fmt.Fprintf(&sb, "    * %s (%s)\n", m.Name, strings.Join(meta, ", "))
		}
		if shown == 0 {
			sb.WriteString("    (no models allowed by project policy)\n")
		}
	}
	return sb.String(), nil
}

func (s *Service) resolveDeviceAndModelForSwitch(
	ctx context.Context,
	actor authz.Principal,
	proj workspace.Project,
	modelName, deviceHint string,
) (*tunnel.ConnectorRecord, int, int, int, error) {
	targetModel := strings.TrimSpace(modelName)
	if targetModel == "" {
		return nil, 0, 0, 0, errors.New("model is required")
	}
	if !proj.IsModelAllowed(targetModel) {
		return nil, 0, 0, 0, fmt.Errorf("model %q is not allowed in this project", targetModel)
	}
	recs, err := s.listOnlineModelConnectors(ctx, actor)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	hint := strings.TrimSpace(deviceHint)
	hasModel := func(rec tunnel.ConnectorRecord) bool {
		if rec.Capabilities.Ollama == nil {
			return false
		}
		for _, m := range rec.Capabilities.Ollama.Models {
			if m.Name == targetModel {
				return true
			}
		}
		return false
	}

	var chosen *tunnel.ConnectorRecord
	if hint != "" && !strings.EqualFold(hint, "auto") {
		for i := range recs {
			if recs[i].ID == hint || strings.EqualFold(strings.TrimSpace(recs[i].DeviceName), hint) {
				if !hasModel(recs[i]) {
					return nil, 0, 0, 0, fmt.Errorf("device %q does not have model %q installed", recs[i].DeviceName, targetModel)
				}
				chosen = &recs[i]
				break
			}
		}
		if chosen == nil {
			return nil, 0, 0, 0, fmt.Errorf("online device %q not found or unavailable", hint)
		}
	} else {
		_, connRec, rerr := s.resolveChatRoute(ctx, actor, "auto", targetModel, "", nil, nil)
		if rerr != nil || connRec == nil {
			return nil, 0, 0, 0, fmt.Errorf("no online device currently has model %q available", targetModel)
		}
		chosen = connRec
	}

	alloc, maxCtx, recCtx := contextsize.ForModel(&chosen.Capabilities, targetModel)
	return chosen, alloc, maxCtx, recCtx, nil
}

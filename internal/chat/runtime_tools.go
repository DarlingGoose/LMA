package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/contextsize"
	"github.com/DarlingGoose/lma/internal/models"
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

func validatePullModelName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("model name is required")
	}
	if len(name) > 256 || strings.ContainsAny(name, " \t\r\n?#") || strings.Contains(name, "..") {
		return "", fmt.Errorf("invalid model name %q", name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("invalid model name %q", name)
		}
	}
	return name, nil
}

func (s *Service) listManageableOllamaConnectors(ctx context.Context, actor authz.Principal) ([]tunnel.ConnectorRecord, error) {
	recs, err := s.Connectors.ListByOwner(ctx, actor.UserID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	out := make([]tunnel.ConnectorRecord, 0, len(recs))
	for _, rec := range recs {
		if !rec.IsRoutable(now) {
			continue
		}
		if rec.Capabilities.Ollama == nil && !connectorHasService(rec, "ollama") {
			continue
		}
		if err := s.Policy.Check(ctx, actor, authz.Resource{
			ScopeKind:   authz.UserScope,
			ScopeID:     rec.OwnerUserID,
			ConnectorID: rec.ID,
		}, authz.ModelManage); err != nil {
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].DeviceName) < strings.ToLower(out[j].DeviceName)
	})
	return out, nil
}

func connectorHasInstalledModel(rec tunnel.ConnectorRecord, modelName string) bool {
	if rec.Capabilities.Ollama == nil {
		return false
	}
	target := strings.ToLower(strings.TrimSpace(modelName))
	targetWithLatest := target
	if !strings.Contains(target, ":") {
		targetWithLatest = target + ":latest"
	}
	for _, m := range rec.Capabilities.Ollama.Models {
		mn := strings.ToLower(strings.TrimSpace(m.Name))
		if mn == target || mn == targetWithLatest {
			return true
		}
	}
	return false
}

func (s *Service) resolveDeviceForModelPull(
	ctx context.Context,
	actor authz.Principal,
	proj workspace.Project,
	activeConnectorID, modelName, deviceHint string,
) (*tunnel.ConnectorRecord, bool, error) {
	targetModel, err := validatePullModelName(modelName)
	if err != nil {
		return nil, false, err
	}
	if !proj.IsModelAllowed(targetModel) {
		return nil, false, fmt.Errorf("model %q is not allowed by this project's model policy", targetModel)
	}
	recs, err := s.listManageableOllamaConnectors(ctx, actor)
	if err != nil {
		return nil, false, err
	}
	if len(recs) == 0 {
		return nil, false, errors.New("no online Ollama device with model-management permission is currently connected")
	}

	hint := strings.TrimSpace(deviceHint)
	var chosen *tunnel.ConnectorRecord
	if hint != "" && !strings.EqualFold(hint, "auto") {
		for i := range recs {
			if recs[i].ID == hint || strings.EqualFold(strings.TrimSpace(recs[i].DeviceName), hint) {
				chosen = &recs[i]
				break
			}
		}
		if chosen == nil {
			return nil, false, fmt.Errorf("online manageable Ollama device %q not found (you can only pull models onto devices you own/manage)", hint)
		}
	} else {
		for i := range recs {
			if recs[i].ID == activeConnectorID {
				chosen = &recs[i]
				break
			}
		}
		if chosen == nil {
			chosen = &recs[0]
		}
	}
	return chosen, connectorHasInstalledModel(*chosen, targetModel), nil
}

func formatBytesShort(b int64) string {
	const (
		gb = 1024 * 1024 * 1024
		mb = 1024 * 1024
	)
	if b >= gb {
		return fmt.Sprintf("%.1f GB", float64(b)/float64(gb))
	}
	if b >= mb {
		return fmt.Sprintf("%.0f MB", float64(b)/float64(mb))
	}
	return fmt.Sprintf("%d B", b)
}

func (s *Service) preflightPullForApproval(ctx context.Context, rec *tunnel.ConnectorRecord, modelName string) (map[string]any, error) {
	meta := map[string]any{
		"device":       rec.DeviceName,
		"connector_id": rec.ID,
	}
	est := s.ModelEstimator
	if est == nil {
		est = models.RegistryEstimator{Client: &http.Client{Timeout: 3 * time.Second}}
	}
	estCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	estimate, _ := est.Estimate(estCtx, modelName)

	var freeDisk *int64
	if rec.Capabilities.Hardware != nil {
		freeDisk = rec.Capabilities.Hardware.StorageFreeBytes
	}
	diskFit, _, effectiveFree := models.AssessDiskFit(estimate.TotalBytes, freeDisk, 0)
	if estimate.TotalBytes != nil && *estimate.TotalBytes > 0 {
		meta["estimated_size"] = formatBytesShort(*estimate.TotalBytes)
	}
	if effectiveFree != nil {
		meta["free_disk"] = formatBytesShort(*effectiveFree)
	}
	meta["disk_fit"] = diskFit
	if diskFit == models.DiskFitTooLarge {
		return meta, fmt.Errorf("insufficient free disk space on %q to pull %q (estimated %s, free %s)",
			rec.DeviceName, modelName, formatBytesShort(*estimate.TotalBytes), formatBytesShort(*effectiveFree))
	}

	var running []tunnel.RunningModel
	if rec.Capabilities.Ollama != nil {
		running = rec.Capabilities.Ollama.RunningModels
	}
	memFit, _, memReason := models.AssessMemoryFit(estimate.TotalBytes, rec.Capabilities.Hardware, running)
	meta["memory_fit"] = memFit
	if memReason != "" {
		meta["memory_note"] = memReason
	}
	return meta, nil
}

func (s *Service) runBuiltinPullModel(
	ctx context.Context,
	actor authz.Principal,
	rec *tunnel.ConnectorRecord,
	modelName string,
	onProgress func(detail string),
) (string, error) {
	if s.Hub == nil {
		return "", errors.New("connector hub is unavailable")
	}
	modelName = strings.TrimSpace(modelName)
	pullBody, _ := json.Marshal(map[string]any{"name": modelName, "stream": true})

	var (
		upstreamStatus int
		lineBuf        bytes.Buffer
		lastStatus     string
		streamErrMsg   string
		lastEmit       time.Time
		lastPct        = -1
	)

	processLine := func(line []byte) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			return
		}
		var evt struct {
			Status    string `json:"status"`
			Digest    string `json:"digest"`
			Total     int64  `json:"total"`
			Completed int64  `json:"completed"`
			Error     string `json:"error"`
		}
		if err := json.Unmarshal(trimmed, &evt); err != nil {
			return
		}
		if strings.TrimSpace(evt.Error) != "" {
			streamErrMsg = strings.TrimSpace(evt.Error)
			return
		}
		if evt.Status != "" {
			lastStatus = evt.Status
		}
		if onProgress == nil || evt.Status == "" {
			return
		}
		now := time.Now()
		if evt.Total > 0 {
			pct := int((evt.Completed * 100) / evt.Total)
			if pct > 100 {
				pct = 100
			}
			if pct != lastPct && (now.Sub(lastEmit) >= 1200*time.Millisecond || pct == 100) {
				lastPct = pct
				lastEmit = now
				onProgress(fmt.Sprintf("%s on %s: %s (%d%% — %s / %s)",
					modelName, rec.DeviceName, evt.Status, pct, formatBytesShort(evt.Completed), formatBytesShort(evt.Total)))
			}
		} else if now.Sub(lastEmit) >= 800*time.Millisecond || evt.Status == "success" {
			lastEmit = now
			onProgress(fmt.Sprintf("%s on %s: %s", modelName, rec.DeviceName, evt.Status))
		}
	}

	err := s.Hub.RouteStream(
		ctx,
		tunnel.RouteRequest{
			ConnectorID: rec.ID,
			Actor:       actor,
			Action:      authz.ModelManage,
			StreamType:  tunnel.StreamModel,
			Envelope: tunnel.StreamEnvelope{
				Service:     "ollama",
				TargetID:    "/api/pull",
				Method:      http.MethodPost,
				ContentType: "application/json",
			},
			Body: pullBody,
		},
		func(env tunnel.StreamEnvelope) error {
			upstreamStatus = env.StatusCode
			return nil
		},
		func(chunk []byte) error {
			lineBuf.Write(chunk)
			for {
				data := lineBuf.Bytes()
				idx := bytes.IndexByte(data, '\n')
				if idx < 0 {
					break
				}
				line := make([]byte, idx)
				copy(line, data[:idx])
				lineBuf.Next(idx + 1)
				processLine(line)
			}
			return nil
		},
	)
	if lineBuf.Len() > 0 {
		processLine(lineBuf.Bytes())
	}

	if err != nil {
		if s.OnModelPulled != nil {
			s.OnModelPulled(context.Background(), rec.ID, actor, *rec, modelName, http.StatusBadGateway)
		}
		return "", fmt.Errorf("pulling %q on %q failed: %w", modelName, rec.DeviceName, err)
	}
	if upstreamStatus >= 400 {
		if s.OnModelPulled != nil {
			s.OnModelPulled(context.Background(), rec.ID, actor, *rec, modelName, upstreamStatus)
		}
		if streamErrMsg != "" {
			return "", fmt.Errorf("ollama pull failed (HTTP %d): %s", upstreamStatus, streamErrMsg)
		}
		return "", fmt.Errorf("ollama pull returned HTTP %d", upstreamStatus)
	}
	if streamErrMsg != "" {
		if s.OnModelPulled != nil {
			s.OnModelPulled(context.Background(), rec.ID, actor, *rec, modelName, http.StatusBadGateway)
		}
		return "", fmt.Errorf("ollama pull failed: %s", streamErrMsg)
	}

	if s.OnModelPulled != nil {
		s.OnModelPulled(context.Background(), rec.ID, actor, *rec, modelName, http.StatusOK)
	}

	statusNote := lastStatus
	if statusNote == "" {
		statusNote = "success"
	}
	return fmt.Sprintf("Successfully pulled model %q onto device %q (connector_id=%s, final status: %s). The model is now installed and ready to use.",
		modelName, rec.DeviceName, rec.ID, statusNote), nil
}

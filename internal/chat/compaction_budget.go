package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/compaction"
	"github.com/DarlingGoose/lma/internal/datastore"
)

const (
	defaultCompactionContextTokens   = 8192
	defaultCompactionMessageOverhead = 4
	contextCharsPerToken             = 4
)

// compactPromptToBudget is shared by persisted and offline turns. It budgets
// the final prompt, including the actual tool schemas, before model execution.
// Raw messages remain in the datastore; only the prompt view changes.
func (s *Service) compactPromptToBudget(
	ctx context.Context, model string, window, advertised int, override *compaction.Policy,
	msgs []map[string]any, tools []map[string]any, priorCount int,
	history []datastore.Message, latest *datastore.CompactionCheckpoint,
	store datastore.Backend, projectID, conversationID string, auto bool,
	currentCompressor ...compaction.Compressor,
) ([]map[string]any, int, *datastore.CompactionCheckpoint, *compaction.Budget, error) {
	var modelPolicy *compaction.Policy
	if s.CompactionModelPolicies != nil {
		modelPolicy = s.CompactionModelPolicies[model]
	}
	policy := compaction.ResolvePolicy(s.CompactionPolicy, modelPolicy, override)
	if err := compaction.ValidatePolicy(policy); err != nil {
		return msgs, priorCount, latest, nil, err
	}
	if window <= 0 {
		window = defaultCompactionContextTokens
	}
	if policy.EffectiveWindow <= 0 {
		policy.EffectiveWindow = window
	}
	if s.ContextBudgetChars > 0 && s.ContextBudgetChars/contextCharsPerToken < policy.EffectiveWindow {
		policy.EffectiveWindow = s.ContextBudgetChars / contextCharsPerToken
	}
	policy.AllocatedWindow = window
	policy.AdvertisedWindow = advertised
	if policy.MessageOverhead <= 0 {
		policy.MessageOverhead = defaultCompactionMessageOverhead
	}

	historyStart := 0
	if len(msgs) > 0 && msgs[0]["role"] == "system" {
		historyStart = 1
	}
	summaryIndex := -1
	if historyStart < len(msgs) {
		if content, _ := msgs[historyStart]["content"].(string); strings.HasPrefix(content, compactionSummaryPrefix) {
			summaryIndex = historyStart
			historyStart++
		}
	}
	if priorCount < 0 || historyStart+priorCount > len(msgs) {
		return msgs, priorCount, latest, nil, fmt.Errorf("invalid prompt history boundary")
	}
	parts := compaction.Parts{}
	if len(tools) > 0 {
		parts.ToolDefinitions = tools
	}
	for i, msg := range msgs {
		text := promptItemText(msg)
		switch {
		case i == summaryIndex:
			parts.HistoricalMemory = append(parts.HistoricalMemory, text)
		case i < historyStart:
			parts.ProtectedInstructions = append(parts.ProtectedInstructions, text)
		case i < historyStart+priorCount:
			parts.History = append(parts.History, text)
		default:
			switch msg["role"] {
			case "system":
				parts.ProtectedInstructions = append(parts.ProtectedInstructions, text)
			case "tool":
				parts.ToolArtifacts = append(parts.ToolArtifacts, text)
			case "assistant":
				parts.WorkingState = append(parts.WorkingState, text)
			default:
				parts.CurrentRequest = append(parts.CurrentRequest, text)
			}
		}
	}
	budget, err := compaction.Calculate(model, policy, parts, compaction.DefaultCounters)
	if err != nil {
		// A checkpoint made for a larger model is historical context, not a
		// protected instruction. Rebuild from immutable raw messages when its
		// summary cannot fit the new model's window. This turn uses a temporary
		// prompt view; the persisted active checkpoint is unchanged.
		if summaryIndex >= 0 && errors.Is(err, compaction.ErrImpossibleBudget) && len(history) > 0 {
			rawPrior := history[:len(history)-1]
			rebuilt := make([]map[string]any, 0, len(msgs)+len(rawPrior))
			rebuilt = append(rebuilt, msgs[:summaryIndex]...)
			for _, m := range rawPrior {
				content := m.Content
				if m.Role == "assistant" {
					content = messageCompactionText(m)
				}
				rebuilt = append(rebuilt, map[string]any{"role": m.Role, "content": content})
			}
			rebuilt = append(rebuilt, msgs[historyStart+priorCount:]...)
			return s.compactPromptToBudget(ctx, model, window, advertised, override, rebuilt, tools, len(rawPrior), nil, nil, nil, projectID, conversationID, auto)
		}
		return msgs, priorCount, latest, &budget, err
	}
	if !budget.ShouldCompact() {
		return msgs, priorCount, latest, &budget, nil
	}
	if !auto || priorCount == 0 {
		if budget.HistoryTokens <= budget.HistoryCapacity {
			return msgs, priorCount, latest, &budget, nil
		}
		return msgs, priorCount, latest, &budget, fmt.Errorf("%w: history uses %d tokens; capacity is %d and compaction is unavailable", compaction.ErrImpossibleBudget, budget.HistoryTokens, budget.HistoryCapacity)
	}
	compactionStarted := time.Now()

	strategyRegistry := s.CompactionStrategies
	if strategyRegistry == nil {
		strategyRegistry = compaction.DefaultStrategies
	}
	strategyName := policy.StrategyName
	if strategyName == "" || strategyName == "automatic" {
		strategyName = compaction.RecommendStrategy(policy.EffectiveWindow, model)
	}
	strategy, ok := strategyRegistry.Get(strategyName)
	if !ok {
		return msgs, priorCount, latest, &budget, fmt.Errorf("compaction strategy %q is not registered", strategyName)
	}
	if strategyName == "adaptive" && policy.Adaptive.AllowInference {
		policy.Summary.AllowInference = true
	}
	if policy.AllowAdditionalInference != nil {
		policy.Summary.AllowInference = *policy.AllowAdditionalInference && policy.Summary.Provider != "none"
		policy.Adaptive.AllowInference = *policy.AllowAdditionalInference
	}
	if policy.Summary.AllowInference && policy.Summary.Provider == "" {
		policy.Summary.Provider = "current"
	}
	if policy.Retrieval.Embedder == nil {
		policy.Retrieval.Embedder = s.CompactionVectorProvider
	}
	counter := compaction.DefaultCounters.ForModel(model)
	var runtimeState *compaction.StructuredState
	if (strategyName == "structured" || strategyName == "adaptive") && s.CompactionStateProvider != nil {
		runtimeState, err = s.CompactionStateProvider(ctx, projectID, conversationID)
		if err != nil {
			return msgs, priorCount, latest, &budget, err
		}
	}
	fallback, _ := strategyRegistry.Get("sliding_window")
	if fallback == nil {
		fallback, _ = compaction.DefaultStrategies.Get("sliding_window")
	}
	var source []datastore.Message
	if store != nil {
		source = messagesAfterCheckpoint(history, latest)
	}
	if len(source) > priorCount {
		source = source[:priorCount]
	}
	var originalSources []compaction.Item
	workspaceID := ""
	if s.Workspaces.DB != nil && projectID != "" {
		if project, err := s.Workspaces.GetProject(ctx, projectID); err == nil {
			workspaceID = project.WorkspaceID
		}
	}
	if len(history) > 0 {
		for _, m := range history[:len(history)-1] {
			originalSources = append(originalSources, compaction.Item{ID: m.ID, Role: m.Role, Class: compaction.Historical, Content: messageCompactionText(m), GroupID: m.TurnID, ConversationID: conversationID, WorkspaceID: workspaceID, SourceType: "conversation"})
		}
	}
	if s.CompactionSourceProvider != nil {
		if extra, sourceErr := s.CompactionSourceProvider(ctx, projectID, conversationID); sourceErr == nil {
			originalSources = append(originalSources, extra...)
		}
	}
	policy.Summary.CheckpointVersion = 1
	if latest != nil {
		policy.Summary.CheckpointVersion = latest.Version + 1
	}
	if policy.Adaptive.EffectiveCapacity <= 0 {
		policy.Adaptive.EffectiveCapacity = budget.HistoryCapacity
	}
	var compressor compaction.Compressor
	if policy.Summary.AllowInference {
		switch policy.Summary.Provider {
		case "current":
			if len(currentCompressor) > 0 {
				compressor = currentCompressor[0]
			}
		case "external":
			compressor = s.CompactionCompressor
		}
	}
	keep := s.KeepRecentMessages
	if keep <= 0 {
		keep = DefaultKeepRecentMessages
	}
	if keep >= priorCount {
		keep = priorCount - 1
	}
	for ; keep >= 0; keep-- {
		items := make([]compaction.Item, priorCount)
		for i := 0; i < priorCount; i++ {
			role, _ := msgs[historyStart+i]["role"].(string)
			id := fmt.Sprintf("ephemeral-%d", i)
			group := ""
			if i < len(source) {
				id = source[i].ID
				group = source[i].TurnID
			}
			class := compaction.Historical
			if i >= priorCount-keep {
				class = compaction.Recent
			}
			content := promptItemText(msgs[historyStart+i])
			if i < len(source) && len(source[i].ToolCalls) > 0 {
				content = messageCompactionText(source[i])
			}
			items[i] = compaction.Item{ID: id, Role: role, Class: class, Content: content, GroupID: group}
		}
		priorSummary := ""
		if latest != nil {
			priorSummary = latest.Summary
		}
		query := ""
		if len(parts.CurrentRequest) > 0 {
			query = parts.CurrentRequest[len(parts.CurrentRequest)-1]
		}
		input := compaction.Input{Items: items, PriorSummary: priorSummary, TargetTokens: budget.TargetTokens, Counter: counter, Query: query, State: runtimeState, Extractive: policy.Extractive, Sources: originalSources, Summary: policy.Summary, Retrieval: policy.Retrieval, Adaptive: policy.Adaptive, Compressor: compressor}
		result, compactErr := strategy.Compact(ctx, input)
		usedStrategy := strategy.Name()
		fallbackReason := ""
		if compactErr != nil {
			fallbackReason = compactErr.Error()
			// Runtime state is mandatory once supplied. Never hide an oversized
			// structured state by replacing it with a sliding-window receipt.
			if (strategyName == "structured" || strategyName == "adaptive") && runtimeState != nil {
				continue
			}
			if fallback == nil || strategy.Name() == fallback.Name() {
				continue
			}
			result, compactErr = fallback.Compact(ctx, input)
			if compactErr != nil {
				continue
			}
			usedStrategy = fallback.Name()
		}
		if compactErr = compaction.ValidateResult(input, result); compactErr != nil {
			return msgs, priorCount, latest, &budget, compactErr
		}
		if len(result.CoveredIDs) == 0 {
			continue
		}
		coveredCount := len(result.CoveredIDs)
		if coveredCount > len(source) && store != nil {
			return msgs, priorCount, latest, &budget, fmt.Errorf("compaction source boundary changed")
		}
		var saved *datastore.CompactionCheckpoint
		summary := result.Summary
		if latest != nil {
			for _, line := range strings.Split(latest.Summary, "\n") {
				if strings.HasPrefix(line, "[tool receipt:") && !strings.Contains(summary, line) {
					summary += "\n" + line
				}
			}
		}
		if coveredCount <= len(source) {
			var receipts strings.Builder
			for _, m := range source[:coveredCount] {
				for _, call := range m.ToolCalls {
					if call.CallID != "" && strings.Contains(summary, "[tool receipt: call="+call.CallID+" ") {
						continue
					}
					fmt.Fprintf(&receipts, "\n[tool receipt: call=%s tool=%s/%s status=%s", call.CallID, call.ServerID, call.ToolName, call.Status)
					if call.Error != "" {
						fmt.Fprintf(&receipts, " error=%s", strings.ReplaceAll(call.Error, "\n", " "))
					}
					if call.Summary != "" {
						fmt.Fprintf(&receipts, " summary=%s", strings.ReplaceAll(call.Summary, "\n", " "))
					}
					receipts.WriteString("]")
				}
			}
			if receipts.Len() > 0 {
				summary += "\nPreserved tool execution receipts:" + receipts.String()
			}
		}
		retainedIDs := make([]string, 0, len(result.Retained))
		var retrievedIDs []string
		if strings.Contains(summary, "Retrieved original passages") {
			for _, match := range regexp.MustCompile(`\[source=([^\s\]]+)`).FindAllStringSubmatch(summary, -1) {
				retrievedIDs = append(retrievedIDs, match[1])
			}
		}
		remainingTokens := counter.Count(summary) + 4
		for _, item := range result.Retained {
			retainedIDs = append(retainedIDs, item.ID)
			remainingTokens += counter.Count(item.Content) + 4
		}
		if remainingTokens > budget.TargetTokens {
			continue
		}
		if store != nil {
			parentID := ""
			if latest != nil {
				parentID = latest.ID
			}
			cp, saveErr := store.SaveCheckpoint(ctx, datastore.CompactionCheckpoint{
				ConversationID: conversationID, ProjectID: projectID, Summary: summary,
				CoveredUntilMessageID: source[coveredCount-1].ID, Reason: "auto_context_budget",
				Model: model, Strategy: usedStrategy, ParentCheckpointID: parentID, SourceMessageIDs: result.CoveredIDs,
				RetainedSourceIDs: retainedIDs, RetrievedSourceIDs: retrievedIDs, TokensBefore: budget.HistoryTokens, TokensAfter: remainingTokens,
				LatencyMS: time.Since(compactionStarted).Milliseconds(), VerificationResult: "source_and_boundary_validated", FallbackReason: fallbackReason,
			})
			if saveErr != nil {
				return msgs, priorCount, latest, &budget, saveErr
			}
			summary = cp.Summary
			saved = &cp
		}
		prevSummary := ""
		if latest != nil {
			prevSummary = latest.Summary
		}
		msgs, priorCount = applyCompactionToPromptMessages(msgs, priorCount, coveredCount, prevSummary, summary)
		return msgs, priorCount, saved, &budget, nil
	}
	return msgs, priorCount, latest, &budget, fmt.Errorf("%w: cannot reduce history to %d tokens without removing protected context", compaction.ErrImpossibleBudget, budget.TargetTokens)
}

func promptItemText(msg map[string]any) string {
	content, _ := msg["content"].(string)
	if len(msg) == 2 {
		return content
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return content
	}
	return string(raw)
}

// messageCompactionText includes durable tool receipts in the material handed
// to compaction. Artifact references and failures must survive summarization.
func messageCompactionText(m datastore.Message) string {
	if len(m.ToolCalls) == 0 && len(m.WidgetBlocks) == 0 && len(m.ComposedUI) == 0 {
		return m.Content
	}
	var b strings.Builder
	b.WriteString(m.Content)
	for _, block := range m.WidgetBlocks {
		fmt.Fprintf(&b, "\n[widget reference: %s/%s/%s@%d mode=%s instance=%s]", block.ConnectorID, block.PluginID, block.WidgetID, block.Revision, block.Mode, block.InstanceID)
	}
	for _, composed := range m.ComposedUI {
		fmt.Fprintf(&b, "\n[composed interface: %s]", composed.Title)
		for _, component := range composed.Components {
			if component.Widget != nil {
				w := component.Widget
				fmt.Fprintf(&b, "\n[widget reference: %s/%s/%s@%d mode=%s instance=%s]", w.ConnectorID, w.PluginID, w.WidgetID, w.Revision, w.Mode, w.InstanceID)
			}
		}
	}
	for _, call := range m.ToolCalls {
		fmt.Fprintf(&b, "\n[tool receipt: call=%s tool=%s/%s status=%s", call.CallID, call.ServerID, call.ToolName, call.Status)
		if call.Summary != "" {
			fmt.Fprintf(&b, " summary=%s", strings.ReplaceAll(call.Summary, "\n", " "))
		}
		if call.Error != "" {
			fmt.Fprintf(&b, " error=%s", strings.ReplaceAll(call.Error, "\n", " "))
		}
		b.WriteString("]")
	}
	return b.String()
}

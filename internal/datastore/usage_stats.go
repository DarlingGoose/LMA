package datastore

import (
	"sort"
	"strings"
	"time"
)

const usageBucketDayLayout = "2006-01-02"

// UsageBucketDay formats a timestamp as a UTC YYYY-MM-DD rollup bucket.
func UsageBucketDay(t time.Time) string {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	return t.UTC().Format(usageBucketDayLayout)
}

// IsToolCallFailure returns true if a ToolCallRecord represents a failed,
// denied, timed-out, or errored invocation.
func IsToolCallFailure(tc ToolCallRecord) bool {
	if strings.TrimSpace(tc.Error) != "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(tc.Status)) {
	case "failed", "error", "denied", "rejected", "timeout", "cancelled", "canceled":
		return true
	default:
		return false
	}
}

func truncateUsageError(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 240 {
		return s
	}
	return s[:237] + "..."
}

// UsageTurnEventFromMessage builds a compact UsageTurnEvent from a saved
// assistant message so callers can record turn stats without duplicating logic.
func UsageTurnEventFromMessage(userID string, msg Message) UsageTurnEvent {
	ev := UsageTurnEvent{
		UserID:      userID,
		ProjectID:   msg.ProjectID,
		OccurredAt:  msg.CreatedAt,
		Model:       strings.TrimSpace(msg.Model),
		ConnectorID: strings.TrimSpace(msg.ConnectorID),
		Interrupted: msg.Interrupted,
		ToolCalls:   msg.ToolCalls,
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = time.Now().UTC()
	}
	if msg.Usage != nil {
		ev.PromptTokens = msg.Usage.PromptTokens
		ev.EvalTokens = msg.Usage.EvalCount
		ev.EvalDurationNS = msg.Usage.EvalDurationNS
		ev.LoadDurationNS = msg.Usage.LoadDurationNS
		ev.TotalDurationNS = msg.Usage.TotalDurationNS
	}
	if msg.Reliability != nil && msg.Reliability.Mode != "" && msg.Reliability.Mode != "off" {
		ev.ReliabilityChecked = true
		if msg.Reliability.Repairs != nil && *msg.Reliability.Repairs > 0 {
			ev.ReliabilityRepairs = int64(*msg.Reliability.Repairs)
		}
		if msg.Reliability.IssueCount > 0 {
			ev.ReliabilityIssues = int64(msg.Reliability.IssueCount)
		}
	}
	return ev
}

func calcTokensPerSecond(evalTokens, evalDurationNS int64) float64 {
	if evalTokens <= 0 || evalDurationNS <= 0 {
		return 0
	}
	return float64(evalTokens) / float64(evalDurationNS) * 1e9
}

// BuildUsageStatsReport aggregates model and tool rollup rows into a ready-to-serve
// UsageStatsReport. Used by both HostedStore and LocalStore for identical results.
func BuildUsageStatsReport(q UsageStatsQuery, modelRollups []UsageModelRollup, toolRollups []UsageToolRollup) UsageStatsReport {
	report := UsageStatsReport{
		ProjectID:   q.ProjectID,
		FromDay:     q.FromDay,
		ToDay:       q.ToDay,
		Daily:       []UsageDailyPoint{},
		Models:      []UsageModelSummary{},
		Tools:       []UsageToolSummary{},
		Devices:     []UsageDeviceSummary{},
		GeneratedAt: time.Now().UTC(),
	}

	dailyMap := make(map[string]*UsageDailyPoint)
	modelMap := make(map[string]*UsageModelSummary)
	deviceMap := make(map[string]*UsageDeviceSummary)
	toolMap := make(map[string]*UsageToolSummary)

	getDaily := func(day string) *UsageDailyPoint {
		if day == "" {
			return nil
		}
		pt, ok := dailyMap[day]
		if !ok {
			pt = &UsageDailyPoint{Day: day}
			dailyMap[day] = pt
		}
		return pt
	}

	for _, r := range modelRollups {
		report.Totals.Turns += r.Turns
		report.Totals.InterruptedTurns += r.InterruptedTurns
		report.Totals.PromptTokens += r.PromptTokens
		report.Totals.EvalTokens += r.EvalTokens
		report.Totals.TotalTokens += r.PromptTokens + r.EvalTokens
		report.Totals.EvalDurationNS += r.EvalDurationNS
		report.Totals.LoadDurationNS += r.LoadDurationNS
		report.Totals.TotalDurationNS += r.TotalDurationNS
		report.Totals.Compactions += r.Compactions
		report.Totals.ReliabilityChecked += r.ReliabilityChecked
		report.Totals.ReliabilityRepairs += r.ReliabilityRepairs
		report.Totals.ReliabilityIssues += r.ReliabilityIssues

		if pt := getDaily(r.BucketDay); pt != nil {
			pt.Turns += r.Turns
			pt.PromptTokens += r.PromptTokens
			pt.EvalTokens += r.EvalTokens
			pt.TotalTokens += r.PromptTokens + r.EvalTokens
			pt.TotalDurationNS += r.TotalDurationNS
		}

		modelKey := strings.TrimSpace(r.Model)
		if modelKey != "" {
			ms, ok := modelMap[modelKey]
			if !ok {
				ms = &UsageModelSummary{Model: modelKey}
				modelMap[modelKey] = ms
			}
			ms.Turns += r.Turns
			ms.InterruptedTurns += r.InterruptedTurns
			ms.PromptTokens += r.PromptTokens
			ms.EvalTokens += r.EvalTokens
			ms.TotalTokens += r.PromptTokens + r.EvalTokens
			ms.EvalDurationNS += r.EvalDurationNS
			ms.LoadDurationNS += r.LoadDurationNS
			ms.TotalDurationNS += r.TotalDurationNS
		}

		connKey := strings.TrimSpace(r.ConnectorID)
		if connKey != "" {
			ds, ok := deviceMap[connKey]
			if !ok {
				ds = &UsageDeviceSummary{ConnectorID: connKey}
				deviceMap[connKey] = ds
			}
			ds.Turns += r.Turns
			ds.TotalTokens += r.PromptTokens + r.EvalTokens
			ds.EvalDurationNS += r.EvalDurationNS
			ds.TotalDurationNS += r.TotalDurationNS
		}
	}

	// Track per-device eval tokens separately for accurate average tok/s.
	deviceEvalTokens := make(map[string]int64)
	for _, r := range modelRollups {
		connKey := strings.TrimSpace(r.ConnectorID)
		if connKey != "" {
			deviceEvalTokens[connKey] += r.EvalTokens
		}
	}

	for _, t := range toolRollups {
		report.Totals.ToolCalls += t.CallCount
		report.Totals.ToolSuccesses += t.SuccessCount
		report.Totals.ToolFailures += t.FailureCount

		if pt := getDaily(t.BucketDay); pt != nil {
			pt.ToolCalls += t.CallCount
			pt.ToolFailures += t.FailureCount
		}

		key := t.ServerID + "\x00" + t.ToolName
		ts, ok := toolMap[key]
		if !ok {
			ts = &UsageToolSummary{
				ServerID: t.ServerID,
				ToolName: t.ToolName,
			}
			toolMap[key] = ts
		}
		ts.CallCount += t.CallCount
		ts.SuccessCount += t.SuccessCount
		ts.FailureCount += t.FailureCount
		ts.TotalDurationMS += t.TotalDurationMS
		if t.LastError != "" && ts.LastError == "" {
			ts.LastError = t.LastError
		}
	}

	report.Totals.AvgTokensPerSecond = calcTokensPerSecond(report.Totals.EvalTokens, report.Totals.EvalDurationNS)

	for _, pt := range dailyMap {
		report.Daily = append(report.Daily, *pt)
	}
	sort.Slice(report.Daily, func(i, j int) bool {
		return report.Daily[i].Day < report.Daily[j].Day
	})

	for _, ms := range modelMap {
		ms.AvgTokensPerSecond = calcTokensPerSecond(ms.EvalTokens, ms.EvalDurationNS)
		report.Models = append(report.Models, *ms)
	}
	sort.Slice(report.Models, func(i, j int) bool {
		if report.Models[i].TotalDurationNS != report.Models[j].TotalDurationNS {
			return report.Models[i].TotalDurationNS > report.Models[j].TotalDurationNS
		}
		if report.Models[i].TotalTokens != report.Models[j].TotalTokens {
			return report.Models[i].TotalTokens > report.Models[j].TotalTokens
		}
		return report.Models[i].Model < report.Models[j].Model
	})

	for _, ds := range deviceMap {
		ds.AvgTokensPerSecond = calcTokensPerSecond(deviceEvalTokens[ds.ConnectorID], ds.EvalDurationNS)
		report.Devices = append(report.Devices, *ds)
	}
	sort.Slice(report.Devices, func(i, j int) bool {
		if report.Devices[i].TotalTokens != report.Devices[j].TotalTokens {
			return report.Devices[i].TotalTokens > report.Devices[j].TotalTokens
		}
		return report.Devices[i].ConnectorID < report.Devices[j].ConnectorID
	})

	for _, ts := range toolMap {
		if ts.CallCount > 0 {
			ts.FailureRate = float64(ts.FailureCount) / float64(ts.CallCount)
			ts.AvgDurationMS = float64(ts.TotalDurationMS) / float64(ts.CallCount)
		}
		report.Tools = append(report.Tools, *ts)
	}
	sort.Slice(report.Tools, func(i, j int) bool {
		if report.Tools[i].CallCount != report.Tools[j].CallCount {
			return report.Tools[i].CallCount > report.Tools[j].CallCount
		}
		if report.Tools[i].FailureCount != report.Tools[j].FailureCount {
			return report.Tools[i].FailureCount > report.Tools[j].FailureCount
		}
		if report.Tools[i].ServerID != report.Tools[j].ServerID {
			return report.Tools[i].ServerID < report.Tools[j].ServerID
		}
		return report.Tools[i].ToolName < report.Tools[j].ToolName
	})

	return report
}

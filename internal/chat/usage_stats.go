package chat

import (
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
)

type usageDeviceView struct {
	datastore.UsageDeviceSummary
	DeviceName string `json:"device_name,omitempty"`
}

type usageStatsResponse struct {
	OptedIn             bool                       `json:"opted_in"`
	ShowOverviewWidget  bool                       `json:"show_overview_widget"`
	Range               string                     `json:"range"`
	ProjectID           string                     `json:"project_id,omitempty"`
	FromDay             string                     `json:"from_day,omitempty"`
	ToDay               string                     `json:"to_day,omitempty"`
	Totals              datastore.UsageSummaryTotals `json:"totals"`
	Daily               []datastore.UsageDailyPoint  `json:"daily"`
	Models              []datastore.UsageModelSummary `json:"models"`
	Tools               []datastore.UsageToolSummary `json:"tools"`
	Devices             []usageDeviceView          `json:"devices"`
	GeneratedAt         time.Time                  `json:"generated_at"`
}

func resolveUsageRange(rawRange, rawFrom, rawTo string, now time.Time) (string, string, string) {
	nowUTC := now.UTC()
	today := nowUTC.Format("2006-01-02")
	r := strings.ToLower(strings.TrimSpace(rawRange))
	if r == "" {
		r = "month"
	}
	from := strings.TrimSpace(rawFrom)
	to := strings.TrimSpace(rawTo)
	if from != "" || to != "" {
		return "custom", from, to
	}
	switch r {
	case "day", "today", "1d":
		return "day", today, today
	case "week", "7d":
		return "week", nowUTC.AddDate(0, 0, -6).Format("2006-01-02"), today
	case "month", "30d":
		return "month", nowUTC.AddDate(0, 0, -29).Format("2006-01-02"), today
	case "all":
		return "all", "", ""
	default:
		return "month", nowUTC.AddDate(0, 0, -29).Format("2006-01-02"), today
	}
}

// HandleGetUsageStats handles GET /v1/stats/usage.
// Query params:
//   - range: day | week | month | all (default: month)
//   - project_id: optional project filter (empty = all projects)
//   - from_day / to_day: optional YYYY-MM-DD bounds
func (s *Service) HandleGetUsageStats(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	backend, _, _, err := s.DataStore.ResolveBackend(r.Context(), userID, projectID)
	if err != nil {
		writeErrForStore(w, err)
		return
	}

	pol, err := backend.GetRetentionPolicy(r.Context(), userID)
	if err != nil {
		writeErrForStore(w, err)
		return
	}

	normRange, fromDay, toDay := resolveUsageRange(
		r.URL.Query().Get("range"),
		r.URL.Query().Get("from_day"),
		r.URL.Query().Get("to_day"),
		time.Now().UTC(),
	)

	resp := usageStatsResponse{
		OptedIn:            pol.StatsOptIn,
		ShowOverviewWidget: pol.StatsOverviewWidget,
		Range:              normRange,
		ProjectID:          projectID,
		FromDay:            fromDay,
		ToDay:              toDay,
		Daily:              []datastore.UsageDailyPoint{},
		Models:             []datastore.UsageModelSummary{},
		Tools:              []datastore.UsageToolSummary{},
		Devices:            []usageDeviceView{},
		GeneratedAt:        time.Now().UTC(),
	}

	if !pol.StatsOptIn {
		writeJSON(w, http.StatusOK, resp)
		return
	}

	report, err := backend.GetUsageStats(r.Context(), datastore.UsageStatsQuery{
		UserID:    userID,
		ProjectID: projectID,
		FromDay:   fromDay,
		ToDay:     toDay,
	})
	if err != nil {
		writeErrForStore(w, err)
		return
	}

	resp.Totals = report.Totals
	resp.Daily = report.Daily
	resp.Models = report.Models
	resp.Tools = report.Tools
	resp.GeneratedAt = report.GeneratedAt

	// Enrich connector IDs with human-friendly device names when available.
	nameByID := make(map[string]string)
	if s.Connectors.DB != nil && len(report.Devices) > 0 {
		for _, d := range report.Devices {
			if d.ConnectorID == "" {
				continue
			}
			if rec, cerr := s.Connectors.GetConnector(r.Context(), d.ConnectorID); cerr == nil && strings.TrimSpace(rec.DeviceName) != "" {
				nameByID[d.ConnectorID] = rec.DeviceName
			}
		}
	}
	for _, d := range report.Devices {
		resp.Devices = append(resp.Devices, usageDeviceView{
			UsageDeviceSummary: d,
			DeviceName:         nameByID[d.ConnectorID],
		})
	}

	writeJSON(w, http.StatusOK, resp)
}

// HandleClearUsageStats handles DELETE /v1/stats/usage.
// Optional query param project_id clears only that project's rollups.
func (s *Service) HandleClearUsageStats(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	backend, _, _, err := s.DataStore.ResolveBackend(r.Context(), userID, projectID)
	if err != nil {
		writeErrForStore(w, err)
		return
	}
	if err := backend.ClearUsageStats(r.Context(), userID, projectID); err != nil {
		writeErrForStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"cleared":    true,
		"project_id": projectID,
	})
}

package shares

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
)

type AccessRequest struct {
	Action          authz.Action
	Model           string
	Tool            string // "serverId/toolName"
	ViaApp          bool
	SkipConcurrency bool
}

type AccessDecision struct {
	Allowed             bool       `json:"allowed"`
	ShareID             string     `json:"share_id,omitempty"`
	Reason              string     `json:"reason,omitempty"`
	RemainingSeconds    *int64     `json:"remaining_seconds,omitempty"`
	EffectiveDeadline   *time.Time `json:"effective_deadline,omitempty"`
	NextAvailableWindow string     `json:"next_available_window,omitempty"`
}

func parseClockMinutes(hhmm string) (int, error) {
	parts := strings.Split(strings.TrimSpace(hhmm), ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("expected HH:MM")
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid clock time %q", hhmm)
	}
	return h*60 + m, nil
}

func UsageDateInTimezone(now time.Time, tz string) string {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	return now.In(loc).Format("2006-01-02")
}

// EvaluateAccess enforces share status, capability + allow_app_use, model/tool allowlists,
// start/end/lifespan expiry, IANA daily window, daily active-runtime allowance, and concurrency.
func EvaluateAccess(now time.Time, rec ShareRecord, usage DailyUsage, req AccessRequest) AccessDecision {
	if rec.Status != StatusActive || rec.RevokedAt != nil {
		return AccessDecision{Allowed: false, ShareID: rec.ID, Reason: "share is not active"}
	}

	// 1. Check capability & app delegation.
	capAction := req.Action
	if capAction == authz.ConnectorRead {
		// Any active share permits discovering sanitized connector status.
		hasAny := false
		for _, g := range rec.Capabilities {
			if g.Enabled && (!req.ViaApp || g.AllowAppUse) {
				hasAny = true
				break
			}
		}
		if !hasAny {
			return AccessDecision{Allowed: false, ShareID: rec.ID, Reason: "no permitted capabilities on share"}
		}
	} else {
		grant, ok := rec.Capabilities[string(capAction)]
		if !ok || !grant.Enabled {
			return AccessDecision{Allowed: false, ShareID: rec.ID, Reason: fmt.Sprintf("capability %s is not granted by share", capAction)}
		}
		if req.ViaApp && !grant.AllowAppUse {
			return AccessDecision{Allowed: false, ShareID: rec.ID, Reason: fmt.Sprintf("allow_app_use is not enabled for %s", capAction)}
		}
	}

	// 2. Check model allowlist (empty list grants NO models unless explicitly confirmed).
	if req.Model != "" && (req.Action == authz.ModelUse || req.Action == authz.ModelManage) {
		if !(rec.AllowAllModels && rec.AllowAllModelsConfirm) {
			matched := false
			for _, m := range rec.ModelAllowlist {
				if strings.EqualFold(strings.TrimSpace(m), strings.TrimSpace(req.Model)) {
					matched = true
					break
				}
			}
			if !matched {
				return AccessDecision{Allowed: false, ShareID: rec.ID, Reason: fmt.Sprintf("model %s is not in share allowlist", req.Model)}
			}
		}
	}

	// 3. Check MCP tool allowlist.
	if req.Tool != "" && req.Action == authz.MCPCall {
		matched := false
		for _, t := range rec.ToolAllowlist {
			if strings.EqualFold(strings.TrimSpace(t), strings.TrimSpace(req.Tool)) {
				matched = true
				break
			}
		}
		if !matched {
			return AccessDecision{Allowed: false, ShareID: rec.ID, Reason: fmt.Sprintf("tool %s is not in share allowlist", req.Tool)}
		}
	}

	// 4. Check start/end and max lifespan days.
	var hardDeadline *time.Time
	if rec.AccessStartAt != nil && now.Before(*rec.AccessStartAt) {
		return AccessDecision{
			Allowed:             false,
			ShareID:             rec.ID,
			Reason:              "share access window has not started yet",
			NextAvailableWindow: rec.AccessStartAt.UTC().Format(time.RFC3339),
		}
	}
	if rec.AccessEndAt != nil {
		if !now.Before(*rec.AccessEndAt) {
			return AccessDecision{Allowed: false, ShareID: rec.ID, Reason: "share has expired"}
		}
		t := rec.AccessEndAt.UTC()
		hardDeadline = &t
	}
	if rec.MaxLifespanDays > 0 {
		baseTime := rec.CreatedAt
		if rec.AcceptedAt != nil {
			baseTime = *rec.AcceptedAt
		}
		lifeEnd := baseTime.Add(time.Duration(rec.MaxLifespanDays) * 24 * time.Hour)
		if !now.Before(lifeEnd) {
			return AccessDecision{Allowed: false, ShareID: rec.ID, Reason: "share maximum lifespan has expired"}
		}
		if hardDeadline == nil || lifeEnd.Before(*hardDeadline) {
			hardDeadline = &lifeEnd
		}
	}

	// 5. Check daily time window in owner's IANA timezone.
	loc, err := time.LoadLocation(rec.Timezone)
	if err != nil {
		loc = time.UTC
	}
	localNow := now.In(loc)
	if rec.DailyWindowStart != "" && rec.DailyWindowEnd != "" {
		startMin, _ := parseClockMinutes(rec.DailyWindowStart)
		endMin, _ := parseClockMinutes(rec.DailyWindowEnd)
		curMin := localNow.Hour()*60 + localNow.Minute()
		inWindow := false
		var windowClose time.Time

		if startMin <= endMin {
			inWindow = curMin >= startMin && curMin < endMin
			windowClose = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), endMin/60, endMin%60, 0, 0, loc)
		} else {
			// Overnight window (e.g. 22:00 to 06:00).
			inWindow = curMin >= startMin || curMin < endMin
			if curMin >= startMin {
				tomorrow := localNow.AddDate(0, 0, 1)
				windowClose = time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), endMin/60, endMin%60, 0, 0, loc)
			} else {
				windowClose = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), endMin/60, endMin%60, 0, 0, loc)
			}
		}

		if !inWindow {
			nextOpen := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), startMin/60, startMin%60, 0, 0, loc)
			if !nextOpen.After(localNow) {
				nextOpen = nextOpen.AddDate(0, 0, 1)
			}
			return AccessDecision{
				Allowed:             false,
				ShareID:             rec.ID,
				Reason:              fmt.Sprintf("outside daily access window (%s-%s %s)", rec.DailyWindowStart, rec.DailyWindowEnd, rec.Timezone),
				NextAvailableWindow: nextOpen.Format(time.RFC3339),
			}
		}
		wcUTC := windowClose.UTC()
		if hardDeadline == nil || wcUTC.Before(*hardDeadline) {
			hardDeadline = &wcUTC
		}
	}

	// 6. Check daily active-runtime allowance (counts active execution time only, not queue wait).
	var remSecPtr *int64
	if rec.DailyRuntimeMinutes > 0 {
		budgetSec := int64(rec.DailyRuntimeMinutes) * 60
		rem := budgetSec - usage.ActiveSeconds
		if rem <= 0 {
			tomorrow := time.Date(localNow.Year(), localNow.Month(), localNow.Day()+1, 0, 0, 0, 0, loc)
			return AccessDecision{
				Allowed:             false,
				ShareID:             rec.ID,
				Reason:              "daily active runtime allowance exhausted",
				NextAvailableWindow: tomorrow.Format(time.RFC3339),
			}
		}
		remSecPtr = &rem
		budgetDeadline := now.Add(time.Duration(rem) * time.Second).UTC()
		if hardDeadline == nil || budgetDeadline.Before(*hardDeadline) {
			hardDeadline = &budgetDeadline
		}
	}

	// 7. Check concurrency limit (for execution actions at admission, not re-checks after slot acquisition).
	if !req.SkipConcurrency && req.Action != authz.ConnectorRead && rec.MaxConcurrency > 0 && usage.ActiveRequests >= rec.MaxConcurrency {
		return AccessDecision{
			Allowed: false,
			ShareID: rec.ID,
			Reason:  fmt.Sprintf("share concurrency limit reached (%d/%d)", usage.ActiveRequests, rec.MaxConcurrency),
		}
	}

	return AccessDecision{
		Allowed:           true,
		ShareID:           rec.ID,
		RemainingSeconds:  remSecPtr,
		EffectiveDeadline: hardDeadline,
	}
}

// AllowedShare implements authz.ShareChecker so all API handlers automatically honor
// active owner-granted shares and allow_app_use restrictions.
func (s Store) AllowedShare(ctx context.Context, recipientUserID, ownerUserID, connectorID string, action authz.Action, viaApp bool) (bool, error) {
	list, err := s.ListActiveForRecipientAndConnector(ctx, recipientUserID, connectorID)
	if err != nil {
		return false, err
	}
	now := time.Now().UTC()
	for _, rec := range list {
		if rec.OwnerUserID != ownerUserID {
			continue
		}
		usageDate := UsageDateInTimezone(now, rec.Timezone)
		usage, _ := s.GetDailyUsage(ctx, rec.ID, usageDate)
		dec := EvaluateAccess(now, rec, usage, AccessRequest{
			Action:          action,
			ViaApp:          viaApp,
			SkipConcurrency: true,
		})
		if dec.Allowed {
			return true, nil
		}
	}
	if !viaApp {
		if wsShares, werr := s.ListWorkspaceDeviceSharesForUserAndConnector(ctx, recipientUserID, connectorID); werr == nil {
			for _, ws := range wsShares {
				if ws.OwnerUserID != ownerUserID {
					continue
				}
				switch action {
				case authz.ConnectorRead:
					if ws.AllowModels || ws.AllowMCP {
						return true, nil
					}
				case authz.ModelUse:
					if ws.AllowModels {
						return true, nil
					}
				case authz.MCPRead, authz.MCPCall:
					if ws.AllowMCP {
						return true, nil
					}
				}
			}
		}
	}
	return false, nil
}

// ActiveTracker tracks running requests per share so revocation immediately cancels active work.
type ActiveTracker struct {
	mu     sync.Mutex
	active map[string]map[string]context.CancelFunc
}

func NewActiveTracker() *ActiveTracker {
	return &ActiveTracker{active: make(map[string]map[string]context.CancelFunc)}
}

func (t *ActiveTracker) Register(shareID, reqID string, cancel context.CancelFunc) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.active[shareID] == nil {
		t.active[shareID] = make(map[string]context.CancelFunc)
	}
	t.active[shareID][reqID] = cancel
}

func (t *ActiveTracker) Unregister(shareID, reqID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if m := t.active[shareID]; m != nil {
		delete(m, reqID)
		if len(m) == 0 {
			delete(t.active, shareID)
		}
	}
}

func (t *ActiveTracker) CancelShare(shareID string) int {
	t.mu.Lock()
	m := t.active[shareID]
	delete(t.active, shareID)
	t.mu.Unlock()
	for _, cancel := range m {
		cancel()
	}
	return len(m)
}

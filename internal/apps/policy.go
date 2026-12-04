package apps

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
)

// VerifyPKCE enforces S256 PKCE verification per RFC 9700.
func VerifyPKCE(verifier, challenge, method string) bool {
	if strings.ToUpper(strings.TrimSpace(method)) != "S256" {
		return false
	}
	if len(verifier) < 43 || len(verifier) > 128 || challenge == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(computed), []byte(challenge)) == 1
}

type GrantDecision struct {
	Allowed           bool
	Reason            string
	RemainingSeconds  *int64
	EffectiveDeadline *time.Time
}

func parseClockMin(hhmm string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(hhmm), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, e1 := strconv.Atoi(parts[0])
	m, e2 := strconv.Atoi(parts[1])
	if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func UsageDateInTZ(now time.Time, tz string) string {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	return now.In(loc).Format("2006-01-02")
}

func EvaluateAppGrant(now time.Time, g AppGrant, usage DailyUsage, action authz.Action, model, tool string) GrantDecision {
	if g.Status != "active" || g.RevokedAt != nil {
		return GrantDecision{Allowed: false, Reason: "app grant is revoked"}
	}

	// Scope check.
	hasScope := false
	for _, sc := range g.Scopes {
		if authz.Action(sc) == action {
			hasScope = true
			break
		}
	}
	if !hasScope {
		return GrantDecision{Allowed: false, Reason: fmt.Sprintf("app grant does not include scope %s", action)}
	}

	// Model allowlist check (empty list grants no models for model.use).
	if model != "" && action == authz.ModelUse {
		okModel := false
		for _, m := range g.ModelAllowlist {
			if strings.EqualFold(strings.TrimSpace(m), strings.TrimSpace(model)) {
				okModel = true
				break
			}
		}
		if !okModel {
			return GrantDecision{Allowed: false, Reason: fmt.Sprintf("model %s is not in app grant allowlist", model)}
		}
	}

	// Tool allowlist check.
	if tool != "" && action == authz.MCPCall {
		okTool := false
		for _, t := range g.ToolAllowlist {
			if strings.EqualFold(strings.TrimSpace(t), strings.TrimSpace(tool)) {
				okTool = true
				break
			}
		}
		if !okTool {
			return GrantDecision{Allowed: false, Reason: fmt.Sprintf("tool %s is not in app grant allowlist", tool)}
		}
	}

	// Expiry & lifespan.
	var deadline *time.Time
	if g.AccessEndAt != nil {
		if !now.Before(*g.AccessEndAt) {
			return GrantDecision{Allowed: false, Reason: "app grant expired"}
		}
		t := g.AccessEndAt.UTC()
		deadline = &t
	}
	if g.MaxLifespanDays > 0 {
		lifeEnd := g.CreatedAt.Add(time.Duration(g.MaxLifespanDays) * 24 * time.Hour)
		if !now.Before(lifeEnd) {
			return GrantDecision{Allowed: false, Reason: "app grant lifespan expired"}
		}
		if deadline == nil || lifeEnd.Before(*deadline) {
			deadline = &lifeEnd
		}
	}

	// Daily time window.
	loc, err := time.LoadLocation(g.Timezone)
	if err != nil {
		loc = time.UTC
	}
	localNow := now.In(loc)
	if g.DailyWindowStart != "" && g.DailyWindowEnd != "" {
		sMin, ok1 := parseClockMin(g.DailyWindowStart)
		eMin, ok2 := parseClockMin(g.DailyWindowEnd)
		if ok1 && ok2 {
			cur := localNow.Hour()*60 + localNow.Minute()
			inWin := false
			var closeAt time.Time
			if sMin <= eMin {
				inWin = cur >= sMin && cur < eMin
				closeAt = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), eMin/60, eMin%60, 0, 0, loc)
			} else {
				inWin = cur >= sMin || cur < eMin
				if cur >= sMin {
					tm := localNow.AddDate(0, 0, 1)
					closeAt = time.Date(tm.Year(), tm.Month(), tm.Day(), eMin/60, eMin%60, 0, 0, loc)
				} else {
					closeAt = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), eMin/60, eMin%60, 0, 0, loc)
				}
			}
			if !inWin {
				return GrantDecision{Allowed: false, Reason: "outside app grant daily window"}
			}
			cUTC := closeAt.UTC()
			if deadline == nil || cUTC.Before(*deadline) {
				deadline = &cUTC
			}
		}
	}

	// Daily runtime allowance.
	var remPtr *int64
	if g.DailyRuntimeMinutes > 0 {
		rem := int64(g.DailyRuntimeMinutes)*60 - usage.ActiveSeconds
		if rem <= 0 {
			return GrantDecision{Allowed: false, Reason: "app grant daily runtime allowance exhausted"}
		}
		remPtr = &rem
		bDL := now.Add(time.Duration(rem) * time.Second).UTC()
		if deadline == nil || bDL.Before(*deadline) {
			deadline = &bDL
		}
	}

	// Concurrency.
	if action != authz.ConnectorRead && g.MaxConcurrency > 0 && usage.ActiveRequests >= g.MaxConcurrency {
		return GrantDecision{Allowed: false, Reason: "app grant concurrency limit reached"}
	}

	return GrantDecision{Allowed: true, RemainingSeconds: remPtr, EffectiveDeadline: deadline}
}

// AllowedApp implements authz.AppGrantChecker.
func (s Store) AllowedApp(ctx context.Context, userID, appID, connectorID string, action authz.Action) (bool, error) {
	grants, err := s.ListActiveGrantsForAppUser(ctx, userID, appID, connectorID)
	if err != nil {
		return false, err
	}
	now := time.Now().UTC()
	for _, g := range grants {
		usage, _ := s.GetDailyUsage(ctx, g.ID, UsageDateInTZ(now, g.Timezone))
		usage.ActiveRequests = 0 // Concurrency slot is enforced at admission, not policy re-check.
		if EvaluateAppGrant(now, g, usage, action, "", "").Allowed {
			return true, nil
		}
	}
	return false, nil
}

type ActiveTracker struct {
	mu     sync.Mutex
	active map[string]map[string]context.CancelFunc
}

func NewActiveTracker() *ActiveTracker {
	return &ActiveTracker{active: make(map[string]map[string]context.CancelFunc)}
}

func (t *ActiveTracker) Register(grantID, reqID string, cancel context.CancelFunc) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.active[grantID] == nil {
		t.active[grantID] = make(map[string]context.CancelFunc)
	}
	t.active[grantID][reqID] = cancel
}

func (t *ActiveTracker) Unregister(grantID, reqID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if m := t.active[grantID]; m != nil {
		delete(m, reqID)
		if len(m) == 0 {
			delete(t.active, grantID)
		}
	}
}

func (t *ActiveTracker) CancelGrant(grantID string) int {
	t.mu.Lock()
	m := t.active[grantID]
	delete(t.active, grantID)
	t.mu.Unlock()
	for _, c := range m {
		c()
	}
	return len(m)
}

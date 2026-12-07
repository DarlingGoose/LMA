package events

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

const (
	MaxWebhookBodyBytes  = 512 * 1024
	DefaultReplayHorizon = 5 * time.Minute
)

// Subscription is a provider-neutral, opt-in (disabled by default) event
// trigger binding a repository to a workflow template and strict policy bounds.
type Subscription struct {
	ID                 string               `json:"id"`
	ProjectID          string               `json:"project_id"`
	OwnerPrincipalID   string               `json:"owner_principal_id"`
	Provider           string               `json:"provider"`
	RepoImmutableID    string               `json:"repo_immutable_id"`
	InstallationID     string               `json:"installation_id,omitempty"`
	AllowedEvents      []string             `json:"allowed_events"` // e.g. pull_request.opened, pull_request.synchronize, issue_comment.created
	AllowedActors      []string             `json:"allowed_actors"` // explicit allowlist of authorized senders
	TemplateID         string               `json:"template_id"`
	TemplateVersion    string               `json:"template_version"`
	Enabled            bool                 `json:"enabled"`            // false by default
	AllowAutoComment   bool                 `json:"allow_auto_comment"` // independent opt-in, false by default
	AllowFixCommand    bool                 `json:"allow_fix_command"`  // independent opt-in, false by default
	AllowForkTests     bool                 `json:"allow_fork_tests"`   // false by default
	StorageMode        workflow.StorageMode `json:"storage_mode"`
	StorageConnectorID string               `json:"storage_connector_id,omitempty"`
	BudgetCeiling      workflow.Budget      `json:"budget_ceiling"`
	CooldownSeconds    int                  `json:"cooldown_seconds"`
	WebhookSecret      string               `json:"-"` // write-only; never serialized to API/SSE/logs
	CreatedAt          time.Time            `json:"created_at"`
}

// DeliveryAudit records safe, redacted delivery-to-run lineage without raw payloads.
type DeliveryAudit struct {
	DeliveryID     string    `json:"delivery_id"`
	SubscriptionID string    `json:"subscription_id,omitempty"`
	Event          string    `json:"event"`
	Action         string    `json:"action,omitempty"`
	RepoID         string    `json:"repo_id,omitempty"`
	PRNumber       int       `json:"pr_number,omitempty"`
	HeadSHA        string    `json:"head_sha,omitempty"`
	Sender         string    `json:"sender,omitempty"`
	Outcome        string    `json:"outcome"` // accepted | deduplicated | ignored_loop | rejected
	RunID          string    `json:"run_id,omitempty"`
	SupersededRun  string    `json:"superseded_run_id,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	ReceivedAt     time.Time `json:"received_at"`
}

// IncomingWebhook is the raw HTTP webhook envelope verified by WebhookReceiver.
type IncomingWebhook struct {
	DeliveryID string
	Event      string
	Signature  string // e.g. "sha256=<hex>"
	Timestamp  time.Time
	RawBody    []byte
}

// WebhookPayload is the bounded structured subset parsed from a GitHub webhook.
type WebhookPayload struct {
	Action       string `json:"action"`
	Installation struct {
		ID string `json:"id"`
	} `json:"installation"`
	Repository struct {
		ID string `json:"id"`
	} `json:"repository"`
	Sender struct {
		Login string `json:"login"`
		Type  string `json:"type"` // User | Bot
	} `json:"sender"`
	PullRequest *struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Head   struct {
			SHA  string `json:"sha"`
			Ref  string `json:"ref"`
			Fork bool   `json:"fork"`
		} `json:"head"`
	} `json:"pull_request,omitempty"`
	Issue *struct {
		Number int `json:"number"`
	} `json:"issue,omitempty"`
	Comment *struct {
		Body string `json:"body"`
	} `json:"comment,omitempty"`
}

// CommandIntent is a bounded structured command parsed from a PR comment.
type CommandIntent string

const (
	CommandNone   CommandIntent = ""
	CommandReview CommandIntent = "review"
	CommandFix    CommandIntent = "fix"
)

// ParseCommentCommand strictly parses `/lma review` or `/lma fix` from the
// first non-empty line of a comment. Free-form text can NEVER grant permissions.
func ParseCommentCommand(body string) CommandIntent {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if lower == "/lma review" || strings.HasPrefix(lower, "/lma review ") {
			return CommandReview
		}
		if lower == "/lma fix" || strings.HasPrefix(lower, "/lma fix ") {
			return CommandFix
		}
		return CommandNone
	}
	return CommandNone
}

// WebhookResult describes the outcome of processing an authenticated webhook.
type WebhookResult struct {
	DeliveryID      string        `json:"delivery_id"`
	Accepted        bool          `json:"accepted"`
	Deduplicated    bool          `json:"deduplicated,omitempty"`
	IgnoredLoop     bool          `json:"ignored_loop,omitempty"`
	RunID           string        `json:"run_id,omitempty"`
	SupersededRunID string        `json:"superseded_run_id,omitempty"`
	Command         CommandIntent `json:"command,omitempty"`
	Reason          string        `json:"reason,omitempty"`
}

// WebhookReceiver validates HMAC-SHA256 signatures, enforces subscription
// policies, deduplicates deliveries, prevents bot loops, supersedes stale PR
// head runs, and creates durable workflow runs in the existing workflow.RunStore.
type WebhookReceiver struct {
	mu            sync.Mutex
	store         workflow.RunStore
	subs          map[string]*Subscription
	deliveries    map[string]string // deliveryID -> runID (durable inbox)
	activePRRuns  map[string]string // "repoID#prNum" -> active runID
	localOnline   map[string]bool
	audits        []DeliveryAudit
	replayHorizon time.Duration
	clock         workflow.Clock
}

// NewWebhookReceiver constructs a WebhookReceiver backed by workflow.RunStore.
func NewWebhookReceiver(store workflow.RunStore, clock workflow.Clock) *WebhookReceiver {
	if clock == nil {
		clock = workflow.RealClock{}
	}
	return &WebhookReceiver{
		store:         store,
		subs:          make(map[string]*Subscription),
		deliveries:    make(map[string]string),
		activePRRuns:  make(map[string]string),
		localOnline:   make(map[string]bool),
		replayHorizon: DefaultReplayHorizon,
		clock:         clock,
	}
}

// SetConnectorOnline toggles local storage availability for local-mode subscriptions.
func (r *WebhookReceiver) SetConnectorOnline(connectorID string, online bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.localOnline[connectorID] = online
}

// UpsertSubscription registers or updates an event subscription.
func (r *WebhookReceiver) UpsertSubscription(sub Subscription) error {
	if strings.TrimSpace(sub.ID) == "" || strings.TrimSpace(sub.ProjectID) == "" || strings.TrimSpace(sub.RepoImmutableID) == "" {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "subscription", "id, project_id, and repo_immutable_id are required")
	}
	if strings.TrimSpace(sub.WebhookSecret) == "" {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "webhook_secret", "webhook secret is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := sub
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = r.clock.Now().UTC()
	}
	r.subs[cp.ID] = &cp
	return nil
}

// ListSubscriptions returns safe subscription metadata for a project (WebhookSecret is json:"-").
func (r *WebhookReceiver) ListSubscriptions(projectID string) []Subscription {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Subscription
	for _, s := range r.subs {
		if s.ProjectID == projectID {
			cp := *s
			cp.WebhookSecret = ""
			out = append(out, cp)
		}
	}
	return out
}

// HandleGitHubWebhook verifies and processes a signed GitHub webhook delivery.
func (r *WebhookReceiver) HandleGitHubWebhook(ctx context.Context, subID string, in IncomingWebhook) (WebhookResult, error) {
	now := r.clock.Now().UTC()

	if len(in.RawBody) == 0 || len(in.RawBody) > MaxWebhookBodyBytes {
		err := workflow.NewError(workflow.ErrCodePayloadTooLarge, "webhook payload empty or exceeds size limit")
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: in.Event, Outcome: "rejected", Reason: err.Error(), ReceivedAt: now})
		return WebhookResult{}, err
	}
	if strings.TrimSpace(in.DeliveryID) == "" {
		return WebhookResult{}, workflow.FieldError(workflow.ErrCodeInvalidContract, "delivery_id", "delivery_id header is required")
	}
	if !in.Timestamp.IsZero() && now.Sub(in.Timestamp) > r.replayHorizon {
		err := workflow.NewError(workflow.ErrCodeForbidden, "webhook timestamp outside replay horizon")
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: in.Event, Outcome: "rejected", Reason: err.Error(), ReceivedAt: now})
		return WebhookResult{}, err
	}

	r.mu.Lock()
	sub, ok := r.subs[subID]
	if !ok {
		r.mu.Unlock()
		return WebhookResult{}, workflow.NewError(workflow.ErrCodeNotFound, "subscription not found")
	}
	subCopy := *sub
	// Deduplicate durable delivery ID across replicas.
	if prevRunID, seen := r.deliveries[in.DeliveryID]; seen {
		r.mu.Unlock()
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: in.Event, Outcome: "deduplicated", RunID: prevRunID, ReceivedAt: now})
		return WebhookResult{DeliveryID: in.DeliveryID, Accepted: true, Deduplicated: true, RunID: prevRunID}, nil
	}
	r.mu.Unlock()

	// 1. Constant-time HMAC-SHA256 signature verification.
	if !VerifyHMACSHA256(subCopy.WebhookSecret, in.RawBody, in.Signature) {
		err := workflow.NewError(workflow.ErrCodeUnauthorized, "invalid webhook HMAC-SHA256 signature")
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: in.Event, Outcome: "rejected", Reason: err.Error(), ReceivedAt: now})
		return WebhookResult{}, err
	}

	// 2. Subscription must be explicitly enabled.
	if !subCopy.Enabled {
		err := workflow.NewError(workflow.ErrCodeForbidden, "event subscription is disabled")
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: in.Event, Outcome: "rejected", Reason: err.Error(), ReceivedAt: now})
		return WebhookResult{}, err
	}

	// 3. Local-only privacy check: if local connector is offline, reject rather than spill payload to hosted.
	if subCopy.StorageMode == workflow.StorageModeLocal {
		r.mu.Lock()
		online, tracked := r.localOnline[subCopy.StorageConnectorID]
		r.mu.Unlock()
		if tracked && !online {
			err := workflow.NewError(workflow.ErrCodeStorageOffline, "local storage offline; webhook payload will not spill to hosted storage")
			r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: in.Event, Outcome: "rejected", Reason: err.Error(), ReceivedAt: now})
			return WebhookResult{}, err
		}
	}

	// 4. Parse & validate payload identity.
	var payload WebhookPayload
	if err := json.Unmarshal(in.RawBody, &payload); err != nil {
		werr := workflow.WrapError(workflow.ErrCodeInvalidContract, "malformed webhook JSON", err)
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: in.Event, Outcome: "rejected", Reason: werr.Error(), ReceivedAt: now})
		return WebhookResult{}, werr
	}
	if payload.Repository.ID != subCopy.RepoImmutableID {
		err := workflow.NewError(workflow.ErrCodeForbidden, "webhook repository identity mismatch")
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: in.Event, RepoID: payload.Repository.ID, Outcome: "rejected", Reason: err.Error(), ReceivedAt: now})
		return WebhookResult{}, err
	}
	if subCopy.InstallationID != "" && payload.Installation.ID != subCopy.InstallationID {
		err := workflow.NewError(workflow.ErrCodeForbidden, "webhook installation identity mismatch")
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: in.Event, Outcome: "rejected", Reason: err.Error(), ReceivedAt: now})
		return WebhookResult{}, err
	}

	// 5. Loop prevention: ignore bot accounts and LMA origin markers.
	if strings.EqualFold(payload.Sender.Type, "Bot") || strings.EqualFold(payload.Sender.Login, "lma-bot") {
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: in.Event, Sender: payload.Sender.Login, Outcome: "ignored_loop", Reason: "bot sender ignored", ReceivedAt: now})
		return WebhookResult{DeliveryID: in.DeliveryID, Accepted: false, IgnoredLoop: true, Reason: "bot sender ignored"}, nil
	}
	if payload.Comment != nil && (strings.Contains(payload.Comment.Body, "lma-review:") || strings.Contains(payload.Comment.Body, "lma-run:")) {
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: in.Event, Sender: payload.Sender.Login, Outcome: "ignored_loop", Reason: "origin marker detected", ReceivedAt: now})
		return WebhookResult{DeliveryID: in.DeliveryID, Accepted: false, IgnoredLoop: true, Reason: "origin marker detected"}, nil
	}

	// 6. Verify allowed event/action and sender allowlist.
	eventKey := in.Event
	if payload.Action != "" {
		eventKey = in.Event + "." + payload.Action
	}
	if !containsStr(subCopy.AllowedEvents, eventKey) {
		err := workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("event %q is not enabled on subscription", eventKey))
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: eventKey, Sender: payload.Sender.Login, Outcome: "rejected", Reason: err.Error(), ReceivedAt: now})
		return WebhookResult{}, err
	}
	if len(subCopy.AllowedActors) > 0 && !containsStr(subCopy.AllowedActors, payload.Sender.Login) {
		err := workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("sender %q is not in subscription allowlist", payload.Sender.Login))
		r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: eventKey, Sender: payload.Sender.Login, Outcome: "rejected", Reason: err.Error(), ReceivedAt: now})
		return WebhookResult{}, err
	}

	// 7. Handle structured comment commands (/lma review, /lma fix).
	var cmd CommandIntent
	prNumber := 0
	headSHA := ""
	if payload.PullRequest != nil {
		prNumber = payload.PullRequest.Number
		headSHA = payload.PullRequest.Head.SHA
	} else if payload.Issue != nil {
		prNumber = payload.Issue.Number
	}

	if in.Event == "issue_comment" && payload.Comment != nil {
		cmd = ParseCommentCommand(payload.Comment.Body)
		if cmd == CommandNone {
			return WebhookResult{DeliveryID: in.DeliveryID, Accepted: false, Reason: "no structured /lma command"}, nil
		}
		if cmd == CommandFix && !subCopy.AllowFixCommand {
			err := workflow.NewError(workflow.ErrCodeForbidden, "/lma fix rejected: subscription does not grant write/fix automation")
			r.recordAudit(DeliveryAudit{DeliveryID: in.DeliveryID, SubscriptionID: subID, Event: eventKey, Sender: payload.Sender.Login, Outcome: "rejected", Reason: err.Error(), ReceivedAt: now})
			return WebhookResult{}, err
		}
	}

	// 8. Supersede any previous active review run for the same (repo, PR) on rapid head updates.
	prKey := fmt.Sprintf("%s#%d", subCopy.RepoImmutableID, prNumber)
	var supersededRunID string
	r.mu.Lock()
	if prevID, exists := r.activePRRuns[prKey]; exists && prNumber > 0 {
		supersededRunID = prevID
	}
	r.mu.Unlock()

	if supersededRunID != "" && r.store != nil {
		if prevRun, err := r.store.GetRun(ctx, subCopy.ProjectID, supersededRunID); err == nil && !prevRun.Status.IsTerminal() {
			prevRun.Status = workflow.RunStatusCanceled
			prevRun.ErrorMessage = "superseded by newer PR head webhook delivery " + in.DeliveryID
			prevRun.UpdatedAt = now
			_, _ = r.store.TransitionRun(ctx, subCopy.ProjectID, supersededRunID, prevRun.Version, prevRun, nil)
		}
	}

	// 9. Create durable workflow run in existing workflow.RunStore.
	runID := "run_evt_" + uuid.NewString()[:12]
	pol, _ := reliability.PresetPolicy(reliability.ModeFast)
	budget := subCopy.BudgetCeiling
	if budget == (workflow.Budget{}) {
		budget = workflow.DefaultBudget()
	}
	mode := subCopy.StorageMode
	if mode == "" {
		mode = workflow.StorageModeHosted
	}
	objective := fmt.Sprintf("Event-triggered %s for repo %s PR #%d (head %s)", eventKey, subCopy.RepoImmutableID, prNumber, headSHA)
	if cmd == CommandFix {
		objective = fmt.Sprintf("Authorized /lma fix coding run for repo %s PR #%d (run-owned branch only)", subCopy.RepoImmutableID, prNumber)
	}
	run := workflow.Run{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               runID,
		Status:           workflow.RunStatusCreated,
		ValidationStatus: workflow.ValidationStatusNotRun,
		SourceCoverage:   workflow.SourceCoverageUnknown,
		Scope: workflow.Scope{
			ProjectID:          subCopy.ProjectID,
			PrincipalID:        subCopy.OwnerPrincipalID,
			PrincipalKind:      workflow.PrincipalBrowser,
			StorageMode:        mode,
			StorageConnectorID: subCopy.StorageConnectorID,
		},
		Snapshot: workflow.RunSnapshot{
			Objective:         objective,
			ReliabilityPolicy: pol,
			Budget:            budget,
			Template: &workflow.TemplateProvenance{
				TemplateID:      subCopy.TemplateID,
				TemplateVersion: subCopy.TemplateVersion,
			},
			CreatedAt: now,
		},
		IdempotencyKey: "webhook:" + in.DeliveryID,
		Version:        1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	if r.store != nil {
		if _, _, err := r.store.CreateRun(ctx, run, nil); err != nil {
			return WebhookResult{}, err
		}
	}

	r.mu.Lock()
	r.deliveries[in.DeliveryID] = runID
	if prNumber > 0 {
		r.activePRRuns[prKey] = runID
	}
	r.mu.Unlock()

	r.recordAudit(DeliveryAudit{
		DeliveryID:     in.DeliveryID,
		SubscriptionID: subID,
		Event:          eventKey,
		Action:         payload.Action,
		RepoID:         subCopy.RepoImmutableID,
		PRNumber:       prNumber,
		HeadSHA:        headSHA,
		Sender:         payload.Sender.Login,
		Outcome:        "accepted",
		RunID:          runID,
		SupersededRun:  supersededRunID,
		ReceivedAt:     now,
	})

	return WebhookResult{
		DeliveryID:      in.DeliveryID,
		Accepted:        true,
		RunID:           runID,
		SupersededRunID: supersededRunID,
		Command:         cmd,
	}, nil
}

// Audits returns a copy of the redacted delivery-to-run audit log.
func (r *WebhookReceiver) Audits() []DeliveryAudit {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]DeliveryAudit, len(r.audits))
	copy(out, r.audits)
	return out
}

func (r *WebhookReceiver) recordAudit(entry DeliveryAudit) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.audits = append(r.audits, entry)
}

// SignHMACSHA256 computes a GitHub-compatible sha256=<hex> signature.
func SignHMACSHA256(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyHMACSHA256 verifies a sha256=<hex> signature in constant time.
func VerifyHMACSHA256(secret string, body []byte, signatureHeader string) bool {
	if secret == "" || !strings.HasPrefix(signatureHeader, "sha256=") {
		return false
	}
	expected := SignHMACSHA256(secret, body)
	return hmac.Equal([]byte(expected), []byte(signatureHeader))
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), strings.TrimSpace(target)) {
			return true
		}
	}
	return false
}

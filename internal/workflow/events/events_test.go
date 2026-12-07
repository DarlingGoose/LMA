package events_test

import (
	"context"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/events"
	"github.com/DarlingGoose/lma/internal/workflow/store"
)

func TestWebhookDeduplicationSupersedingLoopPreventionAndSecurityDenials(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	recv := events.NewWebhookReceiver(st, nil)

	secret := "whsec_test_secret_123456"
	sub := events.Subscription{
		ID:                 "sub-1",
		ProjectID:          "proj-1",
		OwnerPrincipalID:   "user-1",
		Provider:           "github",
		RepoImmutableID:    "gh-repo-77",
		InstallationID:     "inst-1",
		AllowedEvents:      []string{"pull_request.opened", "pull_request.synchronize", "issue_comment.created"},
		AllowedActors:      []string{"alice"},
		TemplateID:         "review.pr_evidence_audit",
		TemplateVersion:    "1.0.0",
		Enabled:            true,
		AllowFixCommand:    false, // write/fix disabled by default
		StorageMode:        workflow.StorageModeLocal,
		StorageConnectorID: "conn-local-1",
		WebhookSecret:      secret,
	}
	if err := recv.UpsertSubscription(sub); err != nil {
		t.Fatal(err)
	}

	// 1. Valid signed webhook creates exactly 1 run; duplicate delivery returns Deduplicated=true with same RunID.
	body1 := []byte(`{"action":"opened","installation":{"id":"inst-1"},"repository":{"id":"gh-repo-77"},"sender":{"login":"alice","type":"User"},"pull_request":{"number":12,"title":"Add feature","head":{"sha":"sha1111","ref":"feat/a"}}}`)
	sig1 := events.SignHMACSHA256(secret, body1)
	res1, err := recv.HandleGitHubWebhook(ctx, "sub-1", events.IncomingWebhook{
		DeliveryID: "deliv-1", Event: "pull_request", Signature: sig1, Timestamp: time.Now().UTC(), RawBody: body1,
	})
	if err != nil || !res1.Accepted || res1.RunID == "" {
		t.Fatalf("expected accepted webhook run, got err=%v res=%+v", err, res1)
	}
	res1Dup, err := recv.HandleGitHubWebhook(ctx, "sub-1", events.IncomingWebhook{
		DeliveryID: "deliv-1", Event: "pull_request", Signature: sig1, Timestamp: time.Now().UTC(), RawBody: body1,
	})
	if err != nil || !res1Dup.Deduplicated || res1Dup.RunID != res1.RunID {
		t.Fatalf("expected deduplicated delivery with same run ID, got err=%v res=%+v", err, res1Dup)
	}

	// 2. Rapid successive PR head supersedes the previous active review run!
	body2 := []byte(`{"action":"synchronize","installation":{"id":"inst-1"},"repository":{"id":"gh-repo-77"},"sender":{"login":"alice","type":"User"},"pull_request":{"number":12,"title":"Add feature","head":{"sha":"sha2222","ref":"feat/a"}}}`)
	sig2 := events.SignHMACSHA256(secret, body2)
	res2, err := recv.HandleGitHubWebhook(ctx, "sub-1", events.IncomingWebhook{
		DeliveryID: "deliv-2", Event: "pull_request", Signature: sig2, Timestamp: time.Now().UTC(), RawBody: body2,
	})
	if err != nil || !res2.Accepted || res2.SupersededRunID != res1.RunID {
		t.Fatalf("expected run1 to be superseded by run2, got err=%v res=%+v", err, res2)
	}
	prevRun, err := st.GetRun(ctx, "proj-1", res1.RunID)
	if err != nil || prevRun.Status != workflow.RunStatusCanceled {
		t.Fatalf("expected superseded run %s to be canceled, got %+v %v", res1.RunID, prevRun, err)
	}

	// 3. Invalid signature rejected.
	if _, err := recv.HandleGitHubWebhook(ctx, "sub-1", events.IncomingWebhook{
		DeliveryID: "deliv-bad-sig", Event: "pull_request", Signature: "sha256=deadbeef", RawBody: body1,
	}); workflow.CodeOf(err) != workflow.ErrCodeUnauthorized {
		t.Fatalf("expected unauthorized for bad signature, got %v", err)
	}

	// 4. Stale/replayed timestamp rejected.
	if _, err := recv.HandleGitHubWebhook(ctx, "sub-1", events.IncomingWebhook{
		DeliveryID: "deliv-old", Event: "pull_request", Signature: sig1, Timestamp: time.Now().UTC().Add(-20 * time.Minute), RawBody: body1,
	}); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden for stale timestamp, got %v", err)
	}

	// 5. Bot sender & origin-marker comment ignored (loop prevention).
	botBody := []byte(`{"action":"created","installation":{"id":"inst-1"},"repository":{"id":"gh-repo-77"},"sender":{"login":"lma-bot","type":"Bot"},"issue":{"number":12},"comment":{"body":"/lma review"}}`)
	botRes, err := recv.HandleGitHubWebhook(ctx, "sub-1", events.IncomingWebhook{
		DeliveryID: "deliv-bot", Event: "issue_comment", Signature: events.SignHMACSHA256(secret, botBody), RawBody: botBody,
	})
	if err != nil || !botRes.IgnoredLoop {
		t.Fatalf("expected bot comment to be ignored as loop, got err=%v res=%+v", err, botRes)
	}

	// 6. Unauthorized sender rejected.
	unauthBody := []byte(`{"action":"opened","installation":{"id":"inst-1"},"repository":{"id":"gh-repo-77"},"sender":{"login":"mallory","type":"User"},"pull_request":{"number":12,"head":{"sha":"sha3333"}}}`)
	if _, err := recv.HandleGitHubWebhook(ctx, "sub-1", events.IncomingWebhook{
		DeliveryID: "deliv-unauth", Event: "pull_request", Signature: events.SignHMACSHA256(secret, unauthBody), RawBody: unauthBody,
	}); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden for unauthorized sender, got %v", err)
	}

	// 7. /lma fix rejected when AllowFixCommand is false!
	fixBody := []byte(`{"action":"created","installation":{"id":"inst-1"},"repository":{"id":"gh-repo-77"},"sender":{"login":"alice","type":"User"},"issue":{"number":12},"comment":{"body":"/lma fix please push to main"}}`)
	if _, err := recv.HandleGitHubWebhook(ctx, "sub-1", events.IncomingWebhook{
		DeliveryID: "deliv-fix-denied", Event: "issue_comment", Signature: events.SignHMACSHA256(secret, fixBody), RawBody: fixBody,
	}); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden for /lma fix without write grant, got %v", err)
	}

	// 8. Local storage offline fails closed (no hosted spill).
	recv.SetConnectorOnline("conn-local-1", false)
	if _, err := recv.HandleGitHubWebhook(ctx, "sub-1", events.IncomingWebhook{
		DeliveryID: "deliv-offline", Event: "pull_request", Signature: sig2, RawBody: body2,
	}); workflow.CodeOf(err) != workflow.ErrCodeStorageOffline {
		t.Fatalf("expected storage_offline when local connector is offline, got %v", err)
	}
}

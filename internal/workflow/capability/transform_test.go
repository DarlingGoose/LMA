package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
)

func TestTransformRowsProjectFilterJoinAndProvenance(t *testing.T) {
	inputs := map[string][]byte{
		"people": []byte(`[{"id":1,"name":"Ada","private":"x"},{"id":2,"name":"Lin","private":"y"}]`),
		"scores": []byte(`[{"person_id":1,"score":9},{"person_id":1,"score":8},{"person_id":2,"score":7}]`),
	}
	call := func(args string) map[string]any {
		t.Helper()
		var params map[string]any
		if err := json.Unmarshal([]byte(args), &params); err != nil {
			t.Fatal(err)
		}
		_, raw, err := transformRows(context.Background(), nil, Descriptor{}, workflow.CapabilityCallRequest{Inputs: inputs}, params)
		if err != nil {
			t.Fatal(err)
		}
		var result map[string]any
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		if len(result["provenance"].([]any)) == 0 {
			t.Fatal("missing provenance")
		}
		return result
	}
	projected := call(`{"op":"project","input":"people","fields":["id","name"]}`)["rows"].([]any)
	if len(projected) != 2 || projected[0].(map[string]any)["private"] != nil {
		t.Fatalf("unsafe projection: %#v", projected)
	}
	filtered := call(`{"op":"filter","input":"people","field":"name","equals":"Ada"}`)["rows"].([]any)
	if len(filtered) != 1 || filtered[0].(map[string]any)["id"] != float64(1) {
		t.Fatalf("bad filter: %#v", filtered)
	}
	empty := call(`{"op":"filter","input":"people","field":"name","equals":"Nobody"}`)["rows"].([]any)
	if len(empty) != 0 {
		t.Fatalf("expected empty array: %#v", empty)
	}
	joined := call(`{"op":"join","left":"people","right":"scores","left_key":"id","right_key":"person_id"}`)["rows"].([]any)
	if len(joined) != 3 {
		t.Fatalf("bad join: %#v", joined)
	}
	limited := call(`{"op":"join","left":"people","right":"scores","left_key":"id","right_key":"person_id","limit":1}`)["rows"].([]any)
	if len(limited) != 1 {
		t.Fatalf("limit ignored: %#v", limited)
	}
}

func TestTransformRowsRejectsMissingInputsFanoutAndCancellation(t *testing.T) {
	input := []byte(`[{"id":1}]`)
	var many []map[string]int
	for i := 0; i < 17; i++ {
		many = append(many, map[string]int{"id": 1})
	}
	right, _ := json.Marshal(many)
	for _, tc := range []struct {
		name   string
		args   map[string]any
		inputs map[string][]byte
		want   string
	}{
		{"missing", map[string]any{"op": "project", "input": "secret", "fields": []any{"id"}}, map[string][]byte{"left": input}, "unavailable"},
		{"fanout", map[string]any{"op": "join", "left": "left", "right": "right", "left_key": "id", "right_key": "id", "limit": float64(1)}, map[string][]byte{"left": input, "right": right}, "fan-out"},
		{"path", map[string]any{"op": "filter", "input": "left", "path": "__proto__.x", "field": "id", "equals": float64(1)}, map[string][]byte{"left": input}, "path"},
		{"fractional_limit", map[string]any{"op": "project", "input": "left", "fields": []any{"id"}, "limit": float64(1.5)}, map[string][]byte{"left": input}, "integer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := transformRows(context.Background(), nil, Descriptor{}, workflow.CapabilityCallRequest{Inputs: tc.inputs}, tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := transformRows(ctx, nil, Descriptor{}, workflow.CapabilityCallRequest{Inputs: map[string][]byte{"left": input}}, map[string]any{"op": "project", "input": "left", "fields": []any{"id"}})
	if err != context.Canceled {
		t.Fatalf("cancellation ignored: %v", err)
	}
}

func TestTransformRowsReproducible(t *testing.T) {
	req := workflow.CapabilityCallRequest{Inputs: map[string][]byte{"data": []byte(`[{"id":1,"name":"Ada"},{"id":2,"name":"Lin"}]`)}}
	args := map[string]any{"op": "project", "input": "data", "fields": []any{"name"}}
	_, first, err := transformRows(context.Background(), nil, Descriptor{}, req, args)
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := transformRows(context.Background(), nil, Descriptor{}, req, args)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("nondeterministic output: %s %s %v", first, second, err)
	}
}

func TestTransformRegistryAuthorizationAndSchema(t *testing.T) {
	scope := workflow.Scope{ProjectID: "project", PrincipalID: "user", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted}
	deny := NewRegistry(RegistryOptions{Authorizer: AuthorizerFunc(func(context.Context, reliability.AuthContext, workflow.Scope, Descriptor) error {
		return errors.New("denied")
	})})
	if err := RegisterTransform(deny); err != nil {
		t.Fatal(err)
	}
	request := workflow.CapabilityCallRequest{Scope: scope, CapabilityID: TransformCapabilityID, Arguments: json.RawMessage(`{"op":"project","input":"data","fields":["id"]}`), Inputs: map[string][]byte{"data": []byte(`[{"id":1}]`)}}
	if _, err := deny.Execute(context.Background(), nil, request); workflow.CodeOf(err) != workflow.ErrCodeCapabilityDenied {
		t.Fatalf("authorization bypass: %v", err)
	}
	allow := NewRegistry(RegistryOptions{})
	if err := RegisterTransform(allow); err != nil {
		t.Fatal(err)
	}
	request.Arguments = json.RawMessage(`{"op":"project","input":"data","fields":["id"],"unknown":true}`)
	if _, err := allow.Execute(context.Background(), nil, request); workflow.CodeOf(err) != workflow.ErrCodeInvalidArguments {
		t.Fatalf("schema bypass: %v", err)
	}
	request.Arguments = json.RawMessage(`{"op":"project","input":"data","fields":["id"]}`)
	result, err := allow.Execute(context.Background(), nil, request)
	if err != nil || result.Receipt.Status != workflow.ReceiptSucceeded || result.Receipt.OutputHash == "" {
		t.Fatalf("execution failed: %#v %v", result, err)
	}
	request.Arguments = json.RawMessage(`{"op":"filter","input":"data","field":"id","equals":1}`)
	filtered, err := allow.Execute(context.Background(), nil, request)
	if err != nil || !strings.Contains(string(filtered.Payload), `"id":1`) {
		t.Fatalf("registered filter failed: %s %v", filtered.Payload, err)
	}
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := allow.Execute(expired, nil, request); workflow.CodeOf(err) != workflow.ErrCodeDeadlineExceeded {
		t.Fatalf("deadline ignored: %v", err)
	}
}

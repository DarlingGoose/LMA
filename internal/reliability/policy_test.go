package reliability

import (
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

func TestDefaultPolicyIsOff(t *testing.T) {
	p := DefaultPolicy()
	if p.Mode != ModeOff {
		t.Fatalf("expected default mode %q, got %q", ModeOff, p.Mode)
	}
	if p.Version != PolicyVersion {
		t.Fatalf("expected version %q, got %q", PolicyVersion, p.Version)
	}
	if p.AllowModelVerification {
		t.Fatalf("expected AllowModelVerification=false in default off policy")
	}
	if p.Budget.MaxModelCalls != 0 {
		t.Fatalf("expected MaxModelCalls=0 in default off policy, got %d", p.Budget.MaxModelCalls)
	}
}

func TestPresets(t *testing.T) {
	tests := []struct {
		mode                    Mode
		wantModelVerification   bool
		wantIndependentVerifier bool
		wantMaxModelCalls       int
		wantOnFailure           FailureAction
		wantOnUnverifiable      FailureAction
	}{
		{
			mode:                    ModeOff,
			wantModelVerification:   false,
			wantIndependentVerifier: false,
			wantMaxModelCalls:       0,
			wantOnFailure:           FailureActionAccept,
			wantOnUnverifiable:      FailureActionAccept,
		},
		{
			mode:                    ModeFast,
			wantModelVerification:   false,
			wantIndependentVerifier: false,
			wantMaxModelCalls:       0,
			wantOnFailure:           FailureActionWarn,
			wantOnUnverifiable:      FailureActionWarn,
		},
		{
			mode:                    ModeBalanced,
			wantModelVerification:   true,
			wantIndependentVerifier: false,
			wantMaxModelCalls:       2,
			wantOnFailure:           FailureActionRepair,
			wantOnUnverifiable:      FailureActionWarn,
		},
		{
			mode:                    ModeStrict,
			wantModelVerification:   true,
			wantIndependentVerifier: true,
			wantMaxModelCalls:       4,
			wantOnFailure:           FailureActionReject,
			wantOnUnverifiable:      FailureActionAbstain,
		},
	}

	for _, tc := range tests {
		t.Run(string(tc.mode), func(t *testing.T) {
			p, err := PresetPolicy(tc.mode)
			if err != nil {
				t.Fatalf("PresetPolicy(%q) unexpected error: %v", tc.mode, err)
			}
			if err := p.Validate(); err != nil {
				t.Fatalf("PresetPolicy(%q).Validate() unexpected error: %v", tc.mode, err)
			}
			if p.AllowModelVerification != tc.wantModelVerification {
				t.Errorf("AllowModelVerification = %v, want %v", p.AllowModelVerification, tc.wantModelVerification)
			}
			if p.RequireIndependentVerifier != tc.wantIndependentVerifier {
				t.Errorf("RequireIndependentVerifier = %v, want %v", p.RequireIndependentVerifier, tc.wantIndependentVerifier)
			}
			if p.Budget.MaxModelCalls != tc.wantMaxModelCalls {
				t.Errorf("MaxModelCalls = %d, want %d", p.Budget.MaxModelCalls, tc.wantMaxModelCalls)
			}
			if p.OnFailure != tc.wantOnFailure {
				t.Errorf("OnFailure = %q, want %q", p.OnFailure, tc.wantOnFailure)
			}
			if p.OnUnverifiable != tc.wantOnUnverifiable {
				t.Errorf("OnUnverifiable = %q, want %q", p.OnUnverifiable, tc.wantOnUnverifiable)
			}
			if p.AllowCrossDeviceTransfer {
				t.Errorf("AllowCrossDeviceTransfer should default to false in preset %q", tc.mode)
			}
		})
	}
}

func TestResolvePolicyPrecedenceAndExplicitZeroFalse(t *testing.T) {
	tests := []struct {
		name   string
		layers PolicyLayers
		check  func(t *testing.T, p Policy)
	}{
		{
			name:   "empty layers resolve to default off",
			layers: PolicyLayers{},
			check: func(t *testing.T, p Policy) {
				if p.Mode != ModeOff {
					t.Fatalf("mode = %q, want off", p.Mode)
				}
			},
		},
		{
			name: "precedence defaults -> user -> project -> conversation -> request",
			layers: PolicyLayers{
				Defaults: &PolicyOverride{
					Mode:    ptr(ModeFast),
					Profile: ptr(ProfileGeneral),
					Budget:  &BudgetOverride{MaxEvidenceBytes: ptr(1000)},
				},
				User: &PolicyOverride{
					Mode:    ptr(ModeBalanced),
					Profile: ptr(ProfileFactual),
					Budget:  &BudgetOverride{MaxTokens: ptr(3000)},
				},
				Project: &PolicyOverride{
					OnFailure:          ptr(FailureActionReject),
					RequiredValidators: ptr([]string{"schema", "citation"}),
				},
				Conversation: &PolicyOverride{
					Profile: ptr(ProfileSummary),
					Budget:  &BudgetOverride{MaxRepairs: ptr(0)}, // explicit zero
				},
				Request: &PolicyOverride{
					AllowModelVerification: ptr(false), // explicit false
					Delivery:               ptr(DeliveryStreamThenVerify),
				},
			},
			check: func(t *testing.T, p Policy) {
				if p.Mode != ModeBalanced {
					t.Errorf("mode = %q, want balanced", p.Mode)
				}
				if p.Profile != ProfileSummary {
					t.Errorf("profile = %q, want summary", p.Profile)
				}
				if p.OnFailure != FailureActionReject {
					t.Errorf("on_failure = %q, want reject", p.OnFailure)
				}
				if p.Delivery != DeliveryStreamThenVerify {
					t.Errorf("delivery = %q, want stream_then_verify", p.Delivery)
				}
				if p.AllowModelVerification {
					t.Errorf("expected explicit false AllowModelVerification to override balanced preset")
				}
				if p.Budget.MaxRepairs != 0 {
					t.Errorf("expected explicit zero MaxRepairs, got %d", p.Budget.MaxRepairs)
				}
				if p.Budget.MaxTokens != 3000 {
					t.Errorf("expected User MaxTokens=3000 to persist, got %d", p.Budget.MaxTokens)
				}
				if len(p.RequiredValidators) != 2 || p.RequiredValidators[0] != "schema" || p.RequiredValidators[1] != "citation" {
					t.Errorf("unexpected required validators: %v", p.RequiredValidators)
				}
			},
		},
		{
			name: "explicit empty validator list clears inherited validators when not server mandatory",
			layers: PolicyLayers{
				User: &PolicyOverride{
					Mode:               ptr(ModeFast),
					RequiredValidators: ptr([]string{"citation"}),
				},
				Request: &PolicyOverride{
					RequiredValidators: ptr([]string{}),
				},
			},
			check: func(t *testing.T, p Policy) {
				if len(p.RequiredValidators) != 0 {
					t.Errorf("expected empty required validators, got %v", p.RequiredValidators)
				}
			},
		},
		{
			name: "server ceilings clamp mode, privacy, and budgets",
			layers: PolicyLayers{
				Request: &PolicyOverride{
					Mode:                     ptr(ModeStrict),
					AllowModelVerification:   ptr(true),
					AllowCrossDeviceTransfer: ptr(true),
					Budget: &BudgetOverride{
						MaxModelCalls:    ptr(10),
						MaxRepairs:       ptr(5),
						MaxTokens:        ptr(20000),
						MaxEvidenceBytes: ptr(2 * 1024 * 1024),
						MaxDuration:      ptr(60 * time.Second),
						MaxConcurrency:   ptr(8),
					},
				},
				Server: &ServerConstraints{
					MaxMode:                  ptr(ModeFast),
					AllowCrossDeviceTransfer: ptr(false),
					MaxBudget: &BudgetOverride{
						MaxEvidenceBytes: ptr(128 * 1024),
						MaxDuration:      ptr(5 * time.Second),
						MaxConcurrency:   ptr(2),
					},
				},
			},
			check: func(t *testing.T, p Policy) {
				if p.Mode != ModeFast {
					t.Errorf("mode = %q, want fast", p.Mode)
				}
				if p.AllowModelVerification {
					t.Errorf("expected AllowModelVerification=false when clamped to fast")
				}
				if p.RequireIndependentVerifier {
					t.Errorf("expected RequireIndependentVerifier=false when clamped to fast")
				}
				if p.AllowCrossDeviceTransfer {
					t.Errorf("expected AllowCrossDeviceTransfer=false under server restriction")
				}
				if p.Budget.MaxModelCalls != 0 || p.Budget.MaxRepairs != 0 || p.Budget.MaxTokens != 0 {
					t.Errorf("expected zero model budgets under fast clamp, got %+v", p.Budget)
				}
				if p.Budget.MaxEvidenceBytes != 128*1024 {
					t.Errorf("MaxEvidenceBytes = %d, want %d", p.Budget.MaxEvidenceBytes, 128*1024)
				}
				if p.Budget.MaxDuration != 5*time.Second {
					t.Errorf("MaxDuration = %s, want 5s", p.Budget.MaxDuration)
				}
				if p.Budget.MaxConcurrency != 2 {
					t.Errorf("MaxConcurrency = %d, want 2", p.Budget.MaxConcurrency)
				}
			},
		},
		{
			name: "server mandatory validators cannot be removed by request override",
			layers: PolicyLayers{
				Request: &PolicyOverride{
					Mode:               ptr(ModeFast),
					RequiredValidators: ptr([]string{}),
					OptionalValidators: ptr([]string{"citation", "style"}),
				},
				Server: &ServerConstraints{
					MandatoryValidators: []string{"citation"},
				},
			},
			check: func(t *testing.T, p Policy) {
				if len(p.RequiredValidators) != 1 || p.RequiredValidators[0] != "citation" {
					t.Errorf("expected mandatory validator citation in required, got %v", p.RequiredValidators)
				}
				if len(p.OptionalValidators) != 1 || p.OptionalValidators[0] != "style" {
					t.Errorf("expected citation removed from optional, got %v", p.OptionalValidators)
				}
			},
		},
		{
			name: "server AllowModelVerification=false overrides balanced mode",
			layers: PolicyLayers{
				User: &PolicyOverride{
					Mode: ptr(ModeBalanced),
				},
				Server: &ServerConstraints{
					AllowModelVerification: ptr(false),
				},
			},
			check: func(t *testing.T, p Policy) {
				if p.AllowModelVerification {
					t.Errorf("expected AllowModelVerification=false")
				}
				if p.RequireIndependentVerifier {
					t.Errorf("expected RequireIndependentVerifier=false")
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ResolvePolicy(tc.layers)
			if err != nil {
				t.Fatalf("ResolvePolicy unexpected error: %v", err)
			}
			tc.check(t, p)
		})
	}
}

func TestResolvePolicyInvalidSettingsFailClosed(t *testing.T) {
	tests := []struct {
		name     string
		layers   PolicyLayers
		wantCode ErrorCode
	}{
		{
			name: "unknown mode",
			layers: PolicyLayers{
				Request: &PolicyOverride{Mode: ptr(Mode("turbo"))},
			},
			wantCode: ErrCodeInvalidConfig,
		},
		{
			name: "unknown profile",
			layers: PolicyLayers{
				User: &PolicyOverride{Profile: ptr(Profile("poetry"))},
			},
			wantCode: ErrCodeInvalidConfig,
		},
		{
			name: "unknown delivery",
			layers: PolicyLayers{
				Project: &PolicyOverride{Delivery: ptr(Delivery("magic"))},
			},
			wantCode: ErrCodeInvalidConfig,
		},
		{
			name: "unknown failure action",
			layers: PolicyLayers{
				Conversation: &PolicyOverride{OnFailure: ptr(FailureAction("explode"))},
			},
			wantCode: ErrCodeInvalidConfig,
		},
		{
			name: "negative budget tokens",
			layers: PolicyLayers{
				Request: &PolicyOverride{Budget: &BudgetOverride{MaxTokens: ptr(-1)}},
			},
			wantCode: ErrCodeInvalidConfig,
		},
		{
			name: "negative budget duration",
			layers: PolicyLayers{
				Request: &PolicyOverride{Budget: &BudgetOverride{MaxDuration: ptr(-1 * time.Second)}},
			},
			wantCode: ErrCodeInvalidConfig,
		},
		{
			name: "empty validator name",
			layers: PolicyLayers{
				Request: &PolicyOverride{RequiredValidators: ptr([]string{"  "})},
			},
			wantCode: ErrCodeInvalidConfig,
		},
		{
			name: "disallowed validator under server allowlist",
			layers: PolicyLayers{
				Request: &PolicyOverride{
					Mode:               ptr(ModeFast),
					RequiredValidators: ptr([]string{"custom_unapproved"}),
				},
				Server: &ServerConstraints{
					AllowedValidators: []string{"schema", "citation"},
				},
			},
			wantCode: ErrCodeUnknownValidator,
		},
		{
			name: "invalid server max_mode",
			layers: PolicyLayers{
				Server: &ServerConstraints{MaxMode: ptr(Mode("invalid"))},
			},
			wantCode: ErrCodeInvalidConfig,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ResolvePolicy(tc.layers)
			if err == nil {
				t.Fatalf("expected error with code %q, got nil", tc.wantCode)
			}
			if got := CodeOf(err); got != tc.wantCode {
				t.Fatalf("CodeOf(err) = %q, want %q (err=%v)", got, tc.wantCode, err)
			}
		})
	}
}

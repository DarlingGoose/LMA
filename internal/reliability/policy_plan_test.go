package reliability

import (
	"context"
	"reflect"
	"testing"
)

func TestResolvedValidatorPlans(t *testing.T) {
	for _, tc := range []struct {
		name      string
		layers    PolicyLayers
		want      []string
		wantError bool
	}{
		{
			name:   "off",
			layers: PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeOff), Profile: ptr(ProfileGeneral)}},
			want:   nil,
		},
		{
			name:   "off with schema still schedules nothing",
			layers: PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeOff)}, SchemaProvided: true},
			want:   nil,
		},
		{
			name:   "fast",
			layers: PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeFast), Profile: ptr(ProfileFactual)}},
			want:   []string{ValidatorNameCitation, ValidatorNameToolReceipts},
		},
		{
			name:   "fast schema",
			layers: PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeFast), Profile: ptr(ProfileFactual)}, SchemaProvided: true},
			want:   []string{ValidatorNameSchema, ValidatorNameCitation, ValidatorNameToolReceipts},
		},
		{
			name:   "balanced",
			layers: PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeBalanced), Profile: ptr(ProfileFactual)}},
			want:   []string{ValidatorNameCitation, ValidatorNameToolReceipts, ValidatorNameSemantic},
		},
		{
			name:   "strict",
			layers: PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeStrict), Profile: ptr(ProfileGeneral)}},
			want:   []string{ValidatorNameCitation, ValidatorNameToolReceipts, ValidatorNameSemantic},
		},
		{
			name:   "strict nonfactual creative skips semantic",
			layers: PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeStrict), Profile: ptr(ProfileCreative)}},
			want:   []string{ValidatorNameCitation, ValidatorNameToolReceipts},
		},
		{
			name:   "balanced nonfactual code skips semantic",
			layers: PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeBalanced), Profile: ptr(ProfileCode)}},
			want:   []string{ValidatorNameCitation, ValidatorNameToolReceipts},
		},
		{
			name:   "explicit empty on balanced",
			layers: PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeBalanced), Profile: ptr(ProfileFactual), RequiredValidators: &[]string{}}},
			want:   nil,
		},
		{
			name:   "strict cannot remove semantic",
			layers: PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeStrict), Profile: ptr(ProfileFactual), RequiredValidators: &[]string{}}},
			want:   []string{ValidatorNameSemantic},
		},
		{
			name:   "schema overrides explicit empty",
			layers: PolicyLayers{Request: &PolicyOverride{Mode: ptr(ModeFast), Profile: ptr(ProfileGeneral), RequiredValidators: &[]string{}}, SchemaProvided: true},
			want:   []string{ValidatorNameSchema},
		},
		{
			name: "inherited user balanced plus request schema",
			layers: PolicyLayers{
				User:           &PolicyOverride{Mode: ptr(ModeBalanced)},
				SchemaProvided: true,
			},
			want: []string{ValidatorNameSchema, ValidatorNameCitation, ValidatorNameToolReceipts, ValidatorNameSemantic},
		},
		{
			name: "inherited user balanced plus project creative profile omits semantic",
			layers: PolicyLayers{
				User:    &PolicyOverride{Mode: ptr(ModeBalanced)},
				Project: &PolicyOverride{Profile: ptr(ProfileCreative)},
			},
			want: []string{ValidatorNameCitation, ValidatorNameToolReceipts},
		},
		{
			name: "inherited user strict cannot be emptied by conversation override",
			layers: PolicyLayers{
				User:         &PolicyOverride{Mode: ptr(ModeStrict), Profile: ptr(ProfileFactual)},
				Conversation: &PolicyOverride{RequiredValidators: &[]string{}},
			},
			want: []string{ValidatorNameSemantic},
		},
		{
			name: "inherited user explicit override preserved on same mode",
			layers: PolicyLayers{
				User:    &PolicyOverride{Mode: ptr(ModeBalanced), RequiredValidators: ptr([]string{ValidatorNameCitation})},
				Request: &PolicyOverride{Profile: ptr(ProfileSummary)},
			},
			want: []string{ValidatorNameCitation},
		},
		{
			name: "mode switch resets explicit validator list to new mode defaults",
			layers: PolicyLayers{
				User:    &PolicyOverride{Mode: ptr(ModeBalanced), RequiredValidators: ptr([]string{ValidatorNameCitation})},
				Request: &PolicyOverride{Mode: ptr(ModeStrict), Profile: ptr(ProfileFactual)},
			},
			want: []string{ValidatorNameCitation, ValidatorNameToolReceipts, ValidatorNameSemantic},
		},
		{
			name: "server disables verifier conflicts with strict factual",
			layers: PolicyLayers{
				Request: &PolicyOverride{Mode: ptr(ModeStrict), Profile: ptr(ProfileFactual)},
				Server:  &ServerConstraints{AllowModelVerification: ptr(false)},
			},
			wantError: true,
		},
		{
			name: "server disables verifier conflicts with balanced factual",
			layers: PolicyLayers{
				User:   &PolicyOverride{Mode: ptr(ModeBalanced), Profile: ptr(ProfileFactual)},
				Server: &ServerConstraints{AllowModelVerification: ptr(false)},
			},
			wantError: true,
		},
		{
			name: "server disables verifier allows balanced creative nonfactual",
			layers: PolicyLayers{
				User:   &PolicyOverride{Mode: ptr(ModeBalanced), Profile: ptr(ProfileCreative)},
				Server: &ServerConstraints{AllowModelVerification: ptr(false)},
			},
			want: []string{ValidatorNameCitation, ValidatorNameToolReceipts},
		},
		{
			name: "server max mode fast clamps balanced and omits semantic",
			layers: PolicyLayers{
				User:   &PolicyOverride{Mode: ptr(ModeBalanced), Profile: ptr(ProfileFactual)},
				Server: &ServerConstraints{MaxMode: ptr(ModeFast)},
			},
			want: []string{ValidatorNameCitation, ValidatorNameToolReceipts},
		},
		{
			name: "server mandatory validators preserved over explicit empty",
			layers: PolicyLayers{
				Request: &PolicyOverride{Mode: ptr(ModeFast), RequiredValidators: &[]string{}},
				Server:  &ServerConstraints{MandatoryValidators: []string{ValidatorNameCitation}},
			},
			want: []string{ValidatorNameCitation},
		},
		{
			name: "server allowed validators rejects disallowed default validator",
			layers: PolicyLayers{
				Request: &PolicyOverride{Mode: ptr(ModeFast)},
				Server:  &ServerConstraints{AllowedValidators: []string{ValidatorNameCitation}},
			},
			wantError: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pol, err := ResolvePolicy(tc.layers)
			if (err != nil) != tc.wantError {
				t.Fatalf("error = %v, wantError = %v", err, tc.wantError)
			}
			if err == nil && !reflect.DeepEqual(pol.RequiredValidators, tc.want) {
				t.Fatalf("required = %v, want %v", pol.RequiredValidators, tc.want)
			}
		})
	}
}

func TestNonFactualProfileRecordsUncheckedScope(t *testing.T) {
	reg := NewRegistry()
	if err := reg.RegisterBuiltinDeterministicValidators(SchemaOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(NewSemanticValidator(NewLLMCriticVerifier(CriticOptions{}), DeterministicClaimExtractor{}, nil)); err != nil {
		t.Fatal(err)
	}
	eng, err := NewEngine(reg, nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		mode    Mode
		profile Profile
	}{
		{ModeBalanced, ProfileCreative},
		{ModeBalanced, ProfileCode},
		{ModeStrict, ProfileCreative},
		{ModeStrict, ProfileCode},
	} {
		t.Run(string(tc.mode)+"_"+string(tc.profile), func(t *testing.T) {
			pol, err := ResolvePolicy(PolicyLayers{
				Request: &PolicyOverride{Mode: ptr(tc.mode), Profile: ptr(tc.profile)},
			})
			if err != nil {
				t.Fatalf("ResolvePolicy: %v", err)
			}
			rep, err := eng.Evaluate(context.Background(), pol, Input{
				TurnID:   "t-nonfactual",
				Prompt:   "Write a poem",
				Response: "Roses are red.",
			})
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if containsString(rep.PlannedChecks, ValidatorNameSemantic) {
				t.Fatalf("semantic should not be planned for %s: %v", tc.profile, rep.PlannedChecks)
			}
			wantScope := "semantic_not_applicable_profile:" + string(tc.profile)
			if !containsString(rep.UncheckedScope, wantScope) {
				t.Fatalf("UncheckedScope = %v, want %q", rep.UncheckedScope, wantScope)
			}
		})
	}
}

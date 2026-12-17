package tunnel

import (
	"encoding/json"
	"testing"
)

func TestSensitiveExecutionCapability(t *testing.T) {
	tests := []struct {
		name string
		cap  *MCPCapability
		want bool
	}{
		{
			name: "missing MCP capability",
		},
		{
			name: "legacy connector",
			cap:  &MCPCapability{},
		},
		{
			name: "supported version",
			cap: &MCPCapability{
				SensitiveExecutionVersion: 1,
			},
			want: true,
		},
		{
			name: "unknown future version",
			cap: &MCPCapability{
				SensitiveExecutionVersion: 2,
			},
		},
		{
			name: "invalid negative version",
			cap: &MCPCapability{
				SensitiveExecutionVersion: -1,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cap.SupportsSensitiveExecution(); got != tt.want {
				t.Fatalf(
					"SupportsSensitiveExecution() = %v, want %v",
					got,
					tt.want,
				)
			}
		})
	}
}

func TestSensitiveExecutionCapabilityJSON(t *testing.T) {
	var legacy Capabilities

	if err := json.Unmarshal(
		[]byte(`{"mcp":{"servers":[]}}`),
		&legacy,
	); err != nil {
		t.Fatal(err)
	}

	if legacy.MCP.SupportsSensitiveExecution() {
		t.Fatal("legacy connector accepted")
	}

	original := Capabilities{
		MCP: &MCPCapability{
			SensitiveExecutionVersion: SensitiveExecutionVersion,
		},
	}

	encoded, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}

	var decoded Capabilities

	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}

	if !decoded.MCP.SupportsSensitiveExecution() {
		t.Fatal("capability lost during serialization")
	}
}

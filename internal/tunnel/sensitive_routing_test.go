package tunnel

import "testing"

func TestValidateSensitiveRoute(t *testing.T) {
	tests := []struct {
		name       string
		capability int
		required   int
		streamType byte
		method     string
		wantErr    bool
	}{
		{
			name:       "ordinary legacy call",
			streamType: StreamMCPCall,
			method:     "tools/call",
		},
		{
			name:       "supported sensitive call",
			capability: SensitiveExecutionVersion,
			required:   SensitiveExecutionVersion,
			streamType: StreamMCPCall,
			method:     "tools/call",
		},
		{
			name:       "legacy connector",
			required:   SensitiveExecutionVersion,
			streamType: StreamMCPCall,
			method:     "tools/call",
			wantErr:    true,
		},
		{
			name:       "unknown connector version",
			capability: 99,
			required:   SensitiveExecutionVersion,
			streamType: StreamMCPCall,
			method:     "tools/call",
			wantErr:    true,
		},
		{
			name:       "unknown required version",
			capability: SensitiveExecutionVersion,
			required:   99,
			streamType: StreamMCPCall,
			method:     "tools/call",
			wantErr:    true,
		},
		{
			name:       "incorrect stream type",
			capability: SensitiveExecutionVersion,
			required:   SensitiveExecutionVersion,
			streamType: StreamModel,
			method:     "tools/call",
			wantErr:    true,
		},
		{
			name:       "incorrect method",
			capability: SensitiveExecutionVersion,
			required:   SensitiveExecutionVersion,
			streamType: StreamMCPCall,
			method:     "prompts/get",
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := ConnectorRecord{
				Capabilities: Capabilities{
					MCP: &MCPCapability{
						SensitiveExecutionVersion: tt.capability,
					},
				},
			}

			req := RouteRequest{
				StreamType: tt.streamType,
				Envelope: StreamEnvelope{
					Method:                            tt.method,
					RequiredSensitiveExecutionVersion: tt.required,
				},
			}

			err := validateSensitiveRoute(rec, req)

			if (err != nil) != tt.wantErr {
				t.Fatalf(
					"validateSensitiveRoute() = %v, wantErr %v",
					err,
					tt.wantErr,
				)
			}
		})
	}
}

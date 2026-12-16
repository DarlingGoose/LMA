package plugins

import (
	"testing"

	"github.com/DarlingGoose/lma/internal/mcp"
)

func TestMCPPluginOutputLimits(t *testing.T) {
	tests := []struct {
		name    string
		limit   int
		want    int
		wantErr bool
	}{
		{
			name: "default",
			want: mcp.DefaultMaxOutputBytes,
		},
		{
			name:  "custom",
			limit: 768 << 10,
			want:  768 << 10,
		},
		{
			name:  "maximum",
			limit: mcp.HardMaxOutputBytes,
			want:  mcp.HardMaxOutputBytes,
		},
		{
			name:    "above maximum",
			limit:   mcp.HardMaxOutputBytes + 1,
			wantErr: true,
		},
		{
			name:    "negative",
			limit:   -1,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := Plugin{
				ID:             "test-mcp",
				Name:           "Test MCP",
				Kind:           "mcp",
				Enabled:        true,
				Transport:      "streamable_http",
				URL:            "http://localhost:8080/mcp",
				MaxOutputBytes: tt.limit,
			}

			err := p.Validate()

			if tt.wantErr {
				if err == nil {
					t.Fatal("expected validation error")
				}
				return
			}

			if err != nil {
				t.Fatal(err)
			}

			cfg := p.ToMCPServerConfig()

			if cfg.MaxOutputBytes != tt.limit {
				t.Fatalf(
					"configured limit = %d, want %d",
					cfg.MaxOutputBytes,
					tt.limit,
				)
			}

			if got := cfg.EffectiveMaxOutputBytes(); got != tt.want {
				t.Fatalf(
					"effective limit = %d, want %d",
					got,
					tt.want,
				)
			}
		})
	}
}

package plugins

import (
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/mcp"
)

func TestRemoteMCPPluginRequiresAllowRemoteHTTP(t *testing.T) {
	const remoteManifest = `version: 1
id: remote_library
name: Remote Library
kind: mcp
enabled: true
transport: streamable_http
url: https://mcp.example.com/mcp
`

	if _, err := ParseYAML(remoteManifest); err == nil || !strings.Contains(err.Error(), "allow_remote_http") {
		t.Fatalf("remote mcp plugin without opt-in should be rejected, got %v", err)
	}

	p, err := ParseYAML(remoteManifest + "allow_remote_http: true\n")
	if err != nil {
		t.Fatalf("remote mcp plugin with opt-in should parse: %v", err)
	}
	server := p.ToMCPServerConfig()
	if !server.AllowRemoteHTTP {
		t.Fatal("allow_remote_http was not propagated to the mcp server config")
	}
	if err := (&mcp.Config{Servers: []mcp.ServerConfig{server}}).Validate(); err != nil {
		t.Fatalf("plugin-derived mcp server should validate: %v", err)
	}

	loopback := strings.Replace(remoteManifest, "https://mcp.example.com/mcp", "http://127.0.0.1:8787/mcp", 1)
	if _, err := ParseYAML(loopback); err != nil {
		t.Fatalf("loopback mcp plugin should not require opt-in: %v", err)
	}
}

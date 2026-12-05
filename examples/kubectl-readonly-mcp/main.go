// Command kubectl-readonly-mcp is an example read-only MCP plugin built with
// github.com/DarlingGoose/lma/pkg/mcpplugin. It exposes strictly read-only
// `kubectl get` checks for inspecting a home Kubernetes cluster without ever
// allowing mutations, exec, or secret reads.
//
// Build:
//
//	go build -o ~/.local/bin/kubectl-readonly-mcp ./examples/kubectl-readonly-mcp
//
// Then add it to ~/.config/lma/mcp.yaml and run `lma connect`.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/pkg/mcpplugin"
)

// Explicit allowlist of safe, read-only resource types (never includes secrets).
var allowedResources = map[string]bool{
	"pods":         true,
	"nodes":        true,
	"deployments":  true,
	"services":     true,
	"ingresses":    true,
	"httproutes":   true,
	"pvc":          true,
	"certificates": true,
	"events":       true,
}

var safeKubeName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,127}$`)

func runKubectl(ctx context.Context, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "kubectl", args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	text := strings.TrimSpace(out.String())
	if len(text) > 16000 {
		text = text[:16000] + "\n...(truncated)"
	}
	if err != nil {
		if text != "" {
			return "", fmt.Errorf("kubectl failed: %s", text)
		}
		return "", err
	}
	return text, nil
}

func main() {
	srv := mcpplugin.New("kubectl-readonly", "0.1.0")

	type getArgs struct {
		Resource  string `json:"resource"`
		Namespace string `json:"namespace,omitempty"`
		Name      string `json:"name,omitempty"`
	}

	_ = mcpplugin.AddTypedTool(srv, mcpplugin.Tool{
		Name:        "kubectl_get",
		Description: "Run a strictly read-only `kubectl get` for pods, nodes, deployments, services, ingresses, httproutes, pvc, certificates, or events (never secrets or mutations).",
		ReadOnly:    true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"resource": map[string]any{
					"type":        "string",
					"description": "Resource type: pods, nodes, deployments, services, ingresses, httproutes, pvc, certificates, or events.",
				},
				"namespace": map[string]any{
					"type":        "string",
					"description": "Optional Kubernetes namespace (omit for all namespaces).",
				},
				"name": map[string]any{
					"type":        "string",
					"description": "Optional specific resource name.",
				},
			},
			"required": []string{"resource"},
		},
	}, func(ctx context.Context, args getArgs) (string, error) {
		res := strings.ToLower(strings.TrimSpace(args.Resource))
		if !allowedResources[res] {
			return "", fmt.Errorf("resource %q is not in the read-only allowlist", args.Resource)
		}
		cmdArgs := []string{"get", res}
		if name := strings.TrimSpace(args.Name); name != "" {
			if !safeKubeName.MatchString(name) {
				return "", errors.New("invalid resource name")
			}
			cmdArgs = append(cmdArgs, name)
		}
		if res != "nodes" {
			if ns := strings.TrimSpace(args.Namespace); ns != "" {
				if !safeKubeName.MatchString(ns) {
					return "", errors.New("invalid namespace name")
				}
				cmdArgs = append(cmdArgs, "-n", ns)
			} else {
				cmdArgs = append(cmdArgs, "-A")
			}
		}
		return runKubectl(ctx, cmdArgs...)
	})

	type healthArgs struct{}
	_ = mcpplugin.AddTypedTool(srv, mcpplugin.Tool{
		Name:        "cluster_health",
		Description: "Quick read-only summary of cluster node status and any non-running pods.",
		ReadOnly:    true,
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	}, func(ctx context.Context, _ healthArgs) (string, error) {
		nodes, err := runKubectl(ctx, "get", "nodes", "-o", "wide")
		if err != nil {
			return "", err
		}
		unhealthy, _ := runKubectl(ctx, "get", "pods", "-A", "--field-selector=status.phase!=Running,status.phase!=Succeeded")
		if unhealthy == "" {
			unhealthy = "All pods are Running or Succeeded."
		}
		return "## Nodes\n" + nodes + "\n\n## Non-Running Pods\n" + unhealthy, nil
	})

	if err := srv.ServeStdio(context.Background()); err != nil {
		log.Fatal(err)
	}
}

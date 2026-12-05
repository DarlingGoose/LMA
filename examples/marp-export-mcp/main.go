// Command marp-export-mcp is an example local MCP plugin built with
// github.com/DarlingGoose/lma/pkg/mcpplugin that exports Marp Markdown slide
// decks saved in an allowlisted directory to PDF, PPTX, or HTML using `marp`.
//
// Prerequisites:
//   npm install -g @marp-team/marp-cli
//
// Build:
//   go build -o ~/.local/bin/marp-export-mcp ./examples/marp-export-mcp
//
// Configure in ~/.config/lma/mcp.yaml with LMA_MARP_ROOT pointing to your
// sandboxed files directory (e.g. /home/you/lma), then run `lma connect`.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/pkg/mcpplugin"
)

func resolveConfined(rootDir, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || filepath.IsAbs(rel) || strings.Contains(rel, "..") {
		return "", errors.New("path must be a relative path inside the configured slides directory")
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absRoot, filepath.Clean(rel))
	if target != absRoot && !strings.HasPrefix(target, absRoot+string(filepath.Separator)) {
		return "", errors.New("path escapes configured slides directory")
	}
	return target, nil
}

func main() {
	rootDir := strings.TrimSpace(os.Getenv("LMA_MARP_ROOT"))
	if rootDir == "" {
		home, _ := os.UserHomeDir()
		rootDir = filepath.Join(home, "lma")
	}

	srv := mcpplugin.New("marp-export", "0.1.0")

	type exportArgs struct {
		InputPath string `json:"input_path"`
		Format    string `json:"format"` // pdf | pptx | html
	}

	_ = mcpplugin.AddTypedTool(srv, mcpplugin.Tool{
		Name:        "export_slides",
		Description: "Export a Markdown presentation (.md) in your slides folder to PDF, PPTX, or standalone HTML using local marp-cli.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"input_path": map[string]any{
					"type":        "string",
					"description": "Relative path to the .md presentation file (e.g. quarterly-update.md).",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"pdf", "pptx", "html"},
					"description": "Output format: pdf, pptx, or html.",
				},
			},
			"required": []string{"input_path", "format"},
		},
	}, func(ctx context.Context, args exportArgs) (string, error) {
		format := strings.ToLower(strings.TrimSpace(args.Format))
		if format != "pdf" && format != "pptx" && format != "html" {
			return "", errors.New("format must be pdf, pptx, or html")
		}
		if !strings.HasSuffix(strings.ToLower(strings.TrimSpace(args.InputPath)), ".md") {
			return "", errors.New("input_path must end in .md")
		}
		inAbs, err := resolveConfined(rootDir, args.InputPath)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(inAbs); err != nil {
			return "", fmt.Errorf("input file not found: %s", args.InputPath)
		}
		outRel := strings.TrimSuffix(args.InputPath, filepath.Ext(args.InputPath)) + "." + format
		outAbs, err := resolveConfined(rootDir, outRel)
		if err != nil {
			return "", err
		}

		marpBin, err := exec.LookPath("marp")
		if err != nil {
			return "", errors.New("marp CLI is not installed on this machine (install with: npm i -g @marp-team/marp-cli)")
		}

		runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(runCtx, marpBin, "--no-stdin", "--"+format, "-o", outAbs, inAbs)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(out.String())
			if msg != "" {
				return "", fmt.Errorf("marp export failed: %s", msg)
			}
			return "", err
		}
		return fmt.Sprintf("Exported %s to %s (%s).", args.InputPath, outRel, format), nil
	})

	if err := srv.ServeStdio(context.Background()); err != nil {
		log.Fatal(err)
	}
}

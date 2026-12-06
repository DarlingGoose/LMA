package cmd

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/opencode"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/webmcp"
)

type hotReloadOpts struct {
	FilesPath     string // empty when --files=false explicitly
	OpenCodePath  string // empty when --opencode=false explicitly
	WebPath       string // empty when --web=false explicitly
	PluginsDir    string // empty when --plugins=false
	PluginRunner  *plugins.CommandRunner
	Logger        *slog.Logger
	PollInterval  time.Duration
	GraceClose    time.Duration
}

type configHotReloader struct {
	agent *connector.Agent
	opts  hotReloadOpts

	filesFP    string
	opencodeFP string
	webFP      string
	pluginsFP  string
}

func fileFingerprint(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	st, err := os.Stat(path)
	if err != nil {
		return "missing"
	}
	return fmt.Sprintf("ok:%d:%d", st.ModTime().UnixNano(), st.Size())
}

func dirYAMLFingerprint(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "missing"
	}
	var parts []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".yaml") && !strings.HasSuffix(lower, ".yml") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s:%d:%d", name, info.ModTime().UnixNano(), info.Size()))
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}

func newConfigHotReloader(agent *connector.Agent, opts hotReloadOpts) *configHotReloader {
	if opts.PollInterval <= 0 {
		opts.PollInterval = 2 * time.Second
	}
	if opts.GraceClose <= 0 {
		opts.GraceClose = 15 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &configHotReloader{
		agent:      agent,
		opts:       opts,
		filesFP:    fileFingerprint(opts.FilesPath),
		opencodeFP: fileFingerprint(opts.OpenCodePath),
		webFP:      fileFingerprint(opts.WebPath),
		pluginsFP:  dirYAMLFingerprint(opts.PluginsDir),
	}
}

func (r *configHotReloader) start(ctx context.Context) {
	ticker := time.NewTicker(r.opts.PollInterval)
	sighup := make(chan os.Signal, 1)
	signal.Notify(sighup, syscall.SIGHUP)

	go func() {
		defer ticker.Stop()
		defer signal.Stop(sighup)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.checkOnce(false)
			case <-sighup:
				r.opts.Logger.Info("received SIGHUP; reloading local connector configs")
				r.checkOnce(true)
			}
		}
	}()
}

func (r *configHotReloader) checkOnce(force bool) {
	// 1. files.yaml
	if r.opts.FilesPath != "" {
		fp := fileFingerprint(r.opts.FilesPath)
		if force || fp != r.filesFP {
			r.filesFP = fp
			r.reloadFiles(fp)
		}
	}

	// 2. opencode.yaml
	if r.opts.OpenCodePath != "" {
		fp := fileFingerprint(r.opts.OpenCodePath)
		if force || fp != r.opencodeFP {
			r.opencodeFP = fp
			r.reloadOpenCode(fp)
		}
	}

	// 3. web.yaml
	if r.opts.WebPath != "" {
		fp := fileFingerprint(r.opts.WebPath)
		if force || fp != r.webFP {
			r.webFP = fp
			r.reloadWeb(fp)
		}
	}

	// 4. plugins/*.yaml
	if r.opts.PluginsDir != "" && r.opts.PluginRunner != nil {
		fp := dirYAMLFingerprint(r.opts.PluginsDir)
		if force || fp != r.pluginsFP {
			r.pluginsFP = fp
			r.reloadPlugins()
		}
	}
}

func (r *configHotReloader) reloadFiles(fp string) {
	if fp == "missing" {
		if prev := r.agent.SetFileSandbox(nil); prev != nil {
			time.AfterFunc(r.opts.GraceClose, func() { _ = prev.Close() })
			r.opts.Logger.Info("files.yaml removed; disabled files service", "path", r.opts.FilesPath)
		}
		return
	}
	cfg, _, err := files.LoadEffectiveConfig(r.opts.FilesPath, files.FlagOverrides{}, os.Getenv)
	if err != nil {
		r.opts.Logger.Warn("hot-reload files.yaml failed; keeping previous config", "path", r.opts.FilesPath, "error", err)
		return
	}
	sb, err := files.NewSandbox(cfg, nil)
	if err != nil {
		r.opts.Logger.Warn("hot-reload files sandbox failed; keeping previous config", "path", r.opts.FilesPath, "error", err)
		return
	}
	if prev := r.agent.SetFileSandbox(sb); prev != nil {
		time.AfterFunc(r.opts.GraceClose, func() { _ = prev.Close() })
	}
	r.opts.Logger.Info("hot-reloaded files.yaml",
		"path", r.opts.FilesPath,
		"mounts", len(cfg.EffectiveDirs()),
		"execute_mode", cfg.ExecuteMode,
	)
}

func (r *configHotReloader) reloadOpenCode(fp string) {
	if fp == "missing" {
		if prev := r.agent.SetOpenCodeWorkspace(nil); prev != nil {
			time.AfterFunc(r.opts.GraceClose, func() { _ = prev.Close() })
			r.opts.Logger.Info("opencode.yaml removed; disabled opencode service", "path", r.opts.OpenCodePath)
		}
		return
	}
	cfg, err := opencode.LoadConfig(r.opts.OpenCodePath)
	if err != nil {
		r.opts.Logger.Warn("hot-reload opencode.yaml failed; keeping previous config", "path", r.opts.OpenCodePath, "error", err)
		return
	}
	mgr, err := opencode.NewWorkspaceManager(cfg)
	if err != nil {
		r.opts.Logger.Warn("hot-reload opencode workspace failed; keeping previous config", "path", r.opts.OpenCodePath, "error", err)
		return
	}
	if prev := r.agent.SetOpenCodeWorkspace(mgr); prev != nil {
		time.AfterFunc(r.opts.GraceClose, func() { _ = prev.Close() })
	}
	r.opts.Logger.Info("hot-reloaded opencode.yaml",
		"path", r.opts.OpenCodePath,
		"repos", strings.Join(mgr.RepoLabels(), ", "),
		"execute_mode", mgr.ExecuteMode(),
	)
}

func (r *configHotReloader) reloadWeb(fp string) {
	if fp == "missing" {
		r.agent.SetWebMCP(nil)
		r.opts.Logger.Info("web.yaml removed; disabled web MCP service", "path", r.opts.WebPath)
		return
	}
	cfg, err := webmcp.LoadConfig(r.opts.WebPath)
	if err != nil {
		r.opts.Logger.Warn("hot-reload web.yaml failed; keeping previous config", "path", r.opts.WebPath, "error", err)
		return
	}
	if !cfg.Enabled {
		r.agent.SetWebMCP(nil)
		r.opts.Logger.Info("hot-reloaded web.yaml (disabled)", "path", r.opts.WebPath)
		return
	}
	srv, err := webmcp.NewServer(cfg, nil, nil)
	if err != nil {
		r.opts.Logger.Warn("hot-reload web MCP server failed; keeping previous config", "path", r.opts.WebPath, "error", err)
		return
	}
	r.agent.SetWebMCP(srv)
	r.opts.Logger.Info("hot-reloaded web.yaml", "path", r.opts.WebPath, "mode", cfg.Mode)
}

func (r *configHotReloader) reloadPlugins() {
	res := plugins.LoadDir(r.opts.PluginsDir, r.opts.Logger)
	cmdPlugins := res.CommandPlugins()
	r.opts.PluginRunner.Reload(cmdPlugins)
	r.agent.TriggerHeartbeat()
	r.opts.Logger.Info("hot-reloaded local plugins",
		"dir", filepath.Clean(r.opts.PluginsDir),
		"command_plugins", len(cmdPlugins),
		"total_loaded", len(res.Plugins),
		"failed", len(res.Errors),
	)
}

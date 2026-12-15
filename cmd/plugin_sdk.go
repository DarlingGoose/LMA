package cmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/spf13/cobra"
)

func validateLocalSDKTarget(cmd *cobra.Command, target string) error {
	path, err := expandUserPath(target)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		pkg, err := plugins.LoadSDKPackage(path)
		if err != nil {
			return err
		}
		dir, err := resolvePluginsDirFlag(cmd)
		if err != nil {
			return err
		}
		preview, err := plugins.PreviewSDKInstall(dir, pkg)
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Valid package %s (%d dependencies, %d fixtures)\n", pkg.Root.Candidate.Plugin.ID, len(pkg.Dependencies), len(pkg.Fixtures))
		if preview.Lock.SHA256 != "" {
			printComponentInstallPreview(cmd.OutOrStdout(), preview)
		}
		return nil
	}
	p, err := plugins.LoadFile(path)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Valid v1 plugin %s (%d widgets, %d tools)\n", p.ID, len(p.Widgets), len(p.Tools))
	return nil
}

func installLocalSDKPackage(cmd *cobra.Command, pluginsDir, path string, autoYes bool) error {
	pkg, err := plugins.LoadSDKPackage(path)
	if err != nil {
		return err
	}
	preview, err := plugins.PreviewSDKInstall(pluginsDir, pkg)
	if err != nil {
		return err
	}
	root := pkg.Root.Candidate.Plugin
	fmt.Fprintf(cmd.OutOrStdout(), "\n=== Local Package Review ===\nPlugin: %s (%s)\nWidgets: %d · Tools: %d\nRequired capabilities: %s\n", root.DisplayName(), root.ID, len(root.Widgets), len(root.Tools), strings.Join(pkg.Spec.Requires, ", "))
	if preview.Lock.SHA256 != "" {
		printComponentInstallPreview(cmd.OutOrStdout(), preview)
	}
	if !autoYes {
		answer, err := promptLine(cmd.Context(), bufio.NewReader(cmd.InOrStdin()), cmd.OutOrStdout(), "Install this package and dependency plan? [y/N]: ")
		if err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(answer), "y") && !strings.EqualFold(strings.TrimSpace(answer), "yes") {
			fmt.Fprintln(cmd.OutOrStdout(), "Install canceled.")
			return nil
		}
	}
	skipDepCheck, _ := cmd.Flags().GetBool("skip-dep-check")
	if !skipDepCheck {
		for _, bundle := range append([]plugins.ComponentBundle{pkg.Root}, pkg.Dependencies...) {
			if missing := plugins.CheckDependencies(bundle.Candidate.Plugin); len(missing) > 0 {
				return plugins.FormatMissingDependenciesError(missing)
			}
		}
	}
	if _, err := plugins.SnapshotPluginInstall(pluginsDir, root.ID); err != nil {
		return fmt.Errorf("save previous plugin version: %w", err)
	}
	lock, err := plugins.InstallSDKPackage(pluginsDir, pkg)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Installed package %s with %d fixtures", root.ID, len(pkg.Fixtures))
	if lock.SHA256 != "" {
		fmt.Fprintf(cmd.OutOrStdout(), " (lock %s)", lock.SHA256)
	}
	fmt.Fprintln(cmd.OutOrStdout())
	return nil
}

func newPluginRollbackCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "rollback <plugin-id>", Short: "Restore the previous local package version", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := resolvePluginsDirFlag(cmd)
		if err != nil {
			return err
		}
		if err := plugins.RollbackPluginInstall(dir, args[0]); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Restored previous version of %s\n", args[0])
		return nil
	}}
	cmd.Flags().String("dir", "", "override plugins directory")
	return cmd
}

func newPluginTestCommand() *cobra.Command {
	return &cobra.Command{Use: "test <package-directory>", Short: "Validate package fixtures offline", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		path, err := expandUserPath(args[0])
		if err != nil {
			return err
		}
		pkg, err := plugins.LoadSDKPackage(path)
		if err != nil {
			return err
		}
		if len(pkg.Fixtures) == 0 {
			return fmt.Errorf("package %s has no fixtures", pkg.Root.Candidate.Plugin.ID)
		}
		for _, fixture := range pkg.Fixtures {
			fmt.Fprintf(cmd.OutOrStdout(), "PASS %s (%s, %d sources)\n", fixture.Name, fixture.WidgetID, len(fixture.Sources))
		}
		return nil
	}}
}

func newPluginPreviewCommand() *cobra.Command {
	return &cobra.Command{Use: "preview <package-directory>", Short: "Show a package's widgets and validated fixture data", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		path, err := expandUserPath(args[0])
		if err != nil {
			return err
		}
		pkg, err := plugins.LoadSDKPackage(path)
		if err != nil {
			return err
		}
		for _, widget := range pkg.Root.Candidate.Plugin.Widgets {
			fmt.Fprintf(cmd.OutOrStdout(), "%s (%s) root=%s sources=%d actions=%d\n", widget.ID, widget.Name, widget.Root.Type, len(widget.Sources), len(widget.Actions))
		}
		for _, fixture := range pkg.Fixtures {
			data, _ := json.MarshalIndent(fixture.Sources, "", "  ")
			fmt.Fprintf(cmd.OutOrStdout(), "Fixture %s for %s:\n%s\n", fixture.Name, fixture.WidgetID, data)
		}
		return nil
	}}
}

func newPluginDoctorCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "doctor", Short: "Diagnose installed manifests and component locks", RunE: func(cmd *cobra.Command, _ []string) error {
		dir, err := resolvePluginsDirFlag(cmd)
		if err != nil {
			return err
		}
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		loaded := plugins.LoadDir(dir, logger)
		for _, item := range loaded.Errors {
			fmt.Fprintf(cmd.OutOrStdout(), "FAIL %s: %v\n", filepath.Base(item.Path), item.Err)
		}
		locks, err := filepath.Glob(filepath.Join(dir, "component-locks", "*.json"))
		if err != nil {
			return err
		}
		failed := len(loaded.Errors)
		bundles, bundleErr := plugins.LoadComponentBundles(dir)
		if bundleErr != nil {
			failed++
			fmt.Fprintf(cmd.OutOrStdout(), "FAIL component packages: %v\n", bundleErr)
		}
		for _, bundle := range bundles {
			if _, err := plugins.ValidateWidgetPackageAssets(bundle.Candidate.Plugin, bundle.WidgetPackages); err != nil {
				failed++
				fmt.Fprintf(cmd.OutOrStdout(), "FAIL assets %s: %v\n", bundle.Candidate.Plugin.ID, err)
			}
		}
		for _, path := range locks {
			id := strings.TrimSuffix(filepath.Base(path), ".json")
			lock, err := plugins.ReadComponentLock(dir, id)
			if err != nil {
				failed++
				fmt.Fprintf(cmd.OutOrStdout(), "FAIL lock %s: %v\n", id, err)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "PASS lock %s (%d entries)\n", id, len(lock.Entries))
			}
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Checked %d plugins and %d locks; %d problems\n", loaded.Total, len(locks), failed)
		if failed > 0 {
			return fmt.Errorf("plugin diagnostics found %d problems", failed)
		}
		return nil
	}}
	cmd.Flags().String("dir", "", "override plugins directory")
	return cmd
}

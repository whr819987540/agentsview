package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"go.kenn.io/agentsview/internal/config"
	"go.kenn.io/agentsview/internal/update"
	"go.kenn.io/kit/consolewindow"
)

type UpdateConfig struct {
	Check bool
	Yes   bool
	Force bool
}

type updateDaemonStopResult struct {
	Persistent       bool
	Stopped          bool
	Host             string
	Port             int
	ExplicitPort     *int
	RequireAuth      bool
	RequireAuthKnown bool
	NoSync           bool
}

func runUpdate(ctx context.Context, cfg UpdateConfig, out io.Writer) {
	dataDir, err := config.ResolveDataDir()
	if err != nil {
		fatal("resolving data dir: %v", err)
	}

	rollingRepo := update.RollingRepo()
	if rollingRepo != "" {
		fmt.Fprintf(out, "Checking rolling builds from %s...\n", rollingRepo)
	}

	info, err := update.CheckForUpdate(ctx,
		version, forceUpdateCheck(cfg, rollingRepo), dataDir,
	)
	if err != nil {
		fatal("checking for updates: %v", err)
	}

	if info == nil {
		fmt.Fprintf(out,
			"agentsview %s is up to date.\n", version,
		)
		return
	}

	if info.IsDevBuild {
		fmt.Fprintf(out,
			"Running dev build (%s). "+
				"Latest release: %s\n",
			info.CurrentVersion, info.LatestVersion,
		)
		if cfg.Check {
			printPackageUpdateGuidance(out, distribution)
			return
		}
	} else {
		fmt.Fprintf(out,
			"Update available: %s -> %s",
			info.CurrentVersion, info.LatestVersion,
		)
		if info.Size > 0 {
			fmt.Fprintf(out,
				" (%s)", update.FormatSize(info.Size),
			)
		}
		fmt.Fprintln(out)
		if cfg.Check {
			printPackageUpdateGuidance(out, distribution)
			return
		}
	}

	info, err = installableUpdate(ctx, info,
		func(ctx context.Context) (*update.UpdateInfo, error) {
			return update.CheckForUpdate(ctx, version, true, dataDir)
		},
	)
	if err != nil {
		fatal("checking for updates: %v", err)
	}
	if info == nil {
		fmt.Fprintln(out, "Up to date.")
		return
	}

	if !cfg.Yes {
		fmt.Fprint(out, "Install update? [y/N] ")
		reader := bufio.NewReader(os.Stdin)
		answer, _ := reader.ReadString('\n')
		answer = strings.TrimSpace(strings.ToLower(answer))
		if answer != "y" && answer != "yes" {
			fmt.Fprintln(out, "Update cancelled.")
			return
		}
	}

	progress := newDownloadProgress(out, time.Now)

	if err := performUpdateWithDaemonLifecycle(ctx,
		info,
		progress.update,
		loadDaemonConfigForUpdate,
		downloadUpdate,
		stopWritableDaemonsForUpdate,
		restartDaemonAfterUpdate,
	); err != nil {
		fmt.Fprintln(out)
		fatal("%v", err)
	}
}

// directDownloadDistribution marks official direct-download release builds.
// They own their own updates, like builds with no distribution.
const directDownloadDistribution = "kenn"

// packageManaged reports whether a package manager owns this binary, in
// which case the package manager, not agentsview, installs updates.
func packageManaged(distribution string) bool {
	return distribution != "" && distribution != directDownloadDistribution
}

// packageUpgradeHint tells the user of a package-managed binary how to
// upgrade it through the package manager that owns it.
func packageUpgradeHint(distribution string) string {
	if distribution == "homebrew" {
		return "Homebrew manages this installation; run `brew upgrade agentsview` instead"
	}
	return distribution +
		" manages this installation; upgrade agentsview through it instead"
}

// managedUpdateError refuses a self-update of a package-managed binary so
// the package manager stays the owner of its files.
func managedUpdateError(distribution string) error {
	return errors.New(packageUpgradeHint(distribution))
}

func printPackageUpdateGuidance(out io.Writer, distribution string) {
	if packageManaged(distribution) {
		fmt.Fprintln(out, packageUpgradeHint(distribution))
	}
}

// forceUpdateCheck reports whether an explicit update command skips the
// update cache. Rolling builds always check fresh, because the rolling
// channel publishes on every push and a cached answer can be stale.
func forceUpdateCheck(cfg UpdateConfig, rollingRepo string) bool {
	return cfg.Force || rollingRepo != ""
}

// installableUpdate returns info with the download details an install
// needs. Display-only results, such as cached checks, are re-fetched
// with recheck, which returns nil when no update remains.
func installableUpdate(ctx context.Context,
	info *update.UpdateInfo,
	recheck func(context.Context) (*update.UpdateInfo, error),
) (*update.UpdateInfo, error) {
	if !info.NeedsRefetch() {
		return info, nil
	}
	return recheck(ctx)
}

// downloadedUpdate is an update that is ready to install.
type downloadedUpdate interface {
	Install() error
	Close()
}

func downloadUpdate(ctx context.Context,
	info *update.UpdateInfo, progressFn func(downloaded, total int64),
) (downloadedUpdate, error) {
	u, err := update.DownloadUpdate(ctx, info, progressFn)
	if err != nil {
		return nil, err
	}
	return u, nil
}

// performUpdateWithDaemonLifecycle downloads the update while the server
// keeps running, then stops the server, installs the update, and starts the
// server again. Ctrl+C or SIGTERM cancels the update; a server that is
// stopped by then starts again first.
func performUpdateWithDaemonLifecycle(ctx context.Context,
	info *update.UpdateInfo,
	progressFn func(downloaded, total int64),
	loadDaemonConfig func() (config.Config, error),
	download func(context.Context, *update.UpdateInfo, func(int64, int64)) (downloadedUpdate, error),
	stopDaemons func(context.Context, config.Config) (updateDaemonStopResult, error),
	restartDaemon func(context.Context, config.Config, updateDaemonStopResult) error,
) error {
	ctx, stop := interruptContext(ctx)
	defer stop()
	daemonCfg, err := loadDaemonConfig()
	if err != nil {
		return fmt.Errorf("loading daemon config before update: %w", err)
	}
	pending, err := download(ctx, info, progressFn)
	if err != nil {
		return fmt.Errorf("update failed: %w", err)
	}
	defer pending.Close()

	stopCtx, cancel := outlastInterrupt(ctx)
	stopResult, err := stopDaemons(stopCtx, daemonCfg)
	cancel()
	restart := func() error {
		return startStoppedServer(ctx, func(ctx context.Context) error {
			return restartDaemon(ctx, daemonCfg, stopResult)
		})
	}
	if err != nil {
		if stopResult.Stopped {
			if restartErr := restart(); restartErr != nil {
				return fmt.Errorf(
					"stopping daemon before update: %w "+
						"(also failed to restart daemon: %v)",
					err, restartErr,
				)
			}
		}
		return fmt.Errorf("stopping daemon before update: %w", err)
	}

	err = context.Cause(ctx)
	if err == nil {
		err = pending.Install()
	}
	if err != nil {
		if stopResult.Stopped {
			if restartErr := restart(); restartErr != nil {
				return fmt.Errorf(
					"update failed: %w (also failed to restart daemon: %w)",
					err, restartErr,
				)
			}
		}
		return fmt.Errorf("update failed: %w", err)
	}

	if stopResult.Stopped {
		if err := restart(); err != nil {
			return fmt.Errorf("restarting daemon after update: %w", err)
		}
	}
	return nil
}

func loadDaemonConfigForUpdate() (config.Config, error) {
	cfg, err := config.LoadReadOnlyFor(config.ScopeLocal)
	if err == nil {
		if err := cfg.ApplyDeploymentAuth(); err != nil {
			return cfg, err
		}
		return cfg, nil
	}
	dataDir, dirErr := config.ResolveDataDir()
	if dirErr != nil {
		return cfg, err
	}
	return config.Config{DataDir: dataDir}, nil
}

func restartDaemonAfterUpdate(ctx context.Context,
	cfg config.Config, stopResult updateDaemonStopResult,
) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding current executable: %w", err)
	}
	return restartDaemonWithExecutable(ctx, exe, cfg, stopResult)
}

// restartDaemonWithExecutable starts the agentsview at exe as a background
// daemon with the settings the stopped daemon ran with, and waits for it.
func restartDaemonWithExecutable(ctx context.Context,
	exe string, cfg config.Config, stopResult updateDaemonStopResult,
) error {
	cmd := consolewindow.CommandContext(ctx, exe, restartDaemonAfterUpdateArgs(cfg, stopResult)...)
	cmd.Env = append(os.Environ(), "AGENTSVIEW_DATA_DIR="+cfg.DataDir)
	if stopResult.Persistent {
		cmd.Env = append(cmd.Env, updateRestartPersistentEnvVar+"=true")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("serve --background: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func restartDaemonAfterUpdateArgs(
	cfg config.Config, stopResult updateDaemonStopResult,
) []string {
	args := []string{"serve", "--background"}
	if shouldPreserveUpdateRestartHost(cfg, stopResult) {
		args = append(args, "--host", stopResult.Host)
	} else if shouldForceLoopbackUpdateRestartHost(cfg, stopResult) {
		args = append(args, "--host", "127.0.0.1")
	}
	args = append(args, serveHandoffPortArgs(stopResult.Port, stopResult.ExplicitPort)...)
	if stopResult.RequireAuth ||
		(!stopResult.RequireAuthKnown && cfg.RequireAuth) {
		args = append(args, "--require-auth")
	}
	if stopResult.NoSync {
		args = append(args, "--no-sync")
	}
	return args
}

func shouldForceLoopbackUpdateRestartHost(
	cfg config.Config, stopResult updateDaemonStopResult,
) bool {
	if stopResult.Host == "" || isLoopbackHost(stopResult.Host) {
		return false
	}
	if stopResult.RequireAuthKnown {
		return !stopResult.RequireAuth
	}
	return !stopResult.RequireAuthKnown && !cfg.RequireAuth
}

func shouldPreserveUpdateRestartHost(
	cfg config.Config, stopResult updateDaemonStopResult,
) bool {
	if stopResult.Host == "" {
		return false
	}
	if isLoopbackHost(stopResult.Host) {
		return true
	}
	if stopResult.RequireAuthKnown {
		return stopResult.RequireAuth
	}
	return cfg.RequireAuth
}

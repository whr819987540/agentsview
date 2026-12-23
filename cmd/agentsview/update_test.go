package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/config"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/update"
)

// fakeUpdate records the steps of an update in the order they run. Each step
// also runs its hook, when set, and returns the hook's error.
type fakeUpdate struct {
	calls      []string
	stopResult updateDaemonStopResult
	onDownload func(ctx context.Context) error
	onStop     func(ctx context.Context) error
	onInstall  func() error
	onRestart  func(ctx context.Context) error
	restarted  updateDaemonStopResult
}

func (f *fakeUpdate) Install() error {
	f.calls = append(f.calls, "install")
	if f.onInstall != nil {
		return f.onInstall()
	}
	return nil
}

func (f *fakeUpdate) Close() { f.calls = append(f.calls, "close") }

func (f *fakeUpdate) run(ctx context.Context, cfg config.Config) error {
	step := func(ctx context.Context, name string, hook func(context.Context) error) error {
		f.calls = append(f.calls, name)
		if hook != nil {
			return hook(ctx)
		}
		return nil
	}
	return performUpdateWithDaemonLifecycle(ctx,
		&update.UpdateInfo{},
		nil,
		func() (config.Config, error) { return cfg, step(ctx, "load", nil) },
		func(ctx context.Context, _ *update.UpdateInfo, _ func(int64, int64)) (downloadedUpdate, error) {
			if err := step(ctx, "download", f.onDownload); err != nil {
				return nil, err
			}
			return f, nil
		},
		func(ctx context.Context, got config.Config) (updateDaemonStopResult, error) {
			if got.DataDir != cfg.DataDir {
				return updateDaemonStopResult{}, fmt.Errorf("stop got data dir %q", got.DataDir)
			}
			return f.stopResult, step(ctx, "stop", f.onStop)
		},
		func(ctx context.Context, got config.Config, stopped updateDaemonStopResult) error {
			if got.DataDir != cfg.DataDir {
				return fmt.Errorf("restart got data dir %q", got.DataDir)
			}
			f.restarted = stopped
			return step(ctx, "restart", f.onRestart)
		},
	)
}

func TestPerformUpdateStopsServerOnlyToInstall(t *testing.T) {
	t.Parallel()
	stopped := updateDaemonStopResult{
		Stopped:          true,
		Persistent:       true,
		Host:             "127.0.0.1",
		Port:             18080,
		RequireAuth:      true,
		RequireAuthKnown: true,
	}
	failed := errors.New("step failed")
	fail := func(context.Context) error { return failed }
	tests := []struct {
		name      string
		update    fakeUpdate
		wantCalls []string
		wantErr   error
	}{
		{
			name:      "the server keeps running during the download",
			update:    fakeUpdate{stopResult: stopped},
			wantCalls: []string{"load", "download", "stop", "install", "restart", "close"},
		},
		{
			name:      "a failed download leaves the server alone",
			update:    fakeUpdate{stopResult: stopped, onDownload: fail},
			wantCalls: []string{"load", "download"},
			wantErr:   failed,
		},
		{
			name:      "a failed install starts the server again",
			update:    fakeUpdate{stopResult: stopped, onInstall: func() error { return failed }},
			wantCalls: []string{"load", "download", "stop", "install", "restart", "close"},
			wantErr:   failed,
		},
		{
			name:      "a second daemon that does not stop brings back the first",
			update:    fakeUpdate{stopResult: stopped, onStop: fail},
			wantCalls: []string{"load", "download", "stop", "restart", "close"},
			wantErr:   failed,
		},
		{
			name:      "no server is started when none was stopped",
			wantCalls: []string{"load", "download", "stop", "install", "close"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.update.run(t.Context(), config.Config{DataDir: t.TempDir()})
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantCalls, tt.update.calls)
			if slices.Contains(tt.wantCalls, "restart") {
				assert.Equal(t, stopped, tt.update.restarted, "the server restarts with the settings it ran with")
			}
		})
	}
}

func TestPerformUpdateInterrupted(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		interrupt string
		wantCalls []string
		wantErr   bool
	}{
		{
			name:      "during the download",
			interrupt: "download",
			wantCalls: []string{"load", "download"},
			wantErr:   true,
		},
		{
			name:      "while the server stops",
			interrupt: "stop",
			wantCalls: []string{"load", "download", "stop", "restart", "close"},
			wantErr:   true,
		},
		{
			name:      "during the install",
			interrupt: "install",
			wantCalls: []string{"load", "download", "stop", "install", "restart", "close"},
		},
		{
			// Ctrl+C also ends the child process that starts the server.
			name:      "while the server starts",
			interrupt: "restart",
			wantCalls: []string{"load", "download", "stop", "install", "restart", "restart", "close"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, interrupt := context.WithCancel(t.Context())
			u := &fakeUpdate{stopResult: updateDaemonStopResult{Stopped: true}}
			at := func(step string) func(context.Context) error {
				return func(stepCtx context.Context) error {
					if step == tt.interrupt && ctx.Err() == nil {
						interrupt()
						if step == "restart" {
							return errors.New("signal: interrupt")
						}
					}
					return stepCtx.Err()
				}
			}
			u.onDownload, u.onStop, u.onRestart = at("download"), at("stop"), at("restart")
			u.onInstall = func() error { return at("install")(context.WithoutCancel(ctx)) }

			err := u.run(ctx, config.Config{DataDir: t.TempDir()})
			assert.Equal(t, tt.wantCalls, u.calls)
			if tt.wantErr {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestScopedConfigUpdateUsesDeploymentAuthForStartupFallback(t *testing.T) {
	seedScopedConfigArchive(t)
	dir := os.Getenv("AGENTSVIEW_DATA_DIR")
	tokenFile := filepath.Join(dir, "deployment-token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("update-secret\n"), 0o600))
	t.Setenv("AGENTSVIEW_MODE", "serve")
	t.Setenv("AGENTSVIEW_AUTH_TOKEN_FILE", tokenFile)
	t.Setenv("AGENTSVIEW_HOST", "")
	t.Setenv("AGENTSVIEW_EMBEDDINGS_ENDPOINT", "http://127.0.0.1:1/v1")
	writeTestConfig(t, dir, "[vector]\nenabled=false\n[insights]\nmodel='incomplete'\n")
	host, port := testAuthenticatedPingServer(t, "update-secret")
	createTime, ok := processCreateTimeMillis(os.Getpid())
	require.True(t, ok)
	writeStartupFallbackFixture(t, dir, host, port, os.Getpid(), strconv.FormatInt(createTime, 10))
	cfg, err := loadDaemonConfigForUpdate()
	require.NoError(t, err)

	// Exercise real discovery without signaling the test process or replacing
	// a binary. A daemon without a written runtime record needs its token.
	orig := stopDaemonRuntimeForUpgrade
	calls := 0
	stopDaemonRuntimeForUpgrade = func(_ context.Context, cfg config.Config, rt *DaemonRuntime) error {
		calls++
		assert.Equal(t, port, rt.Port)
		assert.True(t, daemonRecordPingConfirmed(rt.Record, cfg.AuthToken))
		return nil
	}
	t.Cleanup(func() { stopDaemonRuntimeForUpgrade = orig })
	result, err := stopWritableDaemonsForUpdate(t.Context(), cfg)
	require.NoError(t, err)
	assert.True(t, result.Stopped)
	assert.Equal(t, 1, calls)
}

func TestScopedConfigUpdateRejectsInvalidDeploymentAuth(t *testing.T) {
	seedScopedConfigArchive(t)
	t.Setenv("AGENTSVIEW_MODE", "serve")
	t.Setenv("AGENTSVIEW_AUTH_TOKEN_FILE", filepath.Join(os.Getenv("HOME"), "missing-token"))
	_, err := loadDaemonConfigForUpdate()
	require.ErrorContains(t, err, "AGENTSVIEW_AUTH_TOKEN_FILE")
}

func TestRestartDaemonAfterUpdateArgsPreserveRuntimeBind(t *testing.T) {
	t.Parallel()
	args := restartDaemonAfterUpdateArgs(config.Config{}, updateDaemonStopResult{
		Host:             "0.0.0.0",
		Port:             18080,
		RequireAuth:      true,
		RequireAuthKnown: true,
		NoSync:           true,
	})

	assert.Equal(t, []string{
		"serve", "--background", "--host", "0.0.0.0", "--restart-port", "18080",
		"--require-auth", "--no-sync",
	}, args)
}

func TestUpdateRestartPreservesPortChoice(t *testing.T) {
	for _, tt := range []struct {
		name      string
		ephemeral bool
		occupied  bool
	}{
		{name: "explicit port preserves forwarded URL"},
		{name: "explicit port rejects collision", occupied: true},
		{name: "explicit zero keeps automatic selection", ephemeral: true, occupied: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := testDataDir(t)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(
				"port = 8080\npublic_url = \"http://viewer.example.test:8080\"\n"+
					"public_origins = [\"http://viewer.example.test:8080\"]\n",
			), 0o600))
			listener, port := heldLoopbackPort(t)
			require.NoError(t, listener.Close())
			if tt.ephemeral {
				port = 0
			}
			cmd := newServeCommand()
			require.NoError(t, cmd.Flags().Parse([]string{"--port", strconv.Itoa(port)}))
			cfg, err := config.LoadPFlags(cmd.Flags())
			require.NoError(t, err)
			first, firstOpts, err := prepareRunServeRuntimeConfig(cmd.Context(), cfg, 0, nil)
			require.NoError(t, err)
			// The first daemon stops before the update restarts it.
			require.NoError(t, firstOpts.Listener.Close())
			require.Equal(t, "http://viewer.example.test:8080", first.PublicURL)
			_, err = WriteDaemonRuntimeWithAuthAndNoSync(nil,
				dir, first.Host, first.Port, "test", first.PublicURL, false, false, false, new(port),
			)
			require.NoError(t, err)
			oldStop := stopDaemonRuntimeForUpgrade
			stopDaemonRuntimeForUpgrade = func(ctx context.Context, _ config.Config, rt *DaemonRuntime) error {
				require.Equal(t, first.Port, rt.Port)
				return nil
			}
			t.Cleanup(func() { stopDaemonRuntimeForUpgrade = oldStop })
			stopped, err := stopWritableDaemonsForUpdate(cmd.Context(), config.Config{DataDir: dir})
			require.NoError(t, err)
			require.True(t, stopped.Stopped)
			if tt.occupied {
				listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort(first.Host, strconv.Itoa(first.Port)))
				require.NoError(t, err)
				t.Cleanup(func() { listener.Close() })
			}
			args := serveBackgroundChildArgs(restartDaemonAfterUpdateArgs(config.Config{}, stopped))
			cmd = newServeCommand()
			require.NoError(t, cmd.Flags().Parse(args[1:]))
			cfg, err = config.LoadPFlags(cmd.Flags())
			require.NoError(t, err)
			restartPort, err := cmd.Flags().GetInt("restart-port")
			require.NoError(t, err)
			restarted, restartedOpts, err := prepareRunServeRuntimeConfig(cmd.Context(), cfg, restartPort, nil)
			if tt.occupied && !tt.ephemeral {
				require.ErrorContains(t, err, "requested port")
				return
			}
			require.NoError(t, err)
			require.NoError(t, restartedOpts.Listener.Close())
			assert.Equal(t, "http://viewer.example.test:8080", restarted.PublicURL)
			assert.Equal(t, []string{"http://viewer.example.test:8080"}, restarted.PublicOrigins)
			if tt.ephemeral {
				assert.Positive(t, restarted.Port)
				assert.NotEqual(t, first.Port, restarted.Port)
			} else {
				assert.Equal(t, first.Port, restarted.Port)
			}
		})
	}
}

func TestRestartDaemonAfterUpdateArgsDropsLegacyNonLoopbackWithoutAuthConfig(t *testing.T) {
	t.Parallel()
	args := restartDaemonAfterUpdateArgs(config.Config{}, updateDaemonStopResult{
		Host: "0.0.0.0",
		Port: 18080,
	})

	assert.Equal(t, []string{
		"serve", "--background", "--host", "127.0.0.1", "--restart-port", "18080",
	}, args)
}

func TestRestartDaemonAfterUpdateArgsDropsKnownUnauthenticatedNonLoopback(t *testing.T) {
	t.Parallel()
	args := restartDaemonAfterUpdateArgs(config.Config{}, updateDaemonStopResult{
		Host:             "0.0.0.0",
		Port:             18080,
		RequireAuth:      false,
		RequireAuthKnown: true,
	})

	assert.Equal(t, []string{
		"serve", "--background", "--host", "127.0.0.1", "--restart-port", "18080",
	}, args)
}

func TestForceUpdateCheck(t *testing.T) {
	tests := []struct {
		name        string
		cfg         UpdateConfig
		rollingRepo string
		want        bool
	}{
		{name: "stable build uses cache", want: false},
		{name: "stable build with --check uses cache", cfg: UpdateConfig{Check: true}, want: false},
		{name: "stable build with --force", cfg: UpdateConfig{Force: true}, want: true},
		{name: "rolling build", rollingRepo: "example/agentsview", want: true},
		{
			name:        "rolling build with --check",
			cfg:         UpdateConfig{Check: true},
			rollingRepo: "example/agentsview",
			want:        true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, forceUpdateCheck(tt.cfg, tt.rollingRepo))
		})
	}
}

// cachedUpdateInfo returns display-only info the way a cached update
// check reports it: a dev build with a fresh stable-release cache.
func cachedUpdateInfo(t *testing.T) *update.UpdateInfo {
	t.Helper()
	dir := t.TempDir()
	data := fmt.Sprintf(`{"checked_at":%q,"version":"v0.45.0"}`,
		time.Now().Format(time.RFC3339Nano))
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, "update_check.json"), []byte(data), 0o600,
	))
	info, err := update.CheckForUpdate(t.Context(), "dev", false, dir)
	require.NoError(t, err)
	require.NotNil(t, info)
	require.True(t, info.NeedsRefetch())
	return info
}

func TestInstallableUpdate(t *testing.T) {
	complete := &update.UpdateInfo{
		LatestVersion: "v0.45.0",
		DownloadURL:   "https://example.invalid/agentsview",
		Checksum:      "abc123",
	}
	refetched := &update.UpdateInfo{LatestVersion: "v0.45.1", Checksum: "def456"}
	recheckErr := errors.New("network down")
	tests := []struct {
		name        string
		info        func(t *testing.T) *update.UpdateInfo
		recheck     *update.UpdateInfo
		recheckErr  error
		want        *update.UpdateInfo
		wantRecheck bool
	}{
		{
			name: "complete info installs as is",
			info: func(*testing.T) *update.UpdateInfo { return complete },
			want: complete,
		},
		{
			name:        "display-only info is re-fetched",
			info:        cachedUpdateInfo,
			recheck:     refetched,
			want:        refetched,
			wantRecheck: true,
		},
		{
			name:        "re-fetch that finds no update returns nil",
			info:        cachedUpdateInfo,
			wantRecheck: true,
		},
		{
			name:        "re-fetch error is returned",
			info:        cachedUpdateInfo,
			recheckErr:  recheckErr,
			wantRecheck: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rechecked := false
			got, err := installableUpdate(t.Context(), tt.info(t),
				func(context.Context) (*update.UpdateInfo, error) {
					rechecked = true
					return tt.recheck, tt.recheckErr
				},
			)
			assert.Equal(t, tt.wantRecheck, rechecked)
			if tt.recheckErr != nil {
				require.ErrorIs(t, err, tt.recheckErr)
				return
			}
			require.NoError(t, err)
			assert.Same(t, tt.want, got)
		})
	}
}

func TestRestartDaemonAfterUpdateArgsKeepsLegacyNonLoopbackWithAuthConfig(t *testing.T) {
	t.Parallel()
	args := restartDaemonAfterUpdateArgs(
		config.Config{RequireAuth: true},
		updateDaemonStopResult{Host: "0.0.0.0", Port: 18080},
	)

	assert.Equal(t, []string{
		"serve", "--background", "--host", "0.0.0.0", "--restart-port", "18080",
		"--require-auth",
	}, args)
}

func stubDistribution(t *testing.T, value string) {
	t.Helper()
	orig := distribution
	distribution = value
	t.Cleanup(func() { distribution = orig })
}

func TestUpdateRefusesInstallForPackageManagedBuild(t *testing.T) {
	tests := []struct {
		name         string
		distribution string
		wantErr      string
	}{
		{
			name:         "homebrew",
			distribution: "homebrew",
			wantErr:      "Homebrew manages this installation; run `brew upgrade agentsview` instead",
		},
		{
			name:         "other package manager",
			distribution: "nix",
			wantErr:      "nix manages this installation; upgrade agentsview through it instead",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubDistribution(t, tt.distribution)
			dataDir := t.TempDir()
			t.Setenv("AGENTSVIEW_DATA_DIR", dataDir)

			_, err := executeCommand(newRootCommand(), "update", "--yes")

			require.Error(t, err)
			assert.Equal(t, tt.wantErr, err.Error())
			// The refusal happens before any update check runs.
			assert.NoFileExists(t, filepath.Join(dataDir, "update_check.json"))
		})
	}
}

func TestUpdateInstallRunsForSelfUpdatingBuilds(t *testing.T) {
	tests := []struct {
		name         string
		distribution string
	}{
		{name: "source build", distribution: ""},
		{name: "official direct download", distribution: "kenn"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubDistribution(t, tt.distribution)
			origVersion := version
			version = "1.0.0"
			t.Cleanup(func() { version = origVersion })
			dataDir := t.TempDir()
			t.Setenv("AGENTSVIEW_DATA_DIR", dataDir)
			// A fresh cached check for the running version lets the install
			// path finish without the network once it is past the refusal.
			cache := `{"checked_at":"` + time.Now().UTC().Format(time.RFC3339) +
				`","version":"v1.0.0"}`
			require.NoError(t, os.WriteFile(
				filepath.Join(dataDir, "update_check.json"), []byte(cache), 0o600,
			))

			out, err := executeCommand(newRootCommand(), "update", "--yes")

			require.NoError(t, err)
			assert.Contains(t, out, "agentsview 1.0.0 is up to date.")
			assert.NotContains(t, out, "manages this installation")
		})
	}
}

func TestUpdateCheckGivesPackageManagerGuidance(t *testing.T) {
	tests := []struct {
		name         string
		distribution string
		wantGuidance bool
	}{
		{name: "homebrew", distribution: "homebrew", wantGuidance: true},
		{name: "source build", distribution: "", wantGuidance: false},
		{name: "official direct download", distribution: "kenn", wantGuidance: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubDistribution(t, tt.distribution)
			origVersion := version
			version = "dev"
			t.Cleanup(func() { version = origVersion })
			dataDir := t.TempDir()
			t.Setenv("AGENTSVIEW_DATA_DIR", dataDir)
			// A fresh cached check lets --check answer without the network.
			cache := `{"checked_at":"` + time.Now().UTC().Format(time.RFC3339) +
				`","version":"v9.9.9"}`
			require.NoError(t, os.WriteFile(
				filepath.Join(dataDir, "update_check.json"), []byte(cache), 0o600,
			))

			out, err := executeCommand(newRootCommand(), "update", "--check")

			require.NoError(t, err)
			assert.Contains(t, out, "Latest release: v9.9.9")
			if tt.wantGuidance {
				assert.Contains(t, out, "run `brew upgrade agentsview` instead")
			} else {
				assert.NotContains(t, out, "manages this installation")
			}
		})
	}
}

func TestRestartDaemonAfterUpdatePreservesLifetime(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		t.Run(strconv.FormatBool(persistent), func(t *testing.T) {
			dir := testDataDir(t)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			t.Setenv("AGENTSVIEW_TEST_REAL_CLI", "1")
			t.Setenv("DO_NOT_TRACK", "1")
			t.Setenv("AGENTSVIEW_DAEMON_IDLE_TIMEOUT", "0s")
			var disabled []string
			for _, def := range parser.Registry {
				if def.FileBased || def.EnvVar != "" {
					disabled = append(disabled, strconv.Quote(string(def.Type)))
				}
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte("disabled_agents = ["+strings.Join(disabled, ",")+"]\n"+"host = \"127.0.0.1\"\nport = 0\nno_browser = true\nno_sync = true\ndisable_update_check = true\n[vector]\nenabled = false\n"), 0o600))
			cfg := config.Config{DataDir: dir}
			t.Cleanup(func() {
				cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
				defer cancel()
				_, err := stopWritableDaemonsForUpdate(cleanupCtx, cfg)
				assert.NoError(t, err)
			})
			args := []string{"serve", "--background", "--no-sync"}
			out, err := exec.CommandContext(ctx, os.Args[0], args...).CombinedOutput()
			require.NoError(t, err, string(out))
			if persistent {
				out, err = exec.CommandContext(ctx, os.Args[0], "daemon", "start").CombinedOutput()
				require.NoError(t, err, string(out))
			}
			rt := FindWritableDaemonRuntime(t.Context(), dir)
			require.NotNil(t, rt)
			stopped, err := stopWritableDaemonsForUpdate(ctx, cfg)
			require.NoError(t, err)
			t.Setenv("AGENTSVIEW_DAEMON_IDLE_TIMEOUT", "2s")
			require.NoError(t, restartDaemonAfterUpdate(ctx, cfg, stopped))
			rt = FindWritableDaemonRuntime(t.Context(), dir)
			require.NotNil(t, rt)
			assert.Equal(t, persistent, rt.Persistent)
			time.Sleep(5 * time.Second) //nolint:kennlint // sleeptest: the child process uses the real clock for its two-second idle exit.
			assert.Equal(t, persistent, FindWritableDaemonRuntime(t.Context(), dir) != nil)
		})
	}
}

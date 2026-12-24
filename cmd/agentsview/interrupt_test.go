package main

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/config"
)

const (
	interruptChildCommandVar = "AGENTSVIEW_TEST_INTERRUPT_COMMAND"
	interruptChildDirVar     = "AGENTSVIEW_TEST_INTERRUPT_DIR"
	interruptChildReady      = "ready for the signal"
)

// TestInterruptChild is the command that TestInterruptStartsServerAgain
// interrupts. It stops a fake server, says that it is ready, and goes on once
// its standard input ends.
func TestInterruptChild(t *testing.T) {
	dir := os.Getenv(interruptChildDirVar)
	if dir == "" {
		t.Skip("runs only as the child of TestInterruptStartsServerAgain")
	}
	mark := func(name string) error {
		return os.WriteFile(filepath.Join(dir, name), nil, 0o600)
	}
	start := func(ctx context.Context) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return mark("started")
	}
	wait := func() {
		_, _ = os.Stderr.WriteString(interruptChildReady + "\n")
		_, _ = io.Copy(io.Discard, os.Stdin)
	}
	switch command := os.Getenv(interruptChildCommandVar); command {
	case "switch":
		rec := &switchRecorder{}
		d := &fakeSwitchDaemon{
			rec: rec, isUp: true, onStart: start,
			onStop: func(context.Context) error { return mark("stopped") },
		}
		ops := fakeSwitchOps(rec, 129)
		ops.backup = func(ctx context.Context, _, _ string) ([]string, error) {
			wait()
			return nil, ctx.Err()
		}
		require.Error(t, runSwitchPlan(t.Context(), downgradePlan(), d, *ops, io.Discard))
	case "update":
		u := &fakeUpdate{
			stopResult: updateDaemonStopResult{Stopped: true},
			onStop:     func(context.Context) error { return mark("stopped") },
			onInstall:  func() error { wait(); return nil },
			onRestart:  start,
		}
		require.NoError(t, u.run(t.Context(), config.Config{DataDir: dir}))
	default:
		require.Fail(t, "unknown command", command)
	}
}

func TestInterruptStartsServerAgain(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send Ctrl+C to one child process")
	}
	tests := []struct {
		name    string
		command string
		// again sends a second signal instead of letting the command go on.
		again bool
	}{
		{name: "switch", command: "switch"},
		{name: "update", command: "update"},
		{name: "a second signal ends switch at once", command: "switch", again: true},
		{name: "a second signal ends update at once", command: "update", again: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			dir := t.TempDir()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run", "^TestInterruptChild$")
			cmd.Env = append(os.Environ(),
				interruptChildCommandVar+"="+tt.command, interruptChildDirVar+"="+dir,
			)
			stdin, err := cmd.StdinPipe()
			require.NoError(t, err)
			stderr, err := cmd.StderrPipe()
			require.NoError(t, err)
			require.NoError(t, cmd.Start())
			lines := bufio.NewScanner(stderr)
			waitFor := func(text string) {
				t.Helper()
				for lines.Scan() {
					if strings.Contains(lines.Text(), text) {
						return
					}
				}
				require.Fail(t, "the command ended early", "waiting for %q", text)
			}

			waitFor(interruptChildReady)
			require.FileExists(t, filepath.Join(dir, "stopped"))
			require.NoError(t, cmd.Process.Signal(os.Interrupt))
			waitFor("Press Ctrl+C again to exit at once")
			if tt.again {
				require.NoError(t, cmd.Process.Signal(os.Interrupt))
			} else {
				require.NoError(t, stdin.Close())
			}
			_, _ = io.Copy(io.Discard, stderr)
			err = cmd.Wait()
			if tt.again {
				require.Error(t, err)
				assert.NoFileExists(t, filepath.Join(dir, "started"))
				return
			}
			require.NoError(t, err)
			assert.FileExists(t, filepath.Join(dir, "started"), "the command must start the server it stopped")
		})
	}
}

func TestOutlastInterruptGivesUpAfterTheTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, interrupt := context.WithCancel(t.Context())
		detached, stop := outlastInterrupt(ctx)
		defer stop()
		interrupted := time.Now()
		interrupt()
		<-detached.Done()
		assert.Equal(t, serverRestoreTimeout, time.Since(interrupted))
	})
}

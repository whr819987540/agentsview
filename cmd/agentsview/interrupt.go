package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// serverRestoreTimeout bounds how long an interrupted switch or update goes
// on stopping or starting the server.
const serverRestoreTimeout = 2 * time.Minute

// interruptContext returns a context that the first SIGINT or SIGTERM
// cancels, so a command that stopped the server can start it again before it
// exits. A second signal ends the process at once. The caller must call the
// returned func.
func interruptContext(parent context.Context) (context.Context, func()) {
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	unhook := context.AfterFunc(ctx, func() {
		stop()
		fmt.Fprintln(os.Stderr,
			"\nInterrupted; cleaning up. Press Ctrl+C again to exit at once, which can leave the server stopped.",
		)
	})
	return ctx, func() {
		unhook()
		stop()
	}
}

// outlastInterrupt returns a context that stays live for
// serverRestoreTimeout after ctx is canceled. Stopping and starting the
// server run under it, because cutting either one short can leave no server
// running.
func outlastInterrupt(ctx context.Context) (context.Context, func()) {
	detached, cancel := context.WithCancel(context.WithoutCancel(ctx))
	unhook := context.AfterFunc(ctx, func() {
		timer := time.NewTimer(serverRestoreTimeout)
		defer timer.Stop()
		select {
		case <-detached.Done():
		case <-timer.C:
			cancel()
		}
	})
	return detached, func() {
		unhook()
		cancel()
	}
}

// startStoppedServer runs start, which brings back a server that this
// command stopped, and lets it finish when ctx is canceled. Ctrl+C in a
// terminal also reaches the child process that start runs, so a start that
// fails as the interruption arrives runs once more. Starting a server that
// already runs changes nothing.
func startStoppedServer(ctx context.Context, start func(context.Context) error) error {
	startCtx, cancel := outlastInterrupt(ctx)
	defer cancel()
	interrupted := ctx.Err() != nil
	err := start(startCtx)
	if err != nil && !interrupted && ctx.Err() != nil {
		err = start(startCtx)
	}
	return err
}

package sync

import (
	"context"
	"slices"
	gosync "sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Antigravity CLI removes a /btw side-question database soon after it writes
// it, so changes under its root sync at the live pace even while nobody is
// watching. That pace is theirs alone: a change from any other provider still
// waits for the background interval, and steady Antigravity CLI writes must
// not postpone it past that interval.
func TestWatcherLivePaceDispatchesOnlyEphemeralSourceChanges(t *testing.T) {
	t.Parallel()
	const (
		batchDelay = 500 * time.Millisecond
		background = 10 * time.Minute
		live       = 5 * time.Second
		geminiRoot = "/sessions/gemini"
		agyRoot    = "/sessions/antigravity-cli"
		first      = geminiRoot + "/first.json"
		held       = geminiRoot + "/held.json"
		btwDB      = agyRoot + "/conversations/btw.db"
		btwWAL     = agyRoot + "/conversations/btw.db-wal"
	)
	type call struct {
		at    time.Duration
		paths []string
	}
	for _, tt := range []struct {
		name string
		// watching holds the live interval, as an open web UI does.
		watching bool
		// failFirstLive fails the first batch that carries btwDB.
		failFirstLive bool
		want          []call
	}{
		{
			name: "nobody watching",
			want: []call{
				{at: batchDelay, paths: []string{first}},
				{at: live + batchDelay, paths: []string{btwDB}},
				{at: 5*time.Minute + batchDelay, paths: []string{btwWAL}},
				{at: background + batchDelay, paths: []string{held}},
			},
		},
		{
			name:          "a failed live batch retries at the live pace",
			failFirstLive: true,
			want: []call{
				{at: batchDelay, paths: []string{first}},
				{at: live + batchDelay, paths: []string{btwDB}},
				{at: 2*live + batchDelay, paths: []string{btwDB}},
				{at: 5*time.Minute + batchDelay, paths: []string{btwWAL}},
				{at: background + batchDelay, paths: []string{held}},
			},
		},
		{
			name:     "a watching client syncs everything at the live pace",
			watching: true,
			want: []call{
				{at: batchDelay, paths: []string{first}},
				{at: live + batchDelay, paths: []string{btwDB, held}},
				{at: 5*time.Minute + batchDelay, paths: []string{btwWAL}},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				override := &IntervalOverride{}
				if tt.watching {
					t.Cleanup(override.Hold(LiveInterval))
				}
				backend := newFakeWatchBackend()
				// The callback runs on the watcher's goroutine.
				var mu gosync.Mutex
				var calls []call
				failed := false
				start := time.Now()
				w, err := newWatcherWithBackendOptions(
					batchDelay, background,
					func(_ context.Context, batch WatchBatch) error {
						mu.Lock()
						defer mu.Unlock()
						calls = append(calls, call{
							at: time.Since(start), paths: slices.Clone(batch.Paths),
						})
						if tt.failFirstLive && !failed && slices.Contains(batch.Paths, btwDB) {
							failed = true
							return retryScopedWatchError{retry: WatchBatch{Paths: batch.Paths}}
						}
						return nil
					},
					backend, 64, 100_000,
					WatcherOptions{MinIntervalOverride: override, LiveInterval: live},
				)
				require.NoError(t, err)
				w.RegisterRoots([]WatchRoot{
					{
						Path: geminiRoot, Recursive: true, Exists: true,
						Scopes: []WatchScope{{Agent: "gemini", SyncDir: geminiRoot}},
					},
					{
						Path: agyRoot, Recursive: true, Exists: true, LivePace: true,
						Scopes: []WatchScope{{Agent: "antigravity-cli", SyncDir: agyRoot}},
					},
				}, 100)
				w.Start()
				t.Cleanup(w.Stop)

				// The first change after a quiet period syncs right away, so
				// the next one waits for the background interval.
				backend.sendEvent(t, first)
				time.Sleep(time.Second)
				backend.sendEvent(t, held)
				time.Sleep(time.Second)
				backend.sendEvent(t, btwDB)
				time.Sleep(5*time.Minute - 2*time.Second)
				backend.sendEvent(t, btwWAL)
				time.Sleep(background + time.Minute)
				synctest.Wait()

				mu.Lock()
				defer mu.Unlock()
				assert.Equal(t, tt.want, calls)
			})
		})
	}
}

// A failed batch's live-lane work retries at the live pace, apart from the
// rest. A lifecycle token is acknowledged once the work it was retained with
// succeeds, so work that carries one is never split across the lanes.
func TestWatchEventSinkRetainsFailedLiveWorkInItsOwnLane(t *testing.T) {
	t.Parallel()
	const (
		agyRoot = "/sessions/antigravity-cli"
		live    = agyRoot + "/conversations/btw.db"
		held    = "/sessions/gemini/held.json"
	)
	type taken struct {
		ok     bool
		full   bool
		lost   bool
		paths  []string
		roots  []string
		tokens []backendLifecycleToken
	}
	take := func(batch WatchBatch, ok bool) taken {
		if !ok {
			return taken{}
		}
		return taken{
			ok: true, full: batch.FullSync, lost: batch.LostEvents,
			paths: batch.Paths, roots: batch.ReconcileRoots,
			tokens: batch.lifecycleTokens,
		}
	}
	token := backendLifecycleToken{
		gate: &recordingLifecycleGate{acknowledged: make(chan uint64, 1)}, generation: 3,
	}
	for _, tt := range []struct {
		name               string
		retry              WatchBatch
		wantLive, wantHeld taken
	}{
		{
			name: "paths and roots split by lane",
			retry: WatchBatch{
				Paths: []string{held, live}, ReconcileRoots: []string{agyRoot},
				LostEvents: true,
			},
			wantLive: taken{
				ok: true, lost: true, paths: []string{live}, roots: []string{agyRoot},
			},
			wantHeld: taken{ok: true, lost: true, paths: []string{held}, roots: []string{}},
		},
		{
			name:     "a lifecycle token keeps mixed work together",
			retry:    WatchBatch{Paths: []string{held, live}, lifecycleTokens: []backendLifecycleToken{token}},
			wantHeld: taken{ok: true, paths: []string{live, held}, roots: []string{}, tokens: []backendLifecycleToken{token}},
		},
		{
			name:     "a lifecycle token stays with live-only work",
			retry:    WatchBatch{Paths: []string{live}, lifecycleTokens: []backendLifecycleToken{token}},
			wantLive: taken{ok: true, paths: []string{live}, roots: []string{}, tokens: []backendLifecycleToken{token}},
		},
		{
			name:     "a full sync stays in the held lane",
			retry:    WatchBatch{FullSync: true},
			wantHeld: taken{ok: true, full: true},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w, err := newWatcherWithBackend(
				0, 0, func(context.Context, WatchBatch) error { return nil },
				newFakeWatchBackend(), 64, 100_000,
			)
			require.NoError(t, err)
			w.setRootLivePace(agyRoot, true)

			w.eventSink.RetainRetry(tt.retry)

			assert.Equal(t, tt.wantLive, take(w.eventSink.TakeLive(nil, true)), "live lane")
			assert.Equal(t, tt.wantHeld, take(w.eventSink.Take(nil)), "held lane")
		})
	}
}

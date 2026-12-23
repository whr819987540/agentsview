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

// A failed batch's ephemeral-source work retries at the live pace, apart from
// the rest. A lifecycle token is acknowledged, and a startup catch-up completes,
// once the work it was retained with succeeds, so work that carries either one is
// never split across the lanes.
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
		// catchup and reasons come from upstream's startup and diagnostics work.
		catchup bool
		reasons WatchSyncReasons
	}
	take := func(batch WatchBatch, ok bool) taken {
		if !ok {
			return taken{}
		}
		return taken{
			ok: true, full: batch.FullSync, lost: batch.LostEvents,
			paths: batch.Paths, roots: batch.ReconcileRoots,
			tokens:  batch.lifecycleTokens,
			catchup: batch.StartupCatchup, reasons: batch.Reasons,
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
				LostEvents: true, Reasons: watchReasonCallbackRetry,
			},
			wantLive: taken{
				ok: true, lost: true, paths: []string{live}, roots: []string{agyRoot},
				reasons: watchReasonCallbackRetry,
			},
			wantHeld: taken{
				ok: true, lost: true, paths: []string{held}, roots: []string{},
				reasons: watchReasonCallbackRetry,
			},
		},
		{
			name:     "a startup catch-up keeps mixed work together",
			retry:    WatchBatch{Paths: []string{held, live}, StartupCatchup: true},
			wantHeld: taken{ok: true, paths: []string{live, held}, roots: []string{}, catchup: true},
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

			assert.Equal(t, tt.wantLive, take(w.eventSink.TakeEphemeral(nil, true)), "ephemeral lane")
			assert.Equal(t, tt.wantHeld, take(w.eventSink.Take(nil)), "held lane")
		})
	}
}

// A long pass lets changed files pass it. That handoff obeys each lane's own
// interval: Antigravity CLI changes pass at the live pace, and changes from other
// providers still wait for the background interval.
func TestWatcherLivePaceHoldsWhileAPassRuns(t *testing.T) {
	t.Parallel()
	const (
		batchDelay = 500 * time.Millisecond
		background = 10 * time.Minute
		live       = 5 * time.Second
		geminiRoot = "/sessions/gemini"
		agyRoot    = "/sessions/antigravity-cli"
		pass       = geminiRoot + "/pass.json"
		held       = geminiRoot + "/held.json"
		btwDB      = agyRoot + "/conversations/btw.db"
		btwWAL     = agyRoot + "/conversations/btw.db-wal"
	)
	synctest.Test(t, func(t *testing.T) {
		backend := newFakeWatchBackend()
		calls := make(chan WatchBatch, 4)
		finish := make(chan struct{})
		w, err := newWatcherWithBackendOptions(
			batchDelay, background,
			func(ctx context.Context, batch WatchBatch) error {
				calls <- batch
				select {
				case <-finish:
				case <-ctx.Done():
				}
				return nil
			},
			backend, 64, 100_000,
			WatcherOptions{LiveInterval: live, LivePathHandoffs: true},
		)
		require.NoError(t, err)
		w.RegisterRoots([]WatchRoot{
			{Path: geminiRoot, Recursive: true, Exists: true},
			{Path: agyRoot, Recursive: true, Exists: true, LivePace: true},
		}, 100)
		w.Start()
		t.Cleanup(w.Stop)

		// dispatched returns the batches that started since the last call. It
		// does not wait: receiveWatchBatch gives up after the same five seconds
		// as the live interval, so the two would race.
		dispatched := func() [][]string {
			synctest.Wait()
			var got [][]string
			for len(calls) > 0 {
				got = append(got, (<-calls).Paths)
			}
			return got
		}
		backend.sendEvent(t, pass)
		time.Sleep(batchDelay)
		assert.Equal(t, [][]string{{pass}}, dispatched())
		backend.sendEvent(t, held)
		backend.sendEvent(t, btwDB)
		time.Sleep(live - time.Millisecond)
		assert.Empty(t, dispatched(), "a change passed the pass before the live interval")
		time.Sleep(time.Millisecond)
		assert.Equal(t, [][]string{{btwDB}}, dispatched())

		// Both callback slots are busy now, so the running pass takes the next
		// Antigravity CLI change itself. It must not take the held change too.
		backend.sendEvent(t, btwWAL)
		time.Sleep(live)
		synctest.Wait()
		released, ok := w.eventSink.takeReleasedPaths()
		require.True(t, ok)
		assert.Equal(t, []string{btwWAL}, released.Paths)

		time.Sleep(background - 2*live - time.Second)
		synctest.Wait()
		_, ok = w.eventSink.takeReleasedPaths()
		require.False(t, ok, "the held change passed the pass before the background interval")
		time.Sleep(time.Second)
		synctest.Wait()
		released, ok = w.eventSink.takeReleasedPaths()
		require.True(t, ok)
		assert.Equal(t, []string{held}, released.Paths)
		close(finish)
	})
}

// A due folder recheck lets one batch of fresh paths go first. When only
// Antigravity CLI paths are waiting, that batch must not cost the recheck another
// background interval.
func TestWatcherHeldRecheckFollowsLivePacePaths(t *testing.T) {
	t.Parallel()
	const (
		batchDelay = 500 * time.Millisecond
		background = 10 * time.Minute
		live       = 5 * time.Second
		geminiRoot = "/sessions/gemini"
		agyRoot    = "/sessions/antigravity-cli"
		btwDB      = agyRoot + "/conversations/btw.db"
	)
	type call struct {
		at           time.Duration
		paths, roots []string
	}
	synctest.Test(t, func(t *testing.T) {
		backend := newFakeWatchBackend()
		var mu gosync.Mutex
		var calls []call
		start := time.Now()
		w, err := newWatcherWithBackendOptions(
			batchDelay, background,
			func(_ context.Context, batch WatchBatch) error {
				mu.Lock()
				defer mu.Unlock()
				calls = append(calls, call{
					at:    time.Since(start),
					paths: slices.Clone(batch.Paths), roots: slices.Clone(batch.ReconcileRoots),
				})
				if len(calls) == 1 {
					return retryScopedWatchError{retry: WatchBatch{ReconcileRoots: []string{geminiRoot}}}
				}
				return nil
			},
			backend, 64, 100_000,
			WatcherOptions{LiveInterval: live},
		)
		require.NoError(t, err)
		w.RegisterRoots([]WatchRoot{
			{Path: geminiRoot, Recursive: true, Exists: true},
			{Path: agyRoot, Recursive: true, Exists: true, LivePace: true},
		}, 100)
		w.Start()
		t.Cleanup(w.Stop)

		backend.sendEvent(t, geminiRoot+"/first.json")
		time.Sleep(background + batchDelay/2)
		backend.sendEvent(t, btwDB)
		time.Sleep(time.Minute)
		synctest.Wait()

		mu.Lock()
		defer mu.Unlock()
		assert.Equal(t, []call{
			{at: batchDelay, paths: []string{geminiRoot + "/first.json"}, roots: []string{}},
			{at: background + batchDelay, paths: []string{btwDB}},
			{at: background + batchDelay + live, paths: []string{}, roots: []string{geminiRoot}},
		}, calls)
	})
}

package sync

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.kenn.io/agentsview/internal/parser"
)

type RecursiveWatchResult struct {
	Watched int
	// Allocated counts the native watches this registration installed. Watched
	// counts every directory the root covers, which includes directories an
	// earlier root already watches natively. Charging those to the shared
	// budget again spends capacity the process is not paying for, so a later
	// root that overlaps an earlier one can be refused coverage the kernel
	// already provides.
	Allocated int
	Unwatched int
	Err       error
	// MissingRootLifecycleOwned reports that the backend has durable native
	// coverage for a root reported missing in the startup plan. Callers do not
	// need a periodic polling obligation while this ownership is active.
	MissingRootLifecycleOwned bool
	BudgetExhausted           bool
	ResourceExhausted         bool
	ResourceExhaustedAt       string
}

const (
	// Callbacks hold at most 1+maxLivePathHandoffs batches while the event loop
	// accumulates the next. Bounding each batch keeps watcher backpressure to
	// that many bounded path sets plus the pending one, instead of allowing a
	// slow sync to retain an unbounded event storm.
	defaultWatchBatchMaxEntries   = 8192
	defaultWatchBatchMaxPathBytes = 2 << 20
)

type WatchItemType uint8

const (
	ItemIsUnknown WatchItemType = iota
	ItemIsFile
	ItemIsDir
)

type WatchRename struct {
	Path     string        `json:"path"`
	Root     string        `json:"root,omitempty"`
	Agent    string        `json:"agent,omitempty"`
	ItemType WatchItemType `json:"item_type,omitempty"`
}

// WatchBatch describes one serialized watcher callback. FullSync requests
// authoritative discovery across the available configured sources.
// LostEvents distinguishes overflow recovery from an ordinary authoritative
// reconciliation so freshness shortcuts can be invalidated only when needed.
type WatchBatch struct {
	Paths          []string      `json:"paths,omitempty"`
	Renames        []WatchRename `json:"renames,omitempty"`
	ReconcileRoots []string      `json:"reconcile_roots,omitempty"`
	FullSync       bool          `json:"full_sync,omitzero"`
	LostEvents     bool          `json:"lost_events,omitzero"`
	// Reasons are diagnostic and stay in-process; transport drops them.
	Reasons WatchSyncReasons `json:"-"`
	// StartupCatchup keeps a registration catch-up retry tied to its completion.
	StartupCatchup  bool `json:"-"`
	lifecycleTokens []backendLifecycleToken
	// Cache invalidation can be reused only by the same engine; transport drops this proof.
	preparedRecovery *Engine
}

// Keep nested live handoffs bounded while allowing a later path batch to pass
// an in-progress handoff.
const maxLivePathHandoffs = 1

func watchBatchAllowsLiveHandoff(batch WatchBatch) bool {
	return len(batch.Paths) > 0 && len(batch.Renames) == 0 &&
		len(batch.ReconcileRoots) == 0 && !batch.FullSync && !batch.LostEvents &&
		len(batch.lifecycleTokens) == 0 && batch.preparedRecovery == nil
}

type WatchCallback func(context.Context, WatchBatch) error

// PollingScope identifies one configured provider root within a polling obligation.
type PollingScope struct {
	Agent string
	Root  string
}

const FSNotifyFolderPollingPrefix = "fsnotify-folder:"

// PollingObligation identifies one independently releasable reason that a set
// of configured scopes needs authoritative polling coverage.
type PollingObligation struct {
	Key           string
	Scopes        []PollingScope
	ReleaseScopes []PollingScope // Original scopes reconciled once before folder polling ends.
	// Probe is the physical watcher path whose availability gates this
	// obligation's reconciliation Scopes. For nested provider roots (e.g.
	// Gemini's <root>/tmp) the physical path differs from the configured
	// reconciliation scope; probing the scope instead would let polling
	// authoritatively reconcile a present <root> while the missing physical
	// subtree holds every session, tombstoning all of them. Empty means the
	// Scopes' roots themselves are the physical paths to probe.
	Probe string
}

// WatcherOptions configures runtime ownership handoffs that are not needed by
// portable watcher backends.
type WatcherOptions struct {
	// LivePathHandoffs allows independent path batches to overlap a callback
	// whose engine can yield to them. Renames, roots, lifecycle work, retries,
	// and full syncs remain serialized.
	LivePathHandoffs   bool
	OnCoverageDegraded func([]string) error
	OnPollingRequired  func(PollingObligation) error
	OnPollingReleased  func(string) error
	// OnNativeEventsLost runs when a native stream lost events for one root
	// and that root is about to be reconciled on its own. A dropped
	// notification can hide a change that stat freshness cannot see, so the
	// consumer revokes freshness trust that only watcher events can revoke.
	// It runs on the backend's control worker, never on a native callback,
	// before the reconciliation is queued, and must return promptly.
	OnNativeEventsLost func()
	// MinIntervalOverride, when set, can shorten the minimum interval
	// between callbacks while the watcher runs.
	MinIntervalOverride *IntervalOverride
	// LiveInterval, when positive, is the pace for a client that is waiting.
	// While MinIntervalOverride holds anything, callbacks start at most this
	// far apart. It is also the first delay before a failed batch is retried,
	// doubling per further failure; zero uses the minimum interval. A watcher
	// whose minimum interval is long because nobody is waiting sets it, so the
	// pace a client gets comes from this watcher's settings.
	LiveInterval time.Duration
}

// WatchRetryError carries the authoritative reconciliation scope selected by a
// callback after it classifies a batch. The watcher consumes the retry scope
// from WatchRetryBatch; ordinary paths are replayed only when no narrower
// typed retry scope is available.
type WatchRetryError interface {
	error
	WatchRetryBatch() WatchBatch
}

// pendingWatchBatch bounds retained strings by both unique path count and the
// sum of their byte lengths. Map overhead is bounded separately by the entry
// limit. Once either limit would be exceeded, individual paths are discarded
// in favor of one full-sync marker until Take resets the accumulator.
type pendingWatchBatch struct {
	paths            map[string]struct{}
	orderedPaths     map[string]struct{}
	renames          map[WatchRename]struct{}
	backendRenames   map[pendingBackendRename]struct{}
	roots            map[string]struct{}
	strings          map[string]struct{}
	lifecycle        map[backendLifecycleToken]struct{}
	pathBytes        int
	maxEntries       int
	maxPathBytes     int
	fullSync         bool
	lostEvents       bool
	startupCatchup   bool
	reasons          WatchSyncReasons
	preparedRecovery *Engine
	immediate        bool // Keep control urgency with the batch it belongs to.
	onOverflow       func(WatchBatchPromotionReason)
}

type pendingBackendRename struct {
	Path     string
	Root     string
	ItemType backendItemType
}

func newPendingWatchBatch(maxEntries, maxPathBytes int) *pendingWatchBatch {
	return &pendingWatchBatch{
		paths:          make(map[string]struct{}),
		orderedPaths:   make(map[string]struct{}),
		renames:        make(map[WatchRename]struct{}),
		backendRenames: make(map[pendingBackendRename]struct{}),
		roots:          make(map[string]struct{}),
		strings:        make(map[string]struct{}),
		lifecycle:      make(map[backendLifecycleToken]struct{}),
		maxEntries:     maxEntries,
		maxPathBytes:   maxPathBytes,
	}
}

func (p *pendingWatchBatch) Empty() bool {
	return !p.fullSync && len(p.paths) == 0 && len(p.renames) == 0 &&
		len(p.backendRenames) == 0 && len(p.roots) == 0 && len(p.lifecycle) == 0
}

func (p *pendingWatchBatch) Add(path string) {
	p.preparedRecovery = nil
	if _, exists := p.paths[path]; exists {
		return
	}
	if !p.retainStrings(path) {
		return
	}
	p.paths[path] = struct{}{}
}

// AddCreatedSubtreePath retains one file found under a newly created
// directory while reserving enough capacity for the owning-root fallback. If
// the file would consume that reserve, the root is retained instead and the
// caller stops enumerating. Unrelated pending work can still exhaust even the
// reserve, in which case the existing full-sync overflow contract applies.
func (p *pendingWatchBatch) AddCreatedSubtreePath(path, root string) bool {
	if p.fullSync {
		return false
	}
	if _, exists := p.paths[path]; exists {
		return true
	}
	if root == "" || p.canRetainStrings(path, root) {
		p.Add(path)
		return !p.fullSync
	}
	p.AddReconcileRoot(root)
	return false
}

func (p *pendingWatchBatch) AddRename(rename WatchRename) {
	p.preparedRecovery = nil
	if rename.Path == "" {
		return
	}
	if _, exists := p.renames[rename]; exists {
		return
	}
	if len(p.renames)+1 > p.maxEntries {
		p.overflow(WatchBatchPromotionEntryLimit)
		return
	}
	if !p.retainStrings(rename.Path, rename.Root, rename.Agent) {
		return
	}
	p.renames[rename] = struct{}{}
}

func (p *pendingWatchBatch) AddReconcileRoot(root string) {
	p.preparedRecovery = nil
	if root == "" {
		return
	}
	if _, exists := p.roots[root]; exists {
		return
	}
	if !p.retainStrings(root) {
		return
	}
	p.roots[root] = struct{}{}
}

func (p *pendingWatchBatch) AddBackendEvent(event backendEvent) bool {
	p.preparedRecovery = nil
	if event.Op == backendOpUnknown {
		return !p.fullSync
	}
	wasFullSync := p.fullSync
	// Lifecycle acknowledgement remains necessary after a batch has already
	// been promoted to authoritative reconciliation. Record the token first so
	// sustained overflow cannot strand a backend gate.
	if event.Lifecycle.valid() {
		p.AddLifecycle(event.Lifecycle)
	}
	p.reasons |= event.Reasons
	if event.Op&backendOpFullSync != 0 {
		if event.Reasons == 0 {
			p.reasons |= watchReasonBackendEventLoss
		}
		p.AddFullSync()
		return false
	}
	if event.Op&backendOpReconcileRootChange != 0 {
		root := event.Root
		if root == "" {
			root = event.Path
		}
		p.AddReconcileRoot(root)
	}
	if event.Op&backendOpRename != 0 {
		rename := pendingBackendRename{
			Path:     event.Path,
			Root:     event.Root,
			ItemType: event.ItemType,
		}
		if rename.Path == "" {
			return wasFullSync || !p.fullSync
		}
		if _, exists := p.backendRenames[rename]; exists {
			return true
		}
		if !p.retainStrings(rename.Path, rename.Root) {
			return false
		}
		p.backendRenames[rename] = struct{}{}
		return wasFullSync || !p.fullSync
	}
	if event.Op&backendOpReconcileRootChange == 0 && event.Path != "" {
		p.Add(event.Path)
	}
	return wasFullSync || !p.fullSync
}

func (p *pendingWatchBatch) AddLifecycle(token backendLifecycleToken) {
	if !token.valid() {
		return
	}
	if _, exists := p.lifecycle[token]; exists {
		return
	}
	if len(p.strings)+len(p.lifecycle)+1 > p.maxEntries {
		p.overflow(WatchBatchPromotionEntryLimit)
		if len(p.lifecycle)+1 > p.maxEntries {
			return
		}
	}
	p.lifecycle[token] = struct{}{}
}

func (p *pendingWatchBatch) AddFullSync() {
	p.makeFullSync(true)
}

// retainFullSync adds a retry marker without discarding newer fine-grained
// work that arrived while the failed authoritative callback was running.
func (p *pendingWatchBatch) retainFullSync() {
	p.preparedRecovery = nil
	p.fullSync = true
}

// merge retains another bounded accumulator's observable work. The source is
// immutable for the duration of the call, which lets native callbacks publish
// through an atomic handoff while the watcher drains the primary accumulator.
func (p *pendingWatchBatch) merge(other *pendingWatchBatch) {
	if other == nil {
		return
	}
	prepared := other.preparedRecovery
	if !p.Empty() && p.preparedRecovery != prepared {
		prepared = nil
	}
	defer func() {
		if !p.fullSync {
			p.preparedRecovery = prepared
		}
	}()
	p.immediate = p.immediate || other.immediate
	p.startupCatchup = p.startupCatchup || other.startupCatchup
	p.reasons |= other.reasons
	if other.fullSync {
		p.makeFullSync(other.lostEvents)
	}
	for path := range other.paths {
		p.Add(path)
	}
	for rename := range other.renames {
		p.AddRename(rename)
	}
	for rename := range other.backendRenames {
		p.AddBackendEvent(backendEvent{
			Path: rename.Path, Root: rename.Root,
			Op: backendOpRename, ItemType: rename.ItemType,
		})
	}
	for root := range other.roots {
		p.AddReconcileRoot(root)
	}
	for token := range other.lifecycle {
		p.AddLifecycle(token)
	}
	for path := range other.orderedPaths {
		if _, ok := p.paths[path]; ok {
			p.orderedPaths[path] = struct{}{}
		}
	}
}

func (p *pendingWatchBatch) retainStrings(values ...string) bool {
	additionalEntries, additionalBytes := p.retainedStringCost(values...)
	if len(p.strings)+additionalEntries > p.maxEntries {
		p.overflow(WatchBatchPromotionEntryLimit)
		return false
	}
	if p.pathBytes+additionalBytes > p.maxPathBytes {
		p.overflow(WatchBatchPromotionByteLimit)
		return false
	}
	for _, value := range values {
		if value != "" {
			p.strings[value] = struct{}{}
		}
	}
	p.pathBytes += additionalBytes
	return true
}

func (p *pendingWatchBatch) canRetainStrings(values ...string) bool {
	additionalEntries, additionalBytes := p.retainedStringCost(values...)
	return len(p.strings)+additionalEntries <= p.maxEntries &&
		p.pathBytes+additionalBytes <= p.maxPathBytes
}

func (p *pendingWatchBatch) retainedStringCost(values ...string) (int, int) {
	additionalEntries := 0
	additionalBytes := 0
	for i, value := range values {
		if value == "" {
			continue
		}
		if _, exists := p.strings[value]; exists {
			continue
		}
		duplicate := slices.Contains(values[:i], value)
		if duplicate {
			continue
		}
		additionalEntries++
		additionalBytes += len(value)
	}
	return additionalEntries, additionalBytes
}

func (p *pendingWatchBatch) overflow(reason WatchBatchPromotionReason) {
	switch reason {
	case WatchBatchPromotionEntryLimit:
		p.reasons |= watchReasonPendingEntries
	case WatchBatchPromotionByteLimit:
		p.reasons |= watchReasonPendingBytes
	}
	if !p.fullSync && p.onOverflow != nil {
		p.onOverflow(reason)
	}
	p.makeFullSync(true)
}

func (p *pendingWatchBatch) makeFullSync(lostEvents bool) {
	p.preparedRecovery = nil
	clear(p.paths)
	clear(p.orderedPaths)
	clear(p.renames)
	clear(p.backendRenames)
	clear(p.roots)
	clear(p.strings)
	p.pathBytes = 0
	p.fullSync = true
	p.lostEvents = p.lostEvents || lostEvents
}

func (p *pendingWatchBatch) Take() (WatchBatch, bool) {
	return p.TakeWithRootAgents(nil)
}

func (p *pendingWatchBatch) TakeWithRootAgents(
	agentsForRoot func(string) []string,
) (WatchBatch, bool) {
	if p.Empty() {
		return WatchBatch{}, false
	}
	p.immediate = false
	startupCatchup := p.startupCatchup
	p.startupCatchup = false
	if p.fullSync {
		p.preparedRecovery = nil
		p.fullSync = false
		lostEvents := p.lostEvents
		p.lostEvents = false
		tokens := p.takeLifecycleTokens()
		return WatchBatch{
			FullSync: true, LostEvents: lostEvents, Reasons: p.takeReasons(),
			StartupCatchup: startupCatchup, lifecycleTokens: tokens,
		}, true
	}
	for rename := range p.backendRenames {
		agents := []string{""}
		if agentsForRoot != nil {
			agents = agentsForRoot(rename.Root)
			if len(agents) == 0 {
				agents = []string{""}
			}
		}
		for _, agent := range agents {
			p.AddRename(WatchRename{
				Path:     rename.Path,
				Root:     rename.Root,
				Agent:    agent,
				ItemType: watchItemType(rename.ItemType),
			})
			if p.fullSync {
				p.fullSync = false
				lostEvents := p.lostEvents
				p.lostEvents = false
				tokens := p.takeLifecycleTokens()
				return WatchBatch{
					FullSync: true, LostEvents: lostEvents, Reasons: p.takeReasons(),
					StartupCatchup: startupCatchup, lifecycleTokens: tokens,
				}, true
			}
		}
	}

	paths := make([]string, 0, len(p.paths))
	for path := range p.paths {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	renames := make([]WatchRename, 0, len(p.renames))
	for rename := range p.renames {
		renames = append(renames, rename)
	}
	slices.SortFunc(renames, func(a, b WatchRename) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if c := strings.Compare(a.Root, b.Root); c != 0 {
			return c
		}
		if c := strings.Compare(a.Agent, b.Agent); c != 0 {
			return c
		}
		return int(a.ItemType) - int(b.ItemType)
	})
	roots := make([]string, 0, len(p.roots))
	for root := range p.roots {
		roots = append(roots, root)
	}
	slices.Sort(roots)
	clear(p.paths)
	clear(p.orderedPaths)
	clear(p.renames)
	clear(p.backendRenames)
	clear(p.roots)
	clear(p.strings)
	tokens := p.takeLifecycleTokens()
	p.pathBytes = 0
	lostEvents := p.lostEvents
	p.lostEvents = false
	prepared := p.preparedRecovery
	p.preparedRecovery = nil
	return WatchBatch{
		Paths: paths, Renames: renames, ReconcileRoots: roots,
		LostEvents: lostEvents, StartupCatchup: startupCatchup, Reasons: p.takeReasons(),
		lifecycleTokens: tokens, preparedRecovery: prepared,
	}, true
}

func (p *pendingWatchBatch) takeLifecycleTokens() []backendLifecycleToken {
	if len(p.lifecycle) == 0 {
		return nil
	}
	tokens := make([]backendLifecycleToken, 0, len(p.lifecycle))
	for token := range p.lifecycle {
		tokens = append(tokens, token)
	}
	clear(p.lifecycle)
	return tokens
}

// watchEventSink keeps changes in two lanes. The ephemeral lane holds changes
// under ephemeral-source roots (WatchRoot.LivePace), which dispatch at the live
// interval on their own. Every other change waits in the held lane for the
// dispatch floor, so an ephemeral-source sync never takes it early.
//
// "live" in liveWake, liveReleased, and flushLive has another meaning: paths
// from either lane handed to work that is already running.
type watchEventSink struct {
	mu sync.Mutex
	// pending is the held lane's fresh work; ephemeral is the ephemeral lane's.
	pending   *pendingWatchBatch
	ephemeral *pendingWatchBatch
	// retry holds failed work apart from pending so fresh events neither wait
	// for nor reset the failed work's backoff. ephemeralRetry does the same for
	// the ephemeral lane, so its failed work retries at the live interval.
	retry            *pendingWatchBatch
	ephemeralRetry   *pendingWatchBatch
	handoff          atomic.Pointer[pendingWatchBatch]
	ephemeralHandoff atomic.Pointer[pendingWatchBatch]
	overflows        boundedCounter
	wake             chan struct{}
	isLivePace       func(root, path string) bool
	// liveWake nudges the pass holding the engine lock to take pending paths.
	liveWake atomic.Pointer[func()]
	// liveReleased lets that pass take each marked lane's pending paths once.
	// The watcher marks a lane only when its paths are due under its minimum
	// interval, and any take of the lane's work clears the mark, so later paths
	// wait for a new release.
	liveReleased struct{ held, ephemeral bool }
	flushLive    *flushLiveWork
}

// watchLanes reports which of the sink's accumulators hold work.
type watchLanes struct {
	held, ephemeral, heldRetry, ephemeralRetry bool
}

// releaseLive lets the pass holding the engine lock take both lanes' pending
// independent paths and wakes it. It reports whether any were pending.
func (s *watchEventSink) releaseLive() bool {
	return s.releaseLanes(false)
}

// releaseLanes is releaseLive, limited to the ephemeral lane when
// ephemeralOnly is set.
func (s *watchEventSink) releaseLanes(ephemeralOnly bool) bool {
	s.mu.Lock()
	s.absorbHandoff()
	ordered := s.orderedIndexLocked()
	ephemeral := len(s.ephemeral.independentPaths(ordered)) > 0
	held := !ephemeralOnly && len(s.pending.independentPaths(ordered)) > 0
	s.liveReleased.ephemeral = ephemeral
	if !ephemeralOnly {
		s.liveReleased.held = held
	}
	s.mu.Unlock()
	if held || ephemeral {
		s.signalLive()
	}
	return held || ephemeral
}

// revokeLive withdraws a release the pass did not use.
func (s *watchEventSink) revokeLive() {
	s.mu.Lock()
	s.liveReleased.held, s.liveReleased.ephemeral = false, false
	s.mu.Unlock()
}

// takeReleasedPaths takes the pending independent paths of the lanes the
// watcher released, and consumes the release.
func (s *watchEventSink) takeReleasedPaths() (WatchBatch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.liveReleased.held && !s.liveReleased.ephemeral {
		return WatchBatch{}, false
	}
	return s.takePathsOnlyLocked(s.liveReleased.held, s.liveReleased.ephemeral)
}

type flushLiveWork struct {
	batch WatchBatch
	done  chan error
}

func (s *watchEventSink) offerFlushLive(work *flushLiveWork) {
	s.mu.Lock()
	s.flushLive = work
	s.mu.Unlock()
	s.signalLive()
}

func (s *watchEventSink) takeFlushLive() *flushLiveWork {
	s.mu.Lock()
	defer s.mu.Unlock()
	work := s.flushLive
	s.flushLive = nil
	return work
}

// newWatchPathIndex returns an index without scopes.
func newWatchPathIndex() watchPathIndex {
	return watchPathIndex{scopes: make(map[string]struct{}), ancestors: make(map[string]struct{})}
}

// splitFlushPaths keeps paths overlapping ordered work in the flush batch.
func splitFlushPaths(batch *WatchBatch) WatchBatch {
	if batch.FullSync || batch.LostEvents || batch.StartupCatchup ||
		batch.preparedRecovery != nil || len(batch.lifecycleTokens) > 0 {
		return WatchBatch{}
	}
	index := newWatchPathIndex()
	for _, root := range batch.ReconcileRoots {
		index.add(root)
	}
	for _, rename := range batch.Renames {
		index.add(rename.Path)
	}
	var live, ordered []string
	for _, path := range batch.Paths {
		if index.overlaps(path) {
			ordered = append(ordered, path)
		} else {
			live = append(live, path)
		}
	}
	batch.Paths = ordered
	return WatchBatch{Paths: live}
}

type boundedCounter struct {
	value atomic.Uint32
}

func (c *boundedCounter) Add(delta uint32) {
	for delta > 0 {
		current := c.value.Load()
		if current == math.MaxUint32 {
			return
		}
		remaining := math.MaxUint32 - current
		increment := min(delta, remaining)
		if c.value.CompareAndSwap(current, current+increment) {
			return
		}
	}
}

func (c *boundedCounter) Inc() { c.Add(1) }

func (c *boundedCounter) Load() uint32 { return c.value.Load() }

func newWatchEventSink(maxEntries, maxPathBytes int) *watchEventSink {
	sink := &watchEventSink{wake: make(chan struct{}, 1)}
	sink.pending = sink.newBatch(maxEntries, maxPathBytes)
	sink.ephemeral = sink.newBatch(maxEntries, maxPathBytes)
	sink.retry = sink.newBatch(maxEntries, maxPathBytes)
	sink.ephemeralRetry = sink.newBatch(maxEntries, maxPathBytes)
	return sink
}

// newBatch returns an accumulator whose capacity overflows the sink counts.
func (s *watchEventSink) newBatch(maxEntries, maxPathBytes int) *pendingWatchBatch {
	batch := newPendingWatchBatch(maxEntries, maxPathBytes)
	batch.onOverflow = func(WatchBatchPromotionReason) { s.overflows.Inc() }
	return batch
}

// emptyLike returns an empty accumulator with batch's limits.
func (s *watchEventSink) emptyLike(batch *pendingWatchBatch) *pendingWatchBatch {
	return s.newBatch(batch.maxEntries, batch.maxPathBytes)
}

// bindLivePace installs the classifier for the ephemeral lane. It runs before
// the watcher starts, so native callbacks read isLivePace without the lock.
func (s *watchEventSink) bindLivePace(fn func(root, path string) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.isLivePace = fn
}

func (s *watchEventSink) livePace(root, path string) bool {
	return s.isLivePace != nil && s.isLivePace(root, path)
}

// laneLocked returns the fresh-work accumulator for a change.
func (s *watchEventSink) laneLocked(root, path string) *pendingWatchBatch {
	if s.livePace(root, path) {
		return s.ephemeral
	}
	return s.pending
}

func (s *watchEventSink) TryAccumulate(
	accumulate func(add func(backendEvent) bool) bool,
) bool {
	held := s.emptyLike(s.pending)
	ephemeral := s.emptyLike(s.ephemeral)
	meaningful := accumulate(func(event backendEvent) bool {
		if shouldIgnoreSQLiteWatchEvent(event) {
			return true
		}
		if s.livePace(event.Root, event.Path) {
			ephemeral.AddBackendEvent(event)
			// Held changes later in the delivery still need their own lane.
			return true
		}
		return held.AddBackendEvent(event)
	})
	if held.Empty() && ephemeral.Empty() {
		return true
	}
	if !held.Empty() {
		s.publishHandoff(&s.handoff, held)
	}
	if !ephemeral.Empty() {
		s.publishHandoff(&s.ephemeralHandoff, ephemeral)
	}
	if meaningful {
		s.signal()
	}
	return true
}

func (s *watchEventSink) Add(event backendEvent) {
	if shouldIgnoreSQLiteWatchEvent(event) {
		return
	}
	s.mu.Lock()
	s.absorbHandoff()
	s.laneLocked(event.Root, event.Path).AddBackendEvent(event)
	s.mu.Unlock()
}

func (s *watchEventSink) AddCreatedSubtreePath(path, root string) bool {
	if shouldIgnoreSQLiteWatchPath(path) {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.absorbHandoff()
	return s.laneLocked(root, path).AddCreatedSubtreePath(path, root)
}

// shouldIgnoreSQLiteWatchEvent reports whether event is a SQLite WAL sidecar
// lifecycle event carrying no committed data: any "-shm" WAL index beside an
// existing database file, or any "-wal" file beside an existing database file
// when the WAL is missing, empty, or header-only (<= 32 bytes, no transaction
// frames). Read-only SQLite connections (including AgentsView's own readers
// and helper tools) can create, rewrite, or unlink these sidecars while
// inspecting a quiet database. Real commits append frames (> 32 bytes) to
// "-wal" or checkpoint pages into the main database file.
func shouldIgnoreSQLiteWatchEvent(event backendEvent) bool {
	if event.Path == "" ||
		event.ItemType == backendItemDirectory ||
		event.Lifecycle.valid() ||
		event.Op&(backendOpFullSync|backendOpReconcileRootChange) != 0 {
		return false
	}
	return shouldIgnoreSQLiteWatchPath(event.Path)
}

func shouldIgnoreSQLiteWatchPath(path string) bool {
	clean := filepath.Clean(path)
	if base, ok := strings.CutSuffix(clean, "-shm"); ok {
		if !sqliteWatchBaseFileExists(base) {
			return false
		}
		info, err := os.Stat(clean)
		if err != nil {
			return errors.Is(err, os.ErrNotExist)
		}
		return !info.IsDir()
	}
	if base, ok := strings.CutSuffix(clean, "-wal"); ok {
		if !sqliteWatchBaseFileExists(base) {
			return false
		}
		info, err := os.Stat(clean)
		if err != nil {
			// A missing WAL after reader close or checkpoint carries no
			// uncheckpointed frames (checkpoints write the main DB).
			// Unexpected stat errors fail open so real updates are never lost.
			return errors.Is(err, os.ErrNotExist)
		}
		if info.IsDir() {
			return false
		}
		return !parser.SQLiteWALInfoHasFrames(info)
	}
	return false
}

func sqliteWatchBaseFileExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info != nil && info.Mode().IsRegular()
}

// RetainAuthoritative records a lifecycle-bearing full reconciliation through
// the same lock-free bounded handoff used by native callbacks.
func (s *watchEventSink) RetainAuthoritative(token backendLifecycleToken, reasons WatchSyncReasons) {
	batch := newPendingWatchBatch(s.pending.maxEntries, s.pending.maxPathBytes)
	batch.AddFullSync()
	batch.reasons |= reasons
	batch.AddLifecycle(token)
	batch.immediate = true
	s.publishHandoff(&s.handoff, batch)
	s.signal()
}

func (s *watchEventSink) Empty() bool {
	if s.handoff.Load() != nil || s.ephemeralHandoff.Load() != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pending.Empty() && s.ephemeral.Empty() &&
		s.retry.Empty() && s.ephemeralRetry.Empty()
}

// PendingEmpty reports whether fresh work, excluding retained retries, waits.
func (s *watchEventSink) PendingEmpty() bool {
	if s.handoff.Load() != nil || s.ephemeralHandoff.Load() != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pending.Empty() && s.ephemeral.Empty()
}

func (s *watchEventSink) RetryEmpty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retry.Empty() && s.ephemeralRetry.Empty()
}

// RetryNeedsReconciliation reports whether a retained retry of the ephemeral
// lane, or of either lane unless ephemeralOnly is set, walks whole roots.
func (s *watchEventSink) RetryNeedsReconciliation(ephemeralOnly bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ephemeralRetry.needsReconciliation() ||
		!ephemeralOnly && s.retry.needsReconciliation()
}

func (p *pendingWatchBatch) needsReconciliation() bool {
	return p.fullSync || len(p.roots) > 0
}

// lanes reports which accumulators hold work, including handed-off changes.
func (s *watchEventSink) lanes() watchLanes {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.absorbHandoff()
	return watchLanes{
		held: !s.pending.Empty(), ephemeral: !s.ephemeral.Empty(),
		heldRetry: !s.retry.Empty(), ephemeralRetry: !s.ephemeralRetry.Empty(),
	}
}

// Take drains fresh work from both lanes together with any retained retry.
func (s *watchEventSink) Take(
	agentsForRoot func(string) []string,
) (WatchBatch, bool) {
	return s.take(agentsForRoot, true)
}

// TakePending drains fresh work from both lanes and leaves retained retries
// for their backoff.
func (s *watchEventSink) TakePending(
	agentsForRoot func(string) []string,
) (WatchBatch, bool) {
	return s.take(agentsForRoot, false)
}

func (s *watchEventSink) take(
	agentsForRoot func(string) []string, includeRetry bool,
) (WatchBatch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.liveReleased.held, s.liveReleased.ephemeral = false, false
	s.absorbHandoff()
	// Merge the ephemeral lane before the retries: an ephemeral overflow full
	// sync clears fresh paths, as it did when both lanes shared one accumulator,
	// and must not clear retried paths a full sync may not cover.
	if !s.ephemeral.Empty() {
		s.pending.merge(s.ephemeral)
		s.ephemeral = s.emptyLike(s.ephemeral)
	}
	if includeRetry {
		if !s.retry.Empty() {
			mergeWatchRetry(s.pending, s.retry)
			s.retry = s.emptyLike(s.retry)
		}
		if !s.ephemeralRetry.Empty() {
			mergeWatchRetry(s.pending, s.ephemeralRetry)
			s.ephemeralRetry = s.emptyLike(s.ephemeralRetry)
		}
	}
	return s.pending.TakeWithRootAgents(agentsForRoot)
}

// TakeEphemeral drains the ephemeral lane's fresh work, with its retained retry
// when includeRetry is set. The held lane keeps its work for its own floor.
func (s *watchEventSink) TakeEphemeral(
	agentsForRoot func(string) []string, includeRetry bool,
) (WatchBatch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.liveReleased.ephemeral = false
	s.absorbHandoff()
	if includeRetry && !s.ephemeralRetry.Empty() {
		mergeWatchRetry(s.ephemeral, s.ephemeralRetry)
		s.ephemeralRetry = s.emptyLike(s.ephemeralRetry)
	}
	return s.ephemeral.TakeWithRootAgents(agentsForRoot)
}

// mergeWatchRetry moves a retained retry into fresh work about to dispatch.
func mergeWatchRetry(pending, retry *pendingWatchBatch) {
	if retry.fullSync {
		// merge would clear fresh paths that a full sync may not cover, such
		// as files under an outer root beside an unavailable nested root.
		pending.retainFullSync()
		retry.fullSync = false
	}
	pending.merge(retry)
	// merge carries lostEvents only with a full sync; a scoped retry keeps it too.
	pending.lostEvents = pending.lostEvents || retry.lostEvents
}

// watchPathIndex answers whether a path overlaps an ordered scope without
// comparing every pending path against every scope.
type watchPathIndex struct {
	scopes    map[string]struct{}
	ancestors map[string]struct{}
}

func visitWatchPathPrefixes(path string, visit func(string)) {
	path = filepath.Clean(path)
	if path == "." || path == "" {
		return
	}
	visit(path)
	for i := range len(path) {
		if !changedPathBoundary(path[i]) {
			continue
		}
		prefix := path[:i]
		if i == 0 && path[i] == byte(filepath.Separator) {
			prefix = string(filepath.Separator)
		}
		if prefix != "" && prefix != "." && filepath.Clean(prefix) == prefix {
			visit(prefix)
		}
	}
}

func (index *watchPathIndex) add(path string) {
	path = filepath.Clean(path)
	if path == "." || path == "" {
		return
	}
	index.scopes[path] = struct{}{}
	visitWatchPathPrefixes(path, func(prefix string) { index.ancestors[prefix] = struct{}{} })
}

func (index *watchPathIndex) overlaps(path string) bool {
	path = filepath.Clean(path)
	if _, ok := index.ancestors[path]; ok {
		return true
	}
	found := false
	visitWatchPathPrefixes(path, func(prefix string) {
		if _, ok := index.scopes[prefix]; ok {
			found = true
		}
	})
	return found
}

// indexOrdered adds the scopes that fresh paths must not run ahead of.
func (p *pendingWatchBatch) indexOrdered(index *watchPathIndex) {
	for path := range p.orderedPaths {
		index.add(path)
	}
	for root := range p.roots {
		index.add(root)
	}
	for rename := range p.renames {
		index.add(rename.Path)
	}
	for rename := range p.backendRenames {
		index.add(rename.Path)
	}
}

// orderedIndexLocked indexes both lanes' pending ordered work, because either
// lane's rename or root change can cover the other lane's paths.
func (s *watchEventSink) orderedIndexLocked() *watchPathIndex {
	index := newWatchPathIndex()
	s.pending.indexOrdered(&index)
	s.ephemeral.indexOrdered(&index)
	return &index
}

// independentPaths returns fresh paths outside the pending ordered work. A
// startup catch-up stays whole, so it has none.
func (p *pendingWatchBatch) independentPaths(ordered *watchPathIndex) []string {
	if p.startupCatchup {
		return nil
	}
	var paths []string
	for path := range p.paths {
		if !ordered.overlaps(path) {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return paths
}

// independentLanes reports which lanes hold independent fresh paths, which can
// run now. With skipReleased, it leaves out lanes whose paths the running pass
// may already take.
func (s *watchEventSink) independentLanes(skipReleased bool) watchLanes {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.absorbHandoff()
	ordered := s.orderedIndexLocked()
	return watchLanes{
		held: (!skipReleased || !s.liveReleased.held) &&
			len(s.pending.independentPaths(ordered)) > 0,
		ephemeral: (!skipReleased || !s.liveReleased.ephemeral) &&
			len(s.ephemeral.independentPaths(ordered)) > 0,
	}
}

// TakePathsOnly drains both lanes' independent fresh paths.
func (s *watchEventSink) TakePathsOnly() (WatchBatch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.takePathsOnlyLocked(true, true)
}

// TakeEphemeralPathsOnly drains the ephemeral lane's independent fresh paths.
func (s *watchEventSink) TakeEphemeralPathsOnly() (WatchBatch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.takePathsOnlyLocked(false, true)
}

func (s *watchEventSink) takePathsOnlyLocked(held, ephemeral bool) (WatchBatch, bool) {
	s.absorbHandoff()
	ordered := s.orderedIndexLocked()
	var paths []string
	if held {
		s.liveReleased.held = false
		paths = append(paths, s.pending.takeIndependentPaths(ordered)...)
	}
	if ephemeral {
		s.liveReleased.ephemeral = false
		paths = append(paths, s.ephemeral.takeIndependentPaths(ordered)...)
	}
	if len(paths) == 0 {
		return WatchBatch{}, false
	}
	slices.Sort(paths)
	return WatchBatch{Paths: slices.Compact(paths)}, true
}

func (p *pendingWatchBatch) takeIndependentPaths(ordered *watchPathIndex) []string {
	paths := p.independentPaths(ordered)
	if len(paths) == 0 {
		return nil
	}
	for _, path := range paths {
		delete(p.paths, path)
	}
	// Rebuild the unique-string budget for the ordered work left behind.
	clear(p.strings)
	p.pathBytes = 0
	for path := range p.paths {
		p.retainStrings(path)
	}
	for root := range p.roots {
		p.retainStrings(root)
	}
	for rename := range p.renames {
		p.retainStrings(rename.Path, rename.Root, rename.Agent)
	}
	for rename := range p.backendRenames {
		p.retainStrings(rename.Path, rename.Root)
	}
	if p.Empty() {
		p.immediate = false
		p.preparedRecovery = nil
	}
	return paths
}

// RetainRetry keeps failed work in a retry slot until its backoff expires.
// Failed work under ephemeral-source roots waits in the ephemeral lane's slot.
func (s *watchEventSink) RetainRetry(retry WatchBatch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.absorbHandoff()
	held, ephemeral := s.splitRetry(retry)
	if !watchBatchHasWork(ephemeral) {
		retainWatchRetry(s.retry, held)
		return
	}
	retainWatchRetry(s.ephemeralRetry, ephemeral)
	if watchBatchHasWork(held) {
		retainWatchRetry(s.retry, held)
	}
}

// splitRetry separates a failed batch's ephemeral-lane work from the rest. A
// full sync stays whole. So does a retry with work in both lanes that carries
// lifecycle tokens or the startup catch-up, because either one completes only
// once all the work it was retained with has succeeded.
func (s *watchEventSink) splitRetry(retry WatchBatch) (held, ephemeral WatchBatch) {
	if retry.FullSync || s.isLivePace == nil {
		return retry, WatchBatch{}
	}
	for _, path := range retry.Paths {
		if s.livePace("", path) {
			ephemeral.Paths = append(ephemeral.Paths, path)
		} else {
			held.Paths = append(held.Paths, path)
		}
	}
	for _, root := range retry.ReconcileRoots {
		if s.livePace(root, root) {
			ephemeral.ReconcileRoots = append(ephemeral.ReconcileRoots, root)
		} else {
			held.ReconcileRoots = append(held.ReconcileRoots, root)
		}
	}
	switch {
	case !watchBatchHasWork(ephemeral):
		return retry, WatchBatch{}
	case !watchBatchHasWork(held):
		return WatchBatch{}, retry
	case len(retry.lifecycleTokens) > 0 || retry.StartupCatchup:
		return retry, WatchBatch{}
	}
	held.LostEvents, ephemeral.LostEvents = retry.LostEvents, retry.LostEvents
	held.Reasons, ephemeral.Reasons = retry.Reasons, retry.Reasons
	// Only the engine that prepared recovery may reuse it; the ephemeral part
	// prepares its own.
	held.preparedRecovery = retry.preparedRecovery
	return held, ephemeral
}

func watchBatchHasWork(batch WatchBatch) bool {
	return batch.FullSync || len(batch.Paths) > 0 || len(batch.ReconcileRoots) > 0
}

func (s *watchEventSink) RetainRetryImmediate(retry WatchBatch) {
	s.mu.Lock()
	s.absorbHandoff()
	retainWatchRetry(s.pending, retry)
	for _, path := range retry.Paths {
		if _, ok := s.pending.paths[path]; ok {
			s.pending.orderedPaths[path] = struct{}{}
		}
	}
	s.pending.immediate = true
	s.mu.Unlock()
	s.signal()
}

func (s *watchEventSink) MarkImmediate() {
	s.mu.Lock()
	s.absorbHandoff()
	if !s.pending.Empty() {
		for path := range s.pending.paths {
			s.pending.orderedPaths[path] = struct{}{}
		}
		s.pending.immediate = true
	}
	s.mu.Unlock()
}

func (s *watchEventSink) publishHandoff(
	handoff *atomic.Pointer[pendingWatchBatch], batch *pendingWatchBatch,
) {
	for {
		current := handoff.Load()
		if current == nil {
			if handoff.CompareAndSwap(nil, batch) {
				return
			}
			continue
		}

		merged := newPendingWatchBatch(current.maxEntries, current.maxPathBytes)
		merged.merge(current)
		merged.merge(batch)
		capacityOverflow := !current.fullSync && !batch.fullSync && merged.fullSync
		if handoff.CompareAndSwap(current, merged) {
			if capacityOverflow {
				s.overflows.Inc()
			}
			return
		}
	}
}

// absorbHandoff runs only while mu is held. Native callbacks never acquire mu:
// they publish one independently bounded accumulator and return immediately.
func (s *watchEventSink) absorbHandoff() bool {
	absorbed := false
	if batch := s.handoff.Swap(nil); batch != nil {
		s.pending.merge(batch)
		absorbed = true
	}
	if batch := s.ephemeralHandoff.Swap(nil); batch != nil {
		s.ephemeral.merge(batch)
		absorbed = true
	}
	return absorbed
}

func (s *watchEventSink) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *watchEventSink) immediatePending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.absorbHandoff()
	return s.pending.immediate && !s.pending.Empty()
}

// Watcher schedules backend changes into serialized callbacks with short-burst
// batching and a dispatch floor.
type Watcher struct {
	onChange           WatchCallback
	livePathHandoffs   bool
	onCoverageDegraded func([]string) error
	onPollingRequired  func(PollingObligation) error
	callbackCtx        context.Context
	callbackCancel     context.CancelFunc
	backend            watchBackend
	eventSink          *watchEventSink
	batchDelay         time.Duration
	minInterval        time.Duration
	intervalOverride   *IntervalOverride
	liveInterval       time.Duration
	maxEntries         int
	dispatchEnabled    atomic.Bool
	dispatchMu         sync.Mutex
	rootAgentsMu       sync.RWMutex
	rootAgents         map[string][]string
	// rootScopes retains the full WatchScope set per physical root path,
	// including scopes with empty Agent strings. The start-failure path uses
	// this to emit PollingScope{Root: scope.SyncDir} rather than the physical
	// path, so the coordinator's overlap check can match the configured dir.
	rootScopes          map[string][]WatchScope
	livePaceRoots       map[string]bool
	registeredSyncRoots []string
	stopping            bool
	lifecycleMu         sync.Mutex
	lifecycle           watcherLifecycle
	startErr            error
	stop                chan struct{}
	done                chan struct{}
	flushRequests       chan flushRequest
	backendStopOnce     sync.Once
	doneOnce            sync.Once
}

// completeRootPlanBackend owns lifecycle coverage for roots that may not
// exist yet. Portable backends continue using Watcher's per-root fallback.
type completeRootPlanBackend interface {
	RegisterRoots([]WatchRoot, int) []RecursiveWatchResult
}

type watcherLifecycle uint8

const (
	watcherNew watcherLifecycle = iota
	watcherCollecting
	watcherDispatching
	watcherStopped
)

// NewWatcher creates a file watcher that uses delay for both batching and the
// minimum interval between callbacks.
func NewWatcher(delay time.Duration, onChange func(batch WatchBatch), excludes []string) (*Watcher, error) {
	return NewWatcherWithInterval(delay, delay, onChange, excludes)
}

// NewWatcherWithInterval creates a file watcher with separate batching and
// minimum callback intervals.
func NewWatcherWithInterval(
	batchDelay, minInterval time.Duration,
	onChange func(batch WatchBatch), excludes []string,
) (*Watcher, error) {
	return newWatcherWithLimits(
		batchDelay,
		minInterval,
		onChange,
		excludes,
		defaultWatchBatchMaxEntries,
		defaultWatchBatchMaxPathBytes,
	)
}

// NewWatcherWithCallback creates a watcher whose serialized callback reports
// whether an authoritative reconciliation succeeded. Failed reconciliation
// markers remain pending for a later callback attempt.
func NewWatcherWithCallback(
	batchDelay, minInterval time.Duration,
	onChange WatchCallback, excludes []string, options WatcherOptions,
) (*Watcher, error) {
	backend, err := newWatchBackend(excludes)
	if err != nil {
		return nil, err
	}
	return newWatcherWithBackendOptions(
		batchDelay, minInterval, onChange, backend,
		defaultWatchBatchMaxEntries, defaultWatchBatchMaxPathBytes,
		options,
	)
}

func newWatcherWithLimits(
	batchDelay, minInterval time.Duration,
	onChange func(batch WatchBatch), excludes []string,
	maxEntries, maxPathBytes int,
) (*Watcher, error) {
	if onChange == nil {
		return nil, fmt.Errorf("onChange callback is nil: %w", os.ErrInvalid)
	}

	backend, err := newWatchBackend(excludes)
	if err != nil {
		return nil, err
	}
	return newWatcherWithBackend(
		batchDelay,
		minInterval,
		func(_ context.Context, batch WatchBatch) error {
			for _, rename := range batch.Renames {
				if !slices.Contains(batch.Paths, rename.Path) {
					batch.Paths = append(batch.Paths, rename.Path)
				}
			}
			slices.Sort(batch.Paths)
			onChange(batch)
			return nil
		},
		backend,
		maxEntries,
		maxPathBytes,
	)
}

func newWatcherWithBackend(
	batchDelay, minInterval time.Duration,
	onChange WatchCallback, backend watchBackend,
	maxEntries, maxPathBytes int,
) (*Watcher, error) {
	return newWatcherWithBackendOptions(
		batchDelay, minInterval, onChange, backend, maxEntries, maxPathBytes,
		WatcherOptions{},
	)
}

func newWatcherWithBackendOptions(
	batchDelay, minInterval time.Duration,
	onChange WatchCallback, backend watchBackend,
	maxEntries, maxPathBytes int,
	options WatcherOptions,
) (*Watcher, error) {
	if onChange == nil {
		return nil, fmt.Errorf("onChange callback is nil: %w", os.ErrInvalid)
	}
	if backend == nil {
		return nil, fmt.Errorf("watch backend is nil: %w", os.ErrInvalid)
	}

	callbackCtx, callbackCancel := context.WithCancel(context.Background())
	w := &Watcher{
		onChange:           onChange,
		livePathHandoffs:   options.LivePathHandoffs,
		onCoverageDegraded: options.OnCoverageDegraded,
		onPollingRequired:  options.OnPollingRequired,
		callbackCtx:        callbackCtx,
		callbackCancel:     callbackCancel,
		backend:            backend,
		eventSink:          newWatchEventSink(maxEntries, maxPathBytes),
		batchDelay:         batchDelay,
		minInterval:        minInterval,
		intervalOverride:   options.MinIntervalOverride,
		liveInterval:       options.LiveInterval,
		maxEntries:         maxEntries,
		rootAgents:         make(map[string][]string),
		rootScopes:         make(map[string][]WatchScope),
		livePaceRoots:      make(map[string]bool),
		stop:               make(chan struct{}),
		done:               make(chan struct{}),
		flushRequests:      make(chan flushRequest),
	}
	w.eventSink.bindLivePace(w.isLivePaceEvent)
	if direct, ok := backend.(directEventBackend); ok {
		direct.bindEventSink(w.eventSink)
	}
	if degraded, ok := backend.(coverageDegradationBackend); ok {
		degraded.bindCoverageDegraded(options.OnCoverageDegraded)
	}
	if ownership, ok := backend.(pollingOwnershipBackend); ok {
		ownership.bindPollingOwnership(
			options.OnPollingRequired, options.OnPollingReleased,
		)
	}
	if loss, ok := backend.(nativeEventLossBackend); ok {
		loss.bindNativeEventsLost(options.OnNativeEventsLost)
	}
	return w, nil
}

// SetRootAgents records the exact configured agents that own a logical watch
// root. It must be called before Start for roots whose rename events need
// indexed descendant classification.
func (w *Watcher) SetRootAgents(root string, agents []string) {
	w.rootAgentsMu.Lock()
	defer w.rootAgentsMu.Unlock()
	owners := append([]string(nil), agents...)
	slices.Sort(owners)
	owners = slices.Compact(owners)
	w.rootAgents[filepath.Clean(root)] = owners
}

func (w *Watcher) agentsForRoot(root string) []string {
	w.rootAgentsMu.RLock()
	defer w.rootAgentsMu.RUnlock()
	return append([]string(nil), w.rootAgents[filepath.Clean(root)]...)
}

// setRootScopes records the complete WatchScope set for a physical root,
// including scopes with empty Agent strings. It is called from RegisterRoots
// alongside SetRootAgents so the start-failure emission can use scope.SyncDir
// rather than the physical path.
func (w *Watcher) setRootScopes(root string, scopes []WatchScope) {
	w.rootAgentsMu.Lock()
	defer w.rootAgentsMu.Unlock()
	stored := append([]WatchScope(nil), scopes...)
	w.rootScopes[filepath.Clean(root)] = stored
}

func (w *Watcher) setRootLivePace(root string, livePace bool) {
	if !livePace || root == "" {
		return
	}
	w.rootAgentsMu.Lock()
	defer w.rootAgentsMu.Unlock()
	w.livePaceRoots[filepath.Clean(root)] = true
}

func (w *Watcher) isLivePaceEvent(root, path string) bool {
	if path != "" && strings.HasSuffix(path, "-shm") {
		return false
	}
	w.rootAgentsMu.RLock()
	defer w.rootAgentsMu.RUnlock()
	if len(w.livePaceRoots) == 0 {
		return false
	}
	if root != "" && w.livePaceRoots[filepath.Clean(root)] {
		return true
	}
	if path == "" {
		return false
	}
	cleanPath := filepath.Clean(path)
	if w.livePaceRoots[cleanPath] {
		return true
	}
	for lpRoot := range w.livePaceRoots {
		prefix := lpRoot
		if !strings.HasSuffix(prefix, string(filepath.Separator)) {
			prefix += string(filepath.Separator)
		}
		if strings.HasPrefix(cleanPath, prefix) {
			return true
		}
	}
	return false
}

// WatchRecursive walks a directory tree and adds all
// subdirectories to the watch list. Returns the number
// of directories watched and unwatched (failed to add).
func (w *Watcher) WatchRecursive(root string) (watched int, unwatched int, err error) {
	result := w.WatchRecursiveBudgeted(root, math.MaxInt)
	return result.Watched, result.Unwatched, result.Err
}

// WatchRecursiveBudgeted walks a directory tree and adds at most
// budget subdirectories to the watch list. The walk stops as soon
// as the budget is exhausted or fsnotify reports resource
// exhaustion, so the caller can degrade the rest of the tree to
// polling without continuing to traverse it.
func (w *Watcher) WatchRecursiveBudgeted(root string, budget int) RecursiveWatchResult {
	return w.backend.AddRecursive(root, budget)
}

// WatchShallow adds only the root directory to the watch list,
// without recursing into subdirectories. Use this for directories
// with many subdirectories where periodic sync handles changes.
// Returns true if the directory was successfully watched.
func (w *Watcher) WatchShallow(root string) bool {
	return w.backend.AddShallow(root) == nil
}

// Start begins processing file events and dispatching callbacks. Callers that
// need to cover a startup scan use StartCollecting followed by OpenDispatch.
func (w *Watcher) Start() error {
	return w.start(true)
}

// StartCollecting begins draining the native backend into the bounded event
// sink without invoking callbacks.
func (w *Watcher) StartCollecting() error {
	return w.start(false)
}

func (w *Watcher) start(openDispatch bool) error {
	w.lifecycleMu.Lock()

	if w.lifecycle == watcherCollecting && openDispatch {
		w.lifecycle = watcherDispatching
		w.dispatchEnabled.Store(true)
		w.lifecycleMu.Unlock()
		w.eventSink.signal()
		return nil
	}
	if w.lifecycle != watcherNew {
		err := w.startErr
		w.lifecycleMu.Unlock()
		return err
	}

	backendErr := w.backend.Start()
	if backendErr != nil {
		w.lifecycle = watcherStopped
		w.beginStopping()
		w.stopBackend()
		w.finish()

		// Snapshot the callback obligations under the lock so the external
		// callbacks run after lifecycleMu is released. A callback that calls
		// w.Stop(), w.Start(), or w.OpenDispatch() must be able to re-acquire
		// lifecycleMu without deadlocking.
		//
		// Lock order: lifecycleMu → rootAgentsMu.RLock is safe; rootAgentsMu
		// is never acquired while lifecycleMu is held by other callers.
		type startFailureEntry struct {
			path   string
			scopes []WatchScope
		}
		var obligations []PollingObligation
		var fallbackRoots []string
		if w.onPollingRequired != nil {
			// Backend start failed while onPollingRequired is set. The
			// caller's pre-start obligations (watchPollingObligations) only
			// cover roots with known problems; cleanly-registered roots have
			// none and would otherwise go dark. Emit one obligation per
			// registered root so native-backend failure never silently drops
			// clean roots.
			//
			// Use the full WatchScope set from rootScopes (not just agent
			// names from rootAgents) so each scope's SyncDir becomes the
			// PollingScope Root. The physical path is used only for the
			// obligation Key and Probe; when the two differ (the common case
			// for nested provider roots), using the physical path would leave
			// the configured dir with no authoritative polling coverage.
			//
			// Preserve the invariant that a root whose scopes genuinely have
			// no agent still gets one empty-agent scope so coverage is never
			// silently dropped, but do NOT synthesise an extra empty-agent
			// scope for a root that already has named scopes.
			w.rootAgentsMu.RLock()
			entries := make([]startFailureEntry, 0, len(w.rootScopes))
			for path, scopes := range w.rootScopes {
				entries = append(entries, startFailureEntry{
					path:   path,
					scopes: append([]WatchScope(nil), scopes...),
				})
			}
			w.rootAgentsMu.RUnlock()
			for _, e := range entries {
				var pollScopes []PollingScope
				for _, scope := range e.scopes {
					root := scope.SyncDir
					if root == "" {
						root = e.path
					}
					pollScopes = append(pollScopes, PollingScope{
						Agent: scope.Agent,
						Root:  root,
					})
				}
				if len(pollScopes) == 0 {
					// No scopes at all: emit a synthetic empty-agent scope so
					// this root is not silently dropped by the coordinator.
					pollScopes = []PollingScope{{Root: e.path}}
				}
				obligations = append(obligations, PollingObligation{
					Key:    "startfailure:" + e.path,
					Scopes: pollScopes,
					Probe:  e.path,
				})
			}
		} else if w.onCoverageDegraded != nil && len(w.registeredSyncRoots) > 0 {
			fallbackRoots = append([]string(nil), w.registeredSyncRoots...)
		}

		// Set startErr to a preliminary value before releasing lifecycleMu so
		// any concurrent Start()/Stop() call observes failure and returns a
		// non-nil error rather than seeing a nil startErr.
		prelimErr := fmt.Errorf("starting %s backend: %w", w.backend.Name(), backendErr)
		w.startErr = prelimErr
		log.Printf("watcher: %v", prelimErr)
		w.lifecycleMu.Unlock()

		// Invoke all external callbacks after releasing lifecycleMu.
		var callbackErr error
		for _, ob := range obligations {
			callbackErr = errors.Join(callbackErr, w.onPollingRequired(ob))
		}
		if len(fallbackRoots) > 0 {
			callbackErr = errors.Join(callbackErr, w.onCoverageDegraded(fallbackRoots))
		}

		if callbackErr == nil {
			return prelimErr
		}
		// Incorporate callback errors into the final startErr so callers that
		// retry Start() see the complete failure reason.
		finalErr := fmt.Errorf("starting %s backend: %w",
			w.backend.Name(), errors.Join(backendErr, callbackErr))
		w.lifecycleMu.Lock()
		w.startErr = finalErr
		w.lifecycleMu.Unlock()
		return finalErr
	}

	w.lifecycle = watcherCollecting
	go w.loop()
	if openDispatch {
		w.lifecycle = watcherDispatching
		w.dispatchEnabled.Store(true)
	}
	w.lifecycleMu.Unlock()
	return nil
}

// QueueRetryBatch enqueues a retry batch into the watcher's event sink
// through the same retention path a failed callback uses, preserving the
// batch's LostEvents value: an ordinary queued full sync must not clear
// freshness caches the way a watcher-overflow full sync does. During
// collecting mode the batch dispatches when OpenDispatch fires; afterwards it
// dispatches like any backend event and follows the callback retry machinery
// on failure. The daemon uses it to hand a failed startup gap reconciliation
// to the watcher instead of leaving the affected roots undiscovered until an
// unrelated event, manual sync, or audit.
func (w *Watcher) QueueRetryBatch(batch WatchBatch) {
	if !batch.FullSync && len(batch.ReconcileRoots) == 0 &&
		len(batch.Paths) == 0 {
		return
	}
	w.eventSink.RetainRetryImmediate(batch)
}

// OpenDispatch transitions a collecting watcher to callback dispatch. It is
// idempotent and has no effect after Stop.
func (w *Watcher) OpenDispatch() {
	w.lifecycleMu.Lock()
	defer w.lifecycleMu.Unlock()
	if w.lifecycle != watcherCollecting {
		return
	}
	w.lifecycle = watcherDispatching
	w.dispatchEnabled.Store(true)
	w.eventSink.MarkImmediate()
	w.eventSink.signal()
}

// PauseDispatch returns a dispatching watcher to collecting. Changes keep
// accumulating under the usual bounds, a callback already running finishes,
// and nothing new is delivered until OpenDispatch. A paused watcher starts no
// timers, so it costs nothing beyond receiving events.
func (w *Watcher) PauseDispatch() {
	w.lifecycleMu.Lock()
	defer w.lifecycleMu.Unlock()
	if w.lifecycle != watcherDispatching {
		return
	}
	w.lifecycle = watcherCollecting
	w.dispatchEnabled.Store(false)
}

// flushRequest asks the dispatch loop to sync its fresh work now. With
// includeRetry, the retained retry goes with it instead of waiting out its
// backoff.
type flushRequest struct {
	result       chan error
	includeRetry bool
}

// FlushPending waits for the current callback and a snapshot of fresh work,
// including backend deliveries already ready when the request is handled.
// The dispatch loop owns both callbacks; retained retries keep their backoff.
func (w *Watcher) FlushPending(ctx context.Context) error {
	return w.flush(ctx, false)
}

// FlushPendingAndRetry is FlushPending for a caller that asked for a sync
// now: work that failed and waits for its retry is synced too.
func (w *Watcher) FlushPendingAndRetry(ctx context.Context) error {
	return w.flush(ctx, true)
}

func (w *Watcher) flush(ctx context.Context, includeRetry bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !w.dispatchEnabled.Load() {
		return errors.New("watcher dispatch is not open")
	}
	result := make(chan error, 1)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return os.ErrClosed
	case w.flushRequests <- flushRequest{result: result, includeRetry: includeRetry}:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return os.ErrClosed
	case err := <-result:
		return err
	}
}

// Stop stops the watcher and waits for it to finish.
func (w *Watcher) Stop() {
	w.lifecycleMu.Lock()
	if w.lifecycle == watcherStopped {
		done := w.done
		w.lifecycleMu.Unlock()
		<-done
		return
	}
	wasRunning := w.lifecycle == watcherCollecting ||
		w.lifecycle == watcherDispatching
	w.lifecycle = watcherStopped
	w.dispatchEnabled.Store(false)
	w.beginStopping()
	w.stopBackend()
	if !wasRunning {
		w.finish()
	}
	done := w.done
	w.lifecycleMu.Unlock()
	<-done
}

func (w *Watcher) beginStopping() {
	w.dispatchMu.Lock()
	defer w.dispatchMu.Unlock()
	if w.stopping {
		return
	}
	w.stopping = true
	// Publish shutdown before cancellation can release the worker and let a
	// queued flush complete as if the watcher were still running.
	close(w.stop)
	w.callbackCancel()
}

func (w *Watcher) stopBackend() {
	w.backendStopOnce.Do(w.backend.Stop)
}

func (w *Watcher) finish() {
	w.doneOnce.Do(func() { close(w.done) })
}

// liveHandoffOpen reports whether independent paths may pass a running callback.
func (w *Watcher) liveHandoffOpen(callbackBusy bool) bool {
	return w.livePathHandoffs && callbackBusy
}

// liveCtx lets a callback's engine take pending paths when no slot is free.
func (w *Watcher) liveCtx() context.Context {
	if !w.livePathHandoffs {
		return w.callbackCtx
	}
	return context.WithValue(w.callbackCtx, liveInboxKey{}, w.eventSink)
}

func (w *Watcher) loop() {
	type callbackResult struct {
		batch     WatchBatch
		startedAt time.Time
		err       error
		secondary bool
		retry     bool
		// ephemeral marks a callback that carried only the ephemeral lane.
		ephemeral bool
	}
	callbackDone := make(chan callbackResult, 1+maxLivePathHandoffs)
	var worker sync.WaitGroup
	// lastDispatch is when any callback last started; lastHeldDispatch is when
	// one last carried the held lane. Ephemeral-only dispatches leave the held
	// floor be, so steady ephemeral work cannot starve held work.
	var lastDispatch, lastHeldDispatch time.Time
	recordDispatch := func(at time.Time, ephemeral bool) {
		lastDispatch = later(lastDispatch, at)
		if !ephemeral {
			lastHeldDispatch = later(lastHeldDispatch, at)
		}
	}
	startCallback := func(batch WatchBatch, secondary, retry, ephemeral bool) {
		startedAt := time.Now()
		recordDispatch(startedAt, ephemeral)
		worker.Go(func() {
			if batch.FullSync {
				log.Printf(
					"watcher: authoritative full sync requested (pending overflows=%d lost_events=%t reasons=%s)",
					w.eventSink.overflows.Load(), batch.LostEvents, batch.reconciliationReasons(),
				)
			} else {
				log.Printf("watcher: %d file(s) changed, triggering sync", len(batch.Paths))
			}
			err := w.onChange(w.liveCtx(), batch)
			select {
			case callbackDone <- callbackResult{
				batch: batch, startedAt: startedAt, err: err,
				secondary: secondary, retry: retry, ephemeral: ephemeral,
			}:
			case <-w.stop:
			}
		})
	}

	// firstPendingAt and firstEphemeralAt are when the held and ephemeral
	// lanes' oldest fresh work arrived.
	var firstPendingAt, firstEphemeralAt time.Time
	// firstLiveHeldAt and firstLiveEphemeralAt are when each lane first had
	// independent paths that could pass the running callback.
	var firstLiveHeldAt, firstLiveEphemeralAt time.Time
	pendingDelay := w.batchDelay
	consecutiveFailures := 0
	var timer *time.Timer
	var timerC <-chan time.Time
	callbackBusy := false
	liveBusy := 0
	// retryDueAt gates the sink's retained retry; fresh work keeps its own delay.
	var retryDueAt time.Time
	// retrySplitPending and ephemeralSplitPending are set once a batch of paths
	// has gone ahead of the due retry, so the retry goes next.
	retrySplitPending, ephemeralSplitPending := false, false
	immediatePending := false
	var flush chan error
	var flushDrainDone <-chan error
	// flushRetry marks a flush batch that carries the retained retry.
	flushRetry := false
	minInterval := w.minInterval
	var intervalChanged <-chan struct{}
	refreshInterval := func() {
		if w.intervalOverride == nil {
			return
		}
		var override time.Duration
		override, intervalChanged = w.intervalOverride.Current()
		minInterval = effectiveInterval(w.minInterval, override)
		if override > 0 && w.liveInterval > 0 {
			minInterval = min(minInterval, w.liveInterval)
		}
	}
	refreshInterval()
	var flushBatch WatchBatch
	var flushHasBatch bool
	var flushErr error
	flushStarted := false

	stopTimer := func() {
		if timer != nil {
			timer.Stop()
		}
		timer = nil
		timerC = nil
	}
	defer func() {
		stopTimer()
		worker.Wait()
		w.finish()
	}()

	laneTimes := func() watchLaneTimes {
		liveInterval := minInterval
		if w.liveInterval > 0 {
			liveInterval = min(minInterval, w.liveInterval)
		}
		return watchLaneTimes{
			heldSince: firstPendingAt, ephemeralSince: firstEphemeralAt,
			delay: pendingDelay, retryDue: retryDueAt,
			lastDispatch: lastDispatch, lastHeldDispatch: lastHeldDispatch,
			heldInterval: minInterval, liveInterval: liveInterval,
		}
	}
	// deadlines reports when each lane may dispatch. While a callback runs, it
	// covers only the independent paths that may pass it. Those are
	// watcher-triggered syncs too, so they wait out the same intervals.
	deadlines := func() (held, ephemeral time.Time) {
		times := laneTimes()
		if !callbackBusy && liveBusy == 0 {
			firstLiveHeldAt, firstLiveEphemeralAt = time.Time{}, time.Time{}
			return watchLaneDeadlines(w.eventSink.lanes(), times)
		}
		if !w.liveHandoffOpen(callbackBusy) {
			firstLiveHeldAt, firstLiveEphemeralAt = time.Time{}, time.Time{}
			return time.Time{}, time.Time{}
		}
		// A released lane waits for the running pass, not for a callback slot.
		lanes := w.eventSink.independentLanes(liveBusy >= maxLivePathHandoffs)
		firstLiveHeldAt = laneSince(firstLiveHeldAt, lanes.held)
		firstLiveEphemeralAt = laneSince(firstLiveEphemeralAt, lanes.ephemeral)
		times.heldSince, times.ephemeralSince = firstLiveHeldAt, firstLiveEphemeralAt
		times.delay = w.batchDelay
		return watchLaneDeadlines(lanes, times)
	}

	schedule := func() {
		if !w.dispatchEnabled.Load() || timerC != nil || flush != nil {
			return
		}
		deadline, ephemeral := deadlines()
		if deadline.IsZero() || (!ephemeral.IsZero() && ephemeral.Before(deadline)) {
			deadline = ephemeral
		}
		if deadline.IsZero() {
			return
		}
		timer = time.NewTimer(time.Until(deadline))
		timerC = timer.C
	}

	// settlePathsOnly forgets the arrival time of each lane that a paths-only
	// take left empty. Ordered work left behind keeps its place.
	settlePathsOnly := func() {
		lanes := w.eventSink.lanes()
		if !lanes.held {
			firstPendingAt = time.Time{}
		}
		if !lanes.ephemeral {
			firstEphemeralAt = time.Time{}
		}
		if !lanes.held && !lanes.ephemeral {
			pendingDelay = w.batchDelay
			immediatePending = false
		}
	}

	// dispatchLive hands due independent paths past the running callback.
	dispatchLive := func(ephemeralOnly bool) {
		firstLiveEphemeralAt = time.Time{}
		if !ephemeralOnly {
			firstLiveHeldAt = time.Time{}
		}
		if liveBusy >= maxLivePathHandoffs {
			// Every callback slot is busy. Let the pass holding the engine
			// lock take the pending paths once its running reads finish.
			if w.eventSink.releaseLanes(ephemeralOnly) {
				recordDispatch(time.Now(), ephemeralOnly)
			}
			return
		}
		take := w.eventSink.TakePathsOnly
		if ephemeralOnly {
			take = w.eventSink.TakeEphemeralPathsOnly
		}
		batch, ok := take()
		if !ok {
			return
		}
		settlePathsOnly()
		liveBusy++
		startCallback(batch, true, false, ephemeralOnly)
	}

	// dispatchLanes starts the primary callback with the due work: the
	// ephemeral lane alone, or both lanes together.
	dispatchLanes := func(now time.Time, lanes watchLanes, ephemeralOnly bool) {
		immediate := !ephemeralOnly && w.eventSink.immediatePending()
		// Urgent work carries any retained retry with it, as before the split.
		includeRetry := !now.Before(retryDueAt) || immediate
		retryWaiting := lanes.ephemeralRetry || !ephemeralOnly && lanes.heldRetry
		splitPending := &retrySplitPending
		if ephemeralOnly {
			splitPending = &ephemeralSplitPending
		}
		var batch WatchBatch
		ok, pathsOnly := false, false
		// ephemeralBatch marks a batch without held work, which leaves the held
		// floor be.
		ephemeralBatch := ephemeralOnly
		// Let one fresh batch go first, then give the retry a turn even under steady writes.
		if includeRetry && retryWaiting && !*splitPending && !immediate &&
			(ephemeralOnly || !immediatePending) &&
			w.eventSink.RetryNeedsReconciliation(ephemeralOnly) {
			take := w.eventSink.TakePathsOnly
			if ephemeralOnly || !w.eventSink.independentLanes(false).held {
				take = w.eventSink.TakeEphemeralPathsOnly
				ephemeralBatch = true
			}
			batch, pathsOnly = take()
			ok = pathsOnly
		}
		switch {
		case pathsOnly:
			*splitPending = true
			settlePathsOnly()
		case ephemeralOnly:
			if batch, ok = w.eventSink.TakeEphemeral(w.agentsForRoot, includeRetry); ok {
				firstEphemeralAt = time.Time{}
			}
		default:
			ephemeralBatch = false
			take := w.eventSink.TakePending
			if includeRetry {
				take = w.eventSink.Take
			}
			if batch, ok = take(w.agentsForRoot); ok {
				firstPendingAt, firstEphemeralAt = time.Time{}, time.Time{}
				pendingDelay = w.batchDelay
				immediatePending = false
			}
		}
		if !ok {
			return
		}
		dispatchedRetry := includeRetry && retryWaiting && !pathsOnly
		if dispatchedRetry {
			ephemeralSplitPending = false
			if !ephemeralOnly {
				retrySplitPending = false
			}
		}
		// An ephemeral-only batch leaves the held retry waiting, so its success
		// does not end that retry's failure streak.
		dispatchedRetry = dispatchedRetry && (!ephemeralOnly || !lanes.heldRetry)
		callbackBusy = true
		startCallback(batch, false, dispatchedRetry, ephemeralBatch)
	}

	dispatch := func() bool {
		if !w.dispatchEnabled.Load() || w.eventSink.Empty() || flush != nil {
			return true
		}
		w.dispatchMu.Lock()
		defer w.dispatchMu.Unlock()
		if w.stopping {
			return false
		}
		running := callbackBusy || liveBusy > 0
		lanes := w.eventSink.lanes()
		held, ephemeral := deadlines()
		now := time.Now()
		heldDue := !held.IsZero() && !now.Before(held)
		if heldDue || !ephemeral.IsZero() && !now.Before(ephemeral) {
			if running {
				dispatchLive(!heldDue)
			} else {
				dispatchLanes(now, lanes, !heldDue)
			}
		}
		// The other lane may be due later, or its paths may pass the callback.
		schedule()
		return true
	}

	for {
		if flush != nil && !callbackBusy && liveBusy == 0 && flushDrainDone == nil {
			if flushStarted || !flushHasBatch {
				flush <- flushErr
				flush, flushErr = nil, nil
				flushStarted = false
				schedule()
			} else {
				w.dispatchMu.Lock()
				if w.stopping {
					w.dispatchMu.Unlock()
					return
				}
				callbackBusy, flushStarted = true, true
				startCallback(flushBatch, false, flushRetry, false)
				w.dispatchMu.Unlock()
			}
		}
		requests := w.flushRequests
		if flush != nil {
			requests = nil
		}
		// Give shutdown priority over ready event and timer channels. Pending
		// changes are recovered by the next startup sync.
		select {
		case <-w.stop:
			return
		default:
		}
		select {
		case <-w.stop:
			return

		case request := <-requests:
			flush = request.result
			stopTimer()
			// A ready backend send can lose the select to this request. Include
			// the buffered snapshot, or one waiting unbuffered sender, before
			// taking the sink. Later deliveries must not extend the handoff.
			events := w.backend.Events()
		drainReady:
			for range max(1, len(events)) {
				select {
				case event, ok := <-events:
					if !ok {
						return
					}
					if event.Op != backendOpUnknown &&
						(event.Path != "" || event.Op&backendOpFullSync != 0) {
						w.accumulateBackendEvent(event)
					}
				default:
					break drainReady
				}
			}
			take := w.eventSink.TakePending
			flushRetry = request.includeRetry && !w.eventSink.RetryEmpty()
			if flushRetry {
				take = w.eventSink.Take
				retrySplitPending, ephemeralSplitPending = false, false
			}
			flushBatch, flushHasBatch = take(w.agentsForRoot)
			if flushHasBatch && !flushRetry && w.livePathHandoffs && callbackBusy {
				live := splitFlushPaths(&flushBatch)
				if len(live.Paths) > 0 {
					flushHasBatch = len(flushBatch.Paths) > 0 || len(flushBatch.Renames) > 0 || len(flushBatch.ReconcileRoots) > 0
					if liveBusy < maxLivePathHandoffs {
						liveBusy++
						startCallback(live, true, false, false)
					} else {
						done := make(chan error, 1)
						flushDrainDone = done
						w.eventSink.offerFlushLive(&flushLiveWork{batch: live, done: done})
					}
				}
			}
			firstPendingAt, firstEphemeralAt = time.Time{}, time.Time{}
			pendingDelay = w.batchDelay
			immediatePending = false

		case event, ok := <-w.backend.Events():
			if !ok {
				return
			}
			if event.Op == backendOpUnknown ||
				(event.Path == "" && event.Op&backendOpFullSync == 0) {
				continue
			}
			arrivedAt := time.Now()
			before := w.eventSink.lanes()
			if !before.held && !before.ephemeral {
				pendingDelay = w.batchDelay
			}
			w.accumulateBackendEvent(event)
			after := w.eventSink.lanes()
			// A running timer belongs to other work, such as a retained retry
			// or the other lane. A lane's first fresh work keeps the normal
			// delay rather than waiting for it.
			if !before.held && after.held {
				firstPendingAt = arrivedAt
				stopTimer()
			}
			if !before.ephemeral && after.ephemeral {
				firstEphemeralAt = arrivedAt
				stopTimer()
			}
			schedule()

		case <-w.eventSink.wake:
			immediatePending = immediatePending || w.eventSink.immediatePending()
			lanes := w.eventSink.lanes()
			if !lanes.held && !lanes.ephemeral {
				continue
			}
			firstPendingAt = laneSince(firstPendingAt, lanes.held)
			firstEphemeralAt = laneSince(firstEphemeralAt, lanes.ephemeral)
			pendingDelay = 0
			stopTimer()
			schedule()

		case err, ok := <-w.backend.Errors():
			if !ok {
				return
			}
			log.Printf("watcher error: %v", err)

		case <-intervalChanged:
			// A shorter interval can make a waiting sync due now.
			refreshInterval()
			stopTimer()
			schedule()

		case <-timerC:
			timer = nil
			timerC = nil
			select {
			case <-w.stop:
				return
			default:
			}
			if !dispatch() {
				return
			}

		case err := <-flushDrainDone:
			flushErr = errors.Join(flushErr, err)
			flushDrainDone = nil

		case result := <-callbackDone:
			if result.secondary {
				liveBusy--
			} else {
				callbackBusy = false
				// A release the finished pass did not take must not let the
				// next pass drain paths before they are due.
				w.eventSink.revokeLive()
			}
			if flush != nil {
				flushErr = errors.Join(flushErr, result.err)
			}
			if flushDrainDone != nil {
				if work := w.eventSink.takeFlushLive(); work != nil {
					flushDrainDone = nil
					if callbackBusy && liveBusy < maxLivePathHandoffs {
						liveBusy++
						startCallback(work.batch, true, false, false)
					} else {
						flushBatch.Paths = append(flushBatch.Paths, work.batch.Paths...)
						flushHasBatch = true
					}
				}
			}
			if result.err != nil {
				recordDispatch(time.Now(), result.ephemeral)
				consecutiveFailures++
				log.Printf("watcher callback: %v", result.err)
				wasEmpty := w.eventSink.PendingEmpty()
				olderRetryWaiting := !w.eventSink.RetryEmpty()
				deferOnly := callbackErrorDeferOnly(result.err)
				if deferOnly {
					// Discovery and root reconciliation completed cleanly; only
					// individual deferred sources remain to retry. Acknowledge
					// lifecycle tokens so native watch recovery can finish and
					// release fallback polling.
					for _, token := range result.batch.lifecycleTokens {
						token.gate.acknowledgeLifecycle(token.generation)
					}
				}
				retryRetained := false
				if retry, ok := callbackRetryBatch(result.err); ok {
					retry.Reasons |= result.batch.Reasons | watchReasonCallbackRetry
					if !deferOnly {
						retry.lifecycleTokens = append(
							[]backendLifecycleToken(nil), result.batch.lifecycleTokens...,
						)
					}
					w.eventSink.RetainRetry(retry)
					retryRetained = true
				} else if result.batch.StartupCatchup {
					retry := WatchBatch{
						Paths: append([]string(nil), result.batch.Paths...),
						ReconcileRoots: append(
							[]string(nil), result.batch.ReconcileRoots...,
						),
						LostEvents:     result.batch.LostEvents,
						Reasons:        result.batch.Reasons | watchReasonCallbackRetry,
						StartupCatchup: true,
					}
					if !deferOnly {
						retry.lifecycleTokens = result.batch.lifecycleTokens
					}
					if result.batch.FullSync || len(result.batch.Renames) > 0 {
						retry.Paths = nil
						retry.ReconcileRoots = nil
						retry.FullSync = true
					}
					w.eventSink.RetainRetry(retry)
					retryRetained = true
				} else {
					var lifecycleTokens []backendLifecycleToken
					if !deferOnly {
						lifecycleTokens = result.batch.lifecycleTokens
					}
					switch {
					case result.batch.FullSync:
						w.eventSink.RetainRetry(WatchBatch{
							FullSync:        true,
							LostEvents:      result.batch.LostEvents,
							Reasons:         result.batch.Reasons | watchReasonCallbackRetry,
							lifecycleTokens: lifecycleTokens,
						})
						retryRetained = true
					case renameBatchNeedsFullRetry(result.batch.Renames):
						// Classification did not report its result, so an ambiguous
						// rename must conservatively retain full reconciliation.
						w.eventSink.RetainRetry(WatchBatch{
							FullSync:        true,
							LostEvents:      result.batch.LostEvents,
							Reasons:         result.batch.Reasons | watchReasonCallbackRetry | watchReasonAmbiguousRename,
							lifecycleTokens: lifecycleTokens,
						})
						retryRetained = true
					case len(result.batch.ReconcileRoots) > 0:
						w.eventSink.RetainRetry(WatchBatch{
							ReconcileRoots:  result.batch.ReconcileRoots,
							LostEvents:      result.batch.LostEvents,
							Reasons:         result.batch.Reasons | watchReasonCallbackRetry,
							lifecycleTokens: lifecycleTokens,
						})
						retryRetained = true
					}
				}
				if !retryRetained && w.eventSink.RetryEmpty() {
					consecutiveFailures = 0
				}
				switch {
				case retryRetained:
					immediatePending = immediatePending ||
						w.eventSink.immediatePending()
					dueAt := time.Now()
					if !immediatePending {
						base := w.minInterval
						if w.liveInterval > 0 {
							base = w.liveInterval
						}
						dueAt = dueAt.Add(watcherRetryDelay(
							max(w.batchDelay, base), consecutiveFailures,
						))
					}
					// A failing fresh batch must not postpone older retained work,
					// or a source that keeps failing would starve it.
					if !olderRetryWaiting || dueAt.Before(retryDueAt) {
						retryDueAt = dueAt
					}
				case wasEmpty && !w.eventSink.PendingEmpty():
					lanes := w.eventSink.lanes()
					firstPendingAt = laneSince(time.Time{}, lanes.held)
					firstEphemeralAt = laneSince(time.Time{}, lanes.ephemeral)
					pendingDelay = 0
				}
			} else {
				recordDispatch(result.startedAt, result.ephemeral)
				// A fresh batch succeeding says nothing about the retry still waiting.
				if result.retry || w.eventSink.RetryEmpty() {
					consecutiveFailures = 0
				}
				for _, token := range result.batch.lifecycleTokens {
					token.gate.acknowledgeLifecycle(token.generation)
				}
			}
			// A running timer was set for paths that would have passed this
			// callback. The other lane or a retry may be due sooner now.
			stopTimer()
			schedule()
		}
	}
}

// watchLaneTimes is the scheduler state that decides when each lane is due.
type watchLaneTimes struct {
	heldSince, ephemeralSince      time.Time // oldest fresh work per lane
	delay                          time.Duration
	retryDue                       time.Time
	lastDispatch, lastHeldDispatch time.Time
	// heldInterval is the floor between callbacks that carry held work;
	// liveInterval, never longer, is the floor before any callback.
	heldInterval, liveInterval time.Duration
}

// watchLaneDeadlines reports when the held and ephemeral lanes may dispatch;
// zero means the lane has nothing to send. Once the held floor allows, held
// work goes with all fresh work, so a watching client that shortens the floor
// to the live interval gets one batch as before the lanes split. Until then,
// the ephemeral lane goes on its own at the live interval.
func watchLaneDeadlines(lanes watchLanes, t watchLaneTimes) (held, ephemeral time.Time) {
	ready := func(fresh bool, since time.Time, retry bool) time.Time {
		var at time.Time
		if fresh {
			at = since.Add(t.delay)
		}
		if retry && (at.IsZero() || t.retryDue.Before(at)) {
			at = t.retryDue
		}
		return at
	}
	notBefore := func(at, last time.Time, interval time.Duration) time.Time {
		if at.IsZero() || last.IsZero() {
			return at
		}
		return later(at, last.Add(interval))
	}
	ephemeralReady := ready(lanes.ephemeral, t.ephemeralSince, lanes.ephemeralRetry)
	if lanes.held || lanes.heldRetry {
		held = ready(lanes.held, t.heldSince, lanes.heldRetry)
		if lanes.held && !ephemeralReady.IsZero() && ephemeralReady.Before(held) {
			held = ephemeralReady
		}
		held = notBefore(held, t.lastHeldDispatch, t.heldInterval)
		held = notBefore(held, t.lastDispatch, t.liveInterval)
	}
	ephemeral = notBefore(ephemeralReady, t.lastDispatch, t.liveInterval)
	return held, ephemeral
}

// laneSince returns when a lane's oldest work arrived: since, or now when the
// lane has just gained work, or zero once it has none.
func laneSince(since time.Time, waiting bool) time.Time {
	switch {
	case !waiting:
		return time.Time{}
	case since.IsZero():
		return time.Now()
	default:
		return since
	}
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func (w *Watcher) accumulateBackendEvent(event backendEvent) {
	filter, enumerate := w.backend.(createdSubtreePathFilter)
	if !enumerate || event.Op&backendOpCreate == 0 ||
		event.Op&(backendOpRemove|backendOpRename) != 0 ||
		event.ItemType != backendItemDirectory ||
		!filter.shouldEnumerateCreatedSubtree(event.Root, event.Path) {
		w.eventSink.Add(event)
		return
	}
	root := event.Root
	if root == "" {
		root = event.Path
	}
	// Preserve the directory-create event itself for behavior parity with the
	// portable backend. Descendant enumeration supplements that event; it does
	// not replace the path that caused the backend to install new watches.
	w.eventSink.Add(event)
	visits := 0
	visitBudgetExceeded := false
	canceled := false
	err := filepath.WalkDir(event.Path, func(
		path string, entry os.DirEntry, walkErr error,
	) error {
		if w.callbackCtx.Err() != nil {
			canceled = true
			return filepath.SkipAll
		}
		if walkErr != nil {
			return walkErr
		}
		visits++
		if visits > w.maxEntries {
			visitBudgetExceeded = true
			return filepath.SkipAll
		}
		if path == event.Path {
			return nil
		}
		if !filter.includeCreatedSubtreePath(root, path, entry.IsDir()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if !w.eventSink.AddCreatedSubtreePath(path, root) {
			return filepath.SkipAll
		}
		return nil
	})
	if canceled || w.callbackCtx.Err() != nil {
		return
	}
	if visitBudgetExceeded || err != nil {
		w.eventSink.Add(backendEvent{
			Path: root, Root: root, Op: backendOpReconcileRootChange,
		})
	}
}

func callbackErrorDeferOnly(err error) bool {
	return watchBatchDeferOnlyError(err)
}

func callbackRetryBatch(err error) (WatchBatch, bool) {
	retryErr, hasRetryErr := errors.AsType[WatchRetryError](err)
	if !hasRetryErr {
		return WatchBatch{}, false
	}
	retry := retryErr.WatchRetryBatch()
	if retry.FullSync {
		return WatchBatch{
			FullSync: true, LostEvents: retry.LostEvents,
			StartupCatchup: retry.StartupCatchup, Reasons: retry.Reasons,
		}, true
	}
	if len(retry.Paths) == 0 && len(retry.ReconcileRoots) == 0 {
		return WatchBatch{}, false
	}
	return WatchBatch{
		Paths:          append([]string(nil), retry.Paths...),
		ReconcileRoots: append([]string(nil), retry.ReconcileRoots...),
		LostEvents:     retry.LostEvents, StartupCatchup: retry.StartupCatchup,
		Reasons: retry.Reasons, preparedRecovery: retry.preparedRecovery,
	}, true
}

func retainWatchRetry(pending *pendingWatchBatch, retry WatchBatch) {
	pending.reasons |= retry.Reasons
	prepared := retry.preparedRecovery
	if !pending.Empty() && pending.preparedRecovery != prepared {
		prepared = nil
	}
	pending.startupCatchup = pending.startupCatchup || retry.StartupCatchup
	if retry.FullSync {
		pending.retainFullSync()
	} else {
		for _, path := range retry.Paths {
			pending.Add(path)
		}
		for _, root := range retry.ReconcileRoots {
			pending.AddReconcileRoot(root)
		}
	}
	pending.lostEvents = pending.lostEvents || retry.LostEvents
	for _, token := range retry.lifecycleTokens {
		pending.AddLifecycle(token)
	}
	if !pending.fullSync {
		pending.preparedRecovery = prepared
	}
}

const watcherRetryMaxDelay = 2 * time.Minute

func watcherRetryDelay(base time.Duration, failures int) time.Duration {
	if failures <= 0 {
		return 0
	}
	if base <= 0 {
		base = time.Millisecond
	}
	delay := base
	for range failures - 1 {
		if delay >= watcherRetryMaxDelay/2 {
			return watcherRetryMaxDelay
		}
		delay *= 2
	}
	return min(delay, watcherRetryMaxDelay)
}

func renameBatchNeedsFullRetry(renames []WatchRename) bool {
	return slices.ContainsFunc(renames, func(rename WatchRename) bool {
		return rename.ItemType != ItemIsFile
	})
}

func watchItemType(itemType backendItemType) WatchItemType {
	switch itemType {
	case backendItemFile:
		return ItemIsFile
	case backendItemDirectory:
		return ItemIsDir
	default:
		return ItemIsUnknown
	}
}

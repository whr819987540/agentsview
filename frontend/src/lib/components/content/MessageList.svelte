<script lang="ts">
  import { findToolCallByIndex } from "../../utils/tool-call-index.js";
  import { fileReferences } from "../../stores/file-references.svelte.js";
  import { errorTelemetry } from "../../utils/error-telemetry.js";
  import { onDestroy, tick, untrack } from "svelte";
  import { SvelteSet } from "svelte/reactivity";
  import { Button, EmptyState } from "@kenn-io/kit-ui";
  // kit-ui-check-ignore: MessageList uses the local TanStack wrapper for pinned-message scroll reconciliation and per-session measurement cache resets; kit-ui VirtualList does not expose those controls yet.
  import { defaultRangeExtractor, type Virtualizer } from "@tanstack/virtual-core";
  import { messages } from "../../stores/messages.svelte.js";
  import { ui, type ScrollCall } from "../../stores/ui.svelte.js";
  import { sessions } from "../../stores/sessions.svelte.js";
  import { settings } from "../../stores/settings.svelte.js";
  import { readProgress } from "../../stores/read-progress.svelte.js";
  import { CircleQuestionMarkIcon, MessageSquareIcon } from "../../icons.js";
  import { cancelScrollReconcile, createVirtualizer } from "../../virtual/createVirtualizer.svelte.js";
  import MessageContent from "./MessageContent.svelte";
  import CompactBoundaryDivider from "./CompactBoundaryDivider.svelte";
  import ForkBoundaryDivider from "./ForkBoundaryDivider.svelte";
  import BranchLeaveCard from "./BranchLeaveCard.svelte";
  import BranchPointMarker from "./BranchPointMarker.svelte";
  import LogicalContinuationBanner from "./LogicalContinuationBanner.svelte";
  import { fetchBranchPoints } from "../../api/branchPoints.js";
  import { fetchSessionContinuationChain } from "../../api/continuationChain.js";
  import type {
    DbSessionContinuationChain,
    ServiceBranchPoints as BranchPoints,
  } from "../../api/generated/index.js";
  import { sessionContinuations } from "../../stores/sessionContinuations.svelte.js";
  import { attachBranchPoints } from "../../utils/branch-points.js";
  import {
    countInheritedMessages,
    hideInheritedRows,
    isInheritedOrdinal,
  } from "../../utils/inherited-context.js";
  import EmptyMessagesRow from "./EmptyMessagesRow.svelte";
  import SystemBoundaryCard from "../system/SystemBoundaryCard.svelte";
  import ToolCallGroup from "./ToolCallGroup.svelte";
  import type { DbMessage as Message } from "../../api/generated/index.js";
  import { primaryOrdinal, type DisplayItem } from "../../utils/display-items.js";
  import {
    isSystemMessage,
    systemBoundarySubtype,
  } from "../../utils/messages.js";
  import { resolveMessageLayout } from "../../utils/message-layout.js";
  import { inSessionSearch, linkedOrdinal } from "../../stores/inSessionSearch.svelte.js";
  import { sessionActivity } from "../../stores/sessionActivity.svelte.js";
  import SessionFindView from "./SessionFindView.svelte";
  import LoadError from "../shared/LoadError.svelte";
  import LoadingState from "../shared/LoadingState.svelte";
  import {
    getLatestDisplayIndex,
    isAtLatestEdge,
    isAtListStart,
    type ScrollAlign,
  } from "./message-scroll.js";
  import { m } from "../../i18n/index.js";
  import {
    anchorScrollOffset,
    settleScrollAnchor,
    settleScrollEnd,
    settleVirtualScroll,
  } from "./staged-scroll.js";
  import { toolCallFingerprint } from "../../utils/tool-call-fingerprint.js";
  import { revealMatch } from "../../search/reveal.js";
  import type { Match } from "../../search/session-index.js";
  import {
    keepsAnswerBeforeTrailingTools,
    projectSessionScope,
  } from "../../search/session-scope.js";
  import {
    findAnchorIndexAsc,
    findFirstVisibleVirtualItem,
    scrollMemory,
    type ScrollAnchor,
  } from "./scroll-memory.js";

  $effect(() => {
    const id = messages.sessionId;
    const revision = messages.loadedRevision;
    if (fileReferences.enabled) untrack(() => void fileReferences.track(id, revision));
  });

  onDestroy(() => fileReferences.reset());

  let containerRef: HTMLDivElement | undefined = $state(undefined);
  let containerScrollTop = $state(0);
  let scrollRaf: number | null = null;
  let lastScrollRequest = 0;
  let destroyed = false;
  let activeFollowScrollRequest: number | null = null;
  let activeRestoreRequest: number | null = null;
  // The jump or search reveal that is scrolling the list right now.
  let activeScrollWork: number | null = null;
  let restoreTarget:
    | { sessionId: string; anchor: ScrollAnchor }
    | null = null;
  let followingScrollRaf: number | null = null;
  let followSettleTimer:
    | ReturnType<typeof setTimeout>
    | null = null;
  let visibleProgressSignature: string | null = $state(null);
  let visibleProgressRaf: number | null = null;
  let unreadTraversalKey: string | null = null;
  let unreadBoundarySeen = false;
  let unreadLatestSeen = false;

  let baseMessages: Message[] = $derived.by(() =>
    messages.messages.filter((m) => !isSystemMessage(m)),
  );

  let revealOrdinal = $derived(linkedOrdinal(messages.sessionId));

  // Share transcript row visibility and searchable block filters with the index.
  let sessionScope = $derived(
    projectSessionScope({
      messages: messages.messages,
      transcriptMode: ui.transcriptMode,
      visibleBlocks: ui.visibleBlocks,
      hasBlockFilters: ui.hasBlockFilters,
      keepAnswerBeforeTrailingTools: keepsAnswerBeforeTrailingTools(
        settings.sessionProviders,
        sessions.activeSession?.agent,
      ),
      revealOrdinal,
    }),
  );

  // A fork's inherited parent messages start collapsed behind its fork
  // boundary row, per session.
  let inheritedCollapsed = $state(true);
  let inheritedSessionId: string | null = null;
  $effect(() => {
    const sid = sessions.activeSessionId;
    if (sid !== inheritedSessionId) {
      inheritedSessionId = sid;
      inheritedCollapsed = true;
    }
  });

  let inheritedCount = $derived(countInheritedMessages(sessionScope.items));

  let displayItemsAsc = $derived(
    hideInheritedRows(sessionScope.items, inheritedCollapsed),
  );

  let normalDisplayItemsAsc = $derived(
    hideInheritedRows(sessionScope.normalItems, inheritedCollapsed),
  );

  /**
   * Shows the inherited context when `ordinal` is one of its hidden
   * messages. Returns whether the rows changed.
   */
  function revealInherited(ordinal: number): boolean {
    if (!inheritedCollapsed || !isInheritedOrdinal(ordinal)) return false;
    inheritedCollapsed = false;
    return true;
  }

  async function toggleInherited() {
    inheritedCollapsed = !inheritedCollapsed;
    await tick();
    // Keep the boundary where the reader clicked it.
    scrollToOrdinal(-1);
  }

  // Branch-point and continuation reads skip trashed sessions and answer
  // 404, so they wait until the session is known to be live. A trashed
  // session opened from search is shown read-only.
  let sessionLive = $derived(sessions.activeSessionTrashed === false);
  let sessionTrashed = $derived(sessions.activeSessionTrashed === true);

  // Where conversations branch off this transcript, and where it leaves
  // its own parent. Refetched when the transcript changes.
  let branchPoints = $state<BranchPoints | null>(null);
  $effect(() => {
    const sid = messages.sessionId;
    void messages.loadedRevision;
    if (!sid || !sessionLive) {
      branchPoints = null;
      return;
    }
    const controller = new AbortController();
    fetchBranchPoints(sid, controller.signal)
      .then((next) => {
        if (!controller.signal.aborted && messages.sessionId === sid) {
          branchPoints = next;
        }
      })
      .catch((err) => {
        if (controller.signal.aborted) return;
        if (messages.sessionId === sid) branchPoints = null;
        console.warn("failed to load branch points", err);
      });
    return () => controller.abort();
  });

  // Logical continuation banners at the top and bottom of the transcript.
  // Only fetched when the active session has a logical continuation edge.
  let continuationChain = $state<DbSessionContinuationChain | null>(null);
  $effect(() => {
    const sid = sessions.activeSessionId;
    void sessionContinuations.revision;
    if (!sid || !sessionLive || !sessionContinuations.hasRelation(sid)) {
      continuationChain = null;
      return;
    }
    const controller = new AbortController();
    fetchSessionContinuationChain(sid, controller.signal)
      .then((next) => {
        if (!controller.signal.aborted && sessions.activeSessionId === sid) {
          continuationChain = next;
        }
      })
      .catch((err) => {
        if (controller.signal.aborted) return;
        if (sessions.activeSessionId === sid) continuationChain = null;
        console.warn("failed to load logical continuation chain", err);
      });
    return () => controller.abort();
  });

  let activeContinuationChain = $derived(
    continuationChain && continuationChain.active_session_id === sessions.activeSessionId
      ? continuationChain
      : null,
  );
  // The top banner shows the active link, or else the session's inactive
  // link so the user can still open or unlink it.
  let topContinuation = $derived(
    activeContinuationChain?.previous ?? activeContinuationChain?.inactive_previous ?? null,
  );
  let topContinuationInactive = $derived(
    !activeContinuationChain?.previous && !!activeContinuationChain?.inactive_previous,
  );

  let hasForkBoundary = $derived(
    messages.messages.some((msg) => msg.source_subtype === "fork_boundary"),
  );

  // Branch markers by ascending display index. A fork or continuation
  // whose inherited context is not shown says where it came from above its
  // first own row. A long transcript opens at its latest page, so markers
  // before the loaded rows and the leave card wait for older history.
  let rowMarkers = $derived.by(() => {
    const points = branchPoints && branchPoints.session_id === messages.sessionId
      ? branchPoints.points
      : [];
    return attachBranchPoints(displayItemsAsc, points, messages.hasOlder);
  });

  let leaveRowIndex = $derived.by(() => {
    const leave = branchPoints?.leaves;
    if (
      !leave ||
      hasForkBoundary ||
      messages.hasOlder ||
      branchPoints?.session_id !== messages.sessionId
    ) {
      return -1;
    }
    return displayItemsAsc.findIndex((item) => item.ordinals.some((o) => o >= 0));
  });

  let displayedOrdinals = $derived.by(() =>
    displayItemsAsc.flatMap((item) => item.ordinals),
  );

  let displayedOrdinalsSignature = $derived(
    displayedOrdinals.join(","),
  );

  function itemAt(index: number, newestFirst = ui.sortNewestFirst) {
    if (newestFirst) {
      const mapped = displayItemsAsc.length - 1 - index;
      return displayItemsAsc[mapped];
    }
    return displayItemsAsc[index];
  }

  // Sessions whose measured row heights survive a switch. Returning to one
  // restores its reading position from real heights instead of estimates.
  const RETAINED_SESSION_MEASUREMENTS = 20;

  // Rows on screen when an older page lands. They stay mounted until the
  // reader's place is back on screen, so an opened block does not close.
  let pinnedOrdinals: ReadonlySet<number> = new Set();
  // The ordinal that keys each tool group older calls can join, so a longer
  // group is still the same row and keeps its opened calls.
  const toolGroupKeys = new Set<number>();

  function itemKey(item: DisplayItem, sid: string) {
    if (item.kind === "tool-group") {
      return `${sid}-tg-${item.ordinals.find((ordinal) => toolGroupKeys.has(ordinal)) ?? item.ordinals[0]}`;
    }
    if (item.kind === "empty-group") return `${sid}-eg-${item.ordinals[0]}`;
    return `${sid}-m-${item.message.ordinal}`;
  }

  /** Ascending display index of the item a virtual row was laid out for, or
   *  -1. The items can change before the virtualizer publishes their new
   *  indexes, so the row's key decides. */
  function ascIndexForRow(index: number, key: string | number | bigint): number {
    const sid = sessions.activeSessionId ?? "";
    const ascIndex = ui.sortNewestFirst ? displayItemsAsc.length - 1 - index : index;
    const item = displayItemsAsc[ascIndex];
    if (item && itemKey(item, sid) === key) return ascIndex;
    return displayItemsAsc.findIndex((candidate) => itemKey(candidate, sid) === key);
  }

  const virtualizer = createVirtualizer(() => {
    const count = displayItemsAsc.length;
    const el = containerRef ?? null;
    const sid = sessions.activeSessionId ?? "";
    const newestFirst = ui.sortNewestFirst;
    return {
      count,
      getScrollElement: () => el,
      estimateSize: () => 120,
      overscan: 5,
      rangeExtractor: (range) => {
        const indexes = defaultRangeExtractor(range);
        if (pinnedOrdinals.size === 0) return indexes;
        displayItemsAsc.forEach((item, ascIndex) => {
          if (!item.ordinals.some((ordinal) => pinnedOrdinals.has(ordinal))) return;
          indexes.push(newestFirst ? displayItemsAsc.length - 1 - ascIndex : ascIndex);
        });
        return [...new Set(indexes)].sort((a, b) => a - b);
      },
      useAnimationFrameWithResizeObserver: true,
      measureCacheKey: sid,
      retainedMeasureCaches: RETAINED_SESSION_MEASUREMENTS,
      getItemKey: (index: number) => {
        const item = itemAt(index, newestFirst);
        if (!item) return `${sid}-${index}`;
        return itemKey(item, sid);
      },
    };
  });

  /** Svelte action: measure element for variable-height virtualizer */
  function measureElement(
    node: HTMLElement,
    virt: Virtualizer<HTMLElement, HTMLElement> | undefined,
  ) {
    virt?.measureElement(node);
    return {
      update(
        nextVirt:
          | Virtualizer<HTMLElement, HTMLElement>
          | undefined,
      ) {
        nextVirt?.measureElement(node);
      },
      destroy() {
        // Cleanup handled by virtualizer
      },
    };
  }

  function publishVisibleTimestamp() {
    const v = virtualizer.instance;
    if (!v) return;
    const items = v.getVirtualItems();
    // Skip overscanned items above the viewport.
    const scrollTop = v.scrollOffset ?? 0;
    for (const vi of items) {
      if (vi.end <= scrollTop) continue;
      const item =
        displayItemsAsc[
          ui.sortNewestFirst
            ? displayItemsAsc.length - 1 - vi.index
            : vi.index
        ];
      if (!item) continue;
      const ts =
        item.kind === "message"
          ? item.message.timestamp
          : item.timestamp;
      if (ts) {
        sessionActivity.firstVisibleTimestamp = ts;
        return;
      }
    }
    sessionActivity.firstVisibleTimestamp = null;
  }

  function recordVisibleProgress() {
    const v = virtualizer.instance;
    const sessionId = messages.sessionId;
    const currentToken = messages.activeSessionToken;
    const marker = sessionId
      ? readProgress.get(sessionId)
      : null;
    if (
      !v ||
      !sessionId ||
      !currentToken ||
      !marker ||
      marker.token === currentToken
    ) {
      return;
    }

    if (baseMessages.length === 0) {
      readProgress.markRead(
        sessionId,
        currentToken,
        latestRawLoadedOrdinal,
      );
      return;
    }

    const latestDisplayedOrdinal = displayedOrdinals.at(-1);
    if (latestDisplayedOrdinal === undefined) {
      readProgress.markRead(
        sessionId,
        currentToken,
        latestLoadedOrdinal,
      );
      return;
    }

    const top = v.scrollOffset ?? containerRef?.scrollTop ?? 0;
    const height = containerRef?.clientHeight || v.scrollRect?.height || 0;
    const bottom = top + height;
    let maxVisibleOrdinal: number | null = null;
    const visibleOrdinals = new Set<number>();

    for (const row of v.getVirtualItems()) {
      if (row.end <= top || row.start >= bottom) continue;
      const item = itemAt(row.index);
      if (!item) continue;
      if (item.kind === "message") {
        // A merged skill card stands for both its rows.
        for (const ordinal of item.ordinals) {
          visibleOrdinals.add(ordinal);
          maxVisibleOrdinal = maxVisibleOrdinal === null
            ? ordinal
            : Math.max(maxVisibleOrdinal, ordinal);
        }
        continue;
      }

      // A closed empty row stands for all its members; an open one has a
      // card per member, so only cards on screen count as read.
      const groupOrdinals = item.kind === "empty-group" && !emptyGroupOpen(item)
        ? item.ordinals
        : visibleToolGroupOrdinals(row.index);
      for (const ordinal of groupOrdinals) {
        visibleOrdinals.add(ordinal);
        maxVisibleOrdinal = maxVisibleOrdinal === null
          ? ordinal
          : Math.max(maxVisibleOrdinal, ordinal);
      }
    }

    if (maxVisibleOrdinal === null || latestLoadedOrdinal === null) return;

    const rawUnreadBoundary = unreadBoundaryOrdinal(
      latestLoadedOrdinal,
    );
    const unreadBoundary = displayedOrdinals.find((ordinal) =>
      ordinal >= rawUnreadBoundary
    ) ?? latestDisplayedOrdinal;
    const traversalKey =
      `${sessionId}|${currentToken}|${unreadBoundary}|${latestDisplayedOrdinal}`;
    if (unreadTraversalKey !== traversalKey) {
      unreadTraversalKey = traversalKey;
      unreadBoundarySeen = false;
      unreadLatestSeen = false;
    }
    if (visibleOrdinals.has(unreadBoundary)) {
      unreadBoundarySeen = true;
    }
    if (visibleOrdinals.has(latestDisplayedOrdinal)) {
      unreadLatestSeen = true;
    }

    if (ui.sortNewestFirst) {
      if (unreadBoundarySeen && unreadLatestSeen) {
        readProgress.markRead(
          sessionId,
          currentToken,
          latestLoadedOrdinal,
        );
      }
      return;
    }

    if (
      unreadBoundarySeen &&
      maxVisibleOrdinal >= latestDisplayedOrdinal
    ) {
      readProgress.markRead(
        sessionId,
        currentToken,
        latestLoadedOrdinal,
      );
      return;
    }
  }

  function visibleToolGroupOrdinals(
    rowIndex: number,
  ): number[] {
    if (!containerRef) return [];
    const row = containerRef.querySelector<HTMLElement>(
      `.virtual-row[data-index="${rowIndex}"]`,
    );
    if (!row) return [];
    const rootRect = containerRef.getBoundingClientRect();
    const ordinals: number[] = [];
    for (const node of row.querySelectorAll<HTMLElement>("[data-message-ordinal]")) {
      const ordinal = Number(node.dataset.messageOrdinal);
      if (!Number.isInteger(ordinal) || ordinal < 0) continue;
      const rect = node.getBoundingClientRect();
      if (rect.bottom <= rootRect.top || rect.top >= rootRect.bottom) continue;
      ordinals.push(ordinal);
    }
    return ordinals;
  }

  // Recompute visible timestamp when minimap opens or
  // message content changes (e.g. SSE reload).
  $effect(() => {
    if (ui.vitalsOpen) {
      // Track message array so the effect re-runs after
      // content changes while the minimap is open.
      void messages.messages.length;
      publishVisibleTimestamp();
    }
  });

  let latestLoadedOrdinal = $derived(
    baseMessages[baseMessages.length - 1]?.ordinal ?? null,
  );

  let latestRawLoadedOrdinal = $derived(
    messages.messages[messages.messages.length - 1]?.ordinal ?? null,
  );

  function unreadBoundaryOrdinal(
    latestOrdinal: number,
  ): number {
    const explicit = messages.activeSessionUnreadOrdinal;
    const earliestOrdinal = baseMessages[0]?.ordinal ?? latestOrdinal;
    const boundary = explicit ?? earliestOrdinal;
    return baseMessages.find((message) =>
      message.ordinal >= boundary
    )?.ordinal ?? latestOrdinal;
  }

  $effect(() => {
    const sessionId = messages.sessionId;
    const currentToken = messages.activeSessionToken;
    const loading = messages.loading;
    const latestOrdinal =
      latestLoadedOrdinal ?? latestRawLoadedOrdinal;
    if (!sessionId || !currentToken || loading) return;
    readProgress.baseline(sessionId, currentToken, latestOrdinal);
  });

  $effect(() => {
    const sessionId = messages.sessionId;
    const currentToken = messages.activeSessionToken;
    const loading = messages.loading;
    const count = messages.messageCount;
    const latest = latestDisplaySignature();
    const displayed = displayedOrdinalsSignature;
    const unreadOrdinal = messages.activeSessionUnreadOrdinal;
    if (!sessionId || !currentToken || loading || !containerRef) return;
    const signature =
      `${sessionId}|${currentToken}|${count}|${latest}|${unreadOrdinal}|${displayed}`;
    if (
      visibleProgressSignature === null ||
      !visibleProgressSignature.startsWith(`${sessionId}|`)
    ) {
      visibleProgressSignature = signature;
      scheduleVisibleProgress(sessionId, currentToken);
      return;
    }
    if (visibleProgressSignature === signature) return;
    visibleProgressSignature = signature;
    scheduleVisibleProgress(sessionId, currentToken);
  });

  function scheduleVisibleProgress(
    sessionId: string,
    currentToken: string,
  ) {
    if (visibleProgressRaf !== null) {
      cancelAnimationFrame(visibleProgressRaf);
    }
    visibleProgressRaf = requestAnimationFrame(() => {
      visibleProgressRaf = null;
      if (
        messages.sessionId !== sessionId ||
        messages.loading ||
        messages.activeSessionToken !== currentToken
      ) {
        return;
      }
      recordVisibleProgress();
    });
  }

  /** Runs right before older rows join the list, while the screen and the
   *  virtualizer still agree on which rows are shown. */
  async function keepRenderedRows() {
    const ordinals = new Set<number>();
    pinnedOrdinals = ordinals;
    for (const row of virtualizer.instance?.getVirtualItems() ?? []) {
      const item = itemAt(row.index);
      if (!item) continue;
      for (const ordinal of item.ordinals) ordinals.add(ordinal);
      if (item.kind === "tool-group" && !item.ordinals.some((ordinal) => toolGroupKeys.has(ordinal))) {
        toolGroupKeys.add(item.ordinals[0]!);
      }
    }
    // The hold starts once the older rows reach the list. When it is done, the
    // virtualizer learns the final offset from a scroll event a frame later.
    await tick();
    await positionHold;
    await raf();
    await raf();
    if (pinnedOrdinals === ordinals) pinnedOrdinals = new Set();
  }

  $effect(() => {
    messages.beforePrepend = () => void keepRenderedRows();
    return () => { messages.beforePrepend = null; };
  });

  function maybeLoadOlder() {
    const v = virtualizer.instance;
    if (!v || messages.loadError !== null || !messages.hasOlder || messages.loadingOlder) return;
    const items = v.getVirtualItems();
    const first = items[0];
    const last = items[items.length - 1];
    const threshold = 30;
    if (
      !first ||
      !last ||
      (ui.sortNewestFirst
        ? last.index >= displayItemsAsc.length - threshold
        : first.index <= threshold)
    ) {
      void messages.loadOlder();
    }
  }

  function handleScroll() {
    if (!containerRef) return;
    containerScrollTop = containerRef.scrollTop;
    if (scrollRaf !== null) return;
    scrollRaf = requestAnimationFrame(() => {
      scrollRaf = null;
      if (!containerRef) return;
      maybeLoadOlder();

      if (ui.vitalsOpen) {
        publishVisibleTimestamp();
      }

      recordVisibleProgress();
      recordScrollAnchor();

    });
  }

  function endManualScrollOwnership() {
    endScrollOwnership();
    searchRevealDetached = true;
    cancelRestoreWork();
    if (ui.followLatest) {
      cancelFollowLatestWork();
      ui.setFollowLatest(false);
    }
  }

  function handleManualScrollIntent() {
    endManualScrollOwnership();
    maybeLoadOlder();
  }

  function manualScrollIntent(node: HTMLElement) {
    const handlePointerDown = (event: PointerEvent) => {
      endManualScrollOwnership();
      // At the top, a press on the native scrollbar fires no scroll event.
      if (event.target === node && event.offsetX > node.clientWidth) maybeLoadOlder();
    };
    const handleKeydown = (event: KeyboardEvent) => {
      if (event.key === " " && event.target !== node) return;
      if (
        [
          "ArrowDown",
          "ArrowUp",
          "End",
          "Home",
          "PageDown",
          "PageUp",
          " ",
        ].includes(event.key)
      ) {
        handleManualScrollIntent();
      }
    };
    node.addEventListener("wheel", handleManualScrollIntent, {
      passive: true,
    });
    node.addEventListener("pointerdown", handlePointerDown);
    node.addEventListener("touchmove", handleManualScrollIntent, {
      passive: true,
    });
    node.addEventListener("keydown", handleKeydown);
    return {
      destroy() {
        node.removeEventListener(
          "wheel",
          handleManualScrollIntent,
        );
        node.removeEventListener(
          "pointerdown",
          handlePointerDown,
        );
        node.removeEventListener(
          "touchmove",
          handleManualScrollIntent,
        );
        node.removeEventListener("keydown", handleKeydown);
      },
    };
  }

  onDestroy(() => {
    destroyed = true;
    endScrollOwnership();
    if (visibleProgressRaf !== null) {
      cancelAnimationFrame(visibleProgressRaf);
      visibleProgressRaf = null;
    }
    if (scrollRaf !== null) {
      cancelAnimationFrame(scrollRaf);
      scrollRaf = null;
    }
    if (followingScrollRaf !== null) {
      cancelAnimationFrame(followingScrollRaf);
      followingScrollRaf = null;
    }
    if (followSettleTimer !== null) {
      clearTimeout(followSettleTimer);
      followSettleTimer = null;
    }
  });

  /** Remember the current viewport anchor so switching back to
   *  this session can restore the reading position. */
  function recordScrollAnchor() {
    const sid = messages.sessionId;
    const v = virtualizer.instance;
    if (!sid || !v || messages.loading) return;
    // A restore scrolls through positions the reader never chose. Keep the
    // remembered anchor until the restore ends or the reader scrolls.
    if (restoreTarget?.sessionId === sid || isRestoring()) return;
    const scrollTop = v.scrollOffset ?? 0;
    const vi = findFirstVisibleVirtualItem(
      v.getVirtualItems(),
      scrollTop,
    );
    if (!vi) return;
    const item = itemAt(vi.index);
    if (!item) return;
    scrollMemory.remember(sid, {
      ordinal: item.ordinals[0]!,
      offsetPx: Math.max(0, scrollTop - vi.start),
    });
  }

  function isRestoring() {
    return (
      activeRestoreRequest !== null &&
      activeRestoreRequest === lastScrollRequest
    );
  }

  /** Display index of the row holding an anchor ordinal, or of the row
   *  after it when the anchor is gone; -1 when the list is empty. */
  function anchorDisplayIndex(ordinal: number) {
    const idxAsc = findAnchorIndexAsc(displayItemsAsc, ordinal);
    if (idxAsc < 0) return -1;
    return ui.sortNewestFirst
      ? displayItemsAsc.length - 1 - idxAsc
      : idxAsc;
  }

  function cancelRestoreWork() {
    restoreTarget = null;
    if (activeRestoreRequest !== null) endScrollOwnership(activeRestoreRequest);
    activeRestoreRequest = null;
  }

  /** Scroll back to a remembered anchor, loading older pages first
   *  when the anchor predates the currently loaded window. */
  async function restoreScrollAnchor(anchor: ScrollAnchor) {
    const reqId = endScrollOwnership();
    activeFollowScrollRequest = null;
    activeRestoreRequest = reqId;
    try {
      const holdsAnchor = () =>
        displayItemsAsc[findAnchorIndexAsc(displayItemsAsc, anchor.ordinal)]
          ?.ordinals.includes(anchor.ordinal) ?? false;
      if (!holdsAnchor() && messages.hasOlder) {
        await messages.ensureOrdinalLoaded(anchor.ordinal);
        if (reqId !== lastScrollRequest) return;
        // Let Svelte re-derive displayItemsAsc and the virtualizer
        // update its count after loading.
        await raf();
        await raf();
        if (reqId !== lastScrollRequest) return;
      }
      if (anchorDisplayIndex(anchor.ordinal) < 0) return;

      const settled = await scrollToDisplayIndex(
        () => anchorDisplayIndex(anchor.ordinal),
        0,
        0,
        reqId,
        "start",
      );
      if (!settled || reqId !== lastScrollRequest) return;
      // Re-apply the sub-row offset the anchor was taken at, so the
      // restore lands on the same line rather than the row's top, and
      // keep it there while the rows around it are measured. The offset
      // belongs to the anchor row, so a stand-in row starts at its top.
      await settleScrollAnchor({
        resolveIndex: () => anchorDisplayIndex(anchor.ordinal),
        offsetPx: holdsAnchor() ? anchor.offsetPx : 0,
        getVirtualizer: () => virtualizer.instance,
        getScrollTop: currentScrollTop,
        isCurrent: () => !destroyed && reqId === lastScrollRequest,
        nextFrame: raf,
      });
    } finally {
      if (activeRestoreRequest === reqId) activeRestoreRequest = null;
    }
  }

  function cancelFollowLatestWork() {
    if (
      activeFollowScrollRequest !== null &&
      activeFollowScrollRequest === lastScrollRequest
    ) {
      endScrollOwnership(activeFollowScrollRequest);
    }
    activeFollowScrollRequest = null;
    if (followingScrollRaf !== null) {
      cancelAnimationFrame(followingScrollRaf);
      followingScrollRaf = null;
    }
    if (followSettleTimer !== null) {
      clearTimeout(followSettleTimer);
      followSettleTimer = null;
    }
  }

  function requestIsCurrent(reqId: number, sessionId: string | null): boolean {
    return !destroyed && reqId === lastScrollRequest &&
      messages.sessionId === sessionId && sessions.activeSessionId === sessionId;
  }

  function scrollToDisplayIndex(
    getIndex: () => number,
    waitFrames = 0,
    scrollRetries = 0,
    reqId = lastScrollRequest,
    align: ScrollAlign = "start",
    stillValid: () => boolean = () => true,
  ): Promise<boolean> {
    const sessionId = messages.sessionId;
    return settleVirtualScroll({
      getIndex, align, waitFrames, scrollRetries,
      getVirtualizer: () => virtualizer.instance,
      getCount: () => displayItemsAsc.length,
      isCurrent: () => requestIsCurrent(reqId, sessionId) && stillValid(),
      nextFrame: raf,
    });
  }

  function raf(): Promise<void> {
    return new Promise((r) => requestAnimationFrame(() => r()));
  }

  // Ordinals of empty messages whose collapsed row is open. Ordinals are
  // per session, so a session change closes every row.
  const openEmptyOrdinals = new SvelteSet<number>();
  $effect(() => {
    void messages.sessionId;
    untrack(() => {
      openEmptyOrdinals.clear();
      toolGroupKeys.clear();
      pinnedOrdinals = new Set();
    });
  });

  function setEmptyGroupOpen(ordinals: number[], open: boolean) {
    for (const ordinal of ordinals) {
      if (open) openEmptyOrdinals.add(ordinal);
      else openEmptyOrdinals.delete(ordinal);
    }
  }

  function emptyGroupOpen(item: DisplayItem): boolean {
    return item.ordinals.some((ordinal) => openEmptyOrdinals.has(ordinal));
  }

  // A click on a card inside an open empty row or a tool group selects that
  // card's message, so opening a call a jump revealed keeps it selected.
  function clickedMemberOrdinal(
    item: DisplayItem,
    target: EventTarget | null,
  ): number | undefined {
    if (item.kind === "message" || !(target instanceof Element)) return undefined;
    const card = target.closest<HTMLElement>("[data-message-ordinal]");
    const ordinal = Number(card?.dataset.messageOrdinal);
    return item.ordinals.includes(ordinal) ? ordinal : undefined;
  }

  // Distance from the top of a display row to the card of `ordinal` inside an
  // open empty row, so a jump lands on that card instead of the row's top.
  function getMemberOffset(index: number, ordinal: number): number {
    const item = itemAt(index);
    if (!containerRef || (item?.kind !== "empty-group" && item?.kind !== "tool-group")) return 0;
    const row = containerRef.querySelector<HTMLElement>(`.virtual-row[data-index="${index}"]`);
    const card = row?.querySelector<HTMLElement>(`[data-message-ordinal="${ordinal}"]`);
    if (!row || !card) return 0;
    return card.getBoundingClientRect().top - row.getBoundingClientRect().top;
  }

  function displayIndexOf(ordinal: number): number {
    const ascIndex = displayItemsAsc.findIndex((item) => item.ordinals.includes(ordinal));
    if (ascIndex < 0) return -1;
    return ui.sortNewestFirst ? displayItemsAsc.length - 1 - ascIndex : ascIndex;
  }

  // Updating until must re-arm the expiry timer, so this object uses deep reactive state.
  let ordinalJump: {
    reqId: number;
    ordinal: number;
    sessionId: string | null;
    until: number;
    offset?: number;
    sawLoadingOlder: boolean;
    targetHolds: () => boolean;
  } | null = $state(null);

  let ordinalJumpIndex = $derived.by(() => ordinalJump ? displayIndexOf(ordinalJump.ordinal) : -1);

  $effect(() => {
    const jump = ordinalJump;
    if (!jump || messages.loadingOlder) return;
    const timer = setTimeout(() => {
      if (ordinalJump !== jump) return;
      endScrollOwnership(jump.reqId);
    }, Math.max(0, jump.until - performance.now()));
    return () => clearTimeout(timer);
  });

  $effect(() => {
    const jump = ordinalJump;
    if (!jump) return;
    // TanStack may not notify when scrolling stays within the same visible rows.
    void containerScrollTop;
    const items = displayItemsAsc;
    const loadingOlder = messages.loadingOlder;
    const instance = virtualizer.instance;
    const now = performance.now();
    const targetHolds = jump.targetHolds();
    if (!requestIsCurrent(jump.reqId, jump.sessionId) || !targetHolds) {
      endScrollOwnership(jump.reqId);
      return;
    }
    if (loadingOlder) {
      jump.sawLoadingOlder = true;
    } else if (jump.sawLoadingOlder) {
      jump.until = now + 5000;
      jump.sawLoadingOlder = false;
    }
    const index = ordinalJumpIndex;
    if (index < 0 || index >= items.length) {
      endScrollOwnership(jump.reqId);
      return;
    }
    if (!instance) return;
    // getOffsetForIndex reads a measurement cache that stays stale after a count change until
    // TanStack's private getMeasurements() rebuilds it; getTotalSize() runs that rebuild publicly.
    // getOffsetForIndex also initializes scrollOffset through TanStack's private getter.
    instance.getTotalSize();
    const rowOffset = instance.getOffsetForIndex(index, "start")?.[0];
    if (rowOffset === undefined) return;
    const memberOffset = getMemberOffset(index, jump.ordinal);
    const offset = rowOffset + memberOffset;
    const previousOffset = untrack(() => jump.offset);
    jump.offset = offset;
    if (Math.abs(offset - (instance.scrollOffset ?? 0)) <= 1) return;
    if (previousOffset === offset) {
      // TanStack learns of a write from the scroll event a frame later. Until
      // then its offset is stale, as it is after a write the browser clamped
      // because older rows joined the count before the list grew to fit them.
      if (containerRef && Math.abs(containerRef.scrollTop - offset) <= 1) return;
      // The viewport moved without a layout change, including focus and browser-find scrolling.
      endScrollOwnership(jump.reqId);
      return;
    }
    if (memberOffset > 0) instance.scrollToOffset(offset);
    else instance.scrollToIndex(index, { align: "start" });
  });

  function endScrollOwnership(reqId = lastScrollRequest): number {
    if (reqId !== lastScrollRequest) return lastScrollRequest;
    cancelScrollReconcile(untrack(() => virtualizer.instance));
    ordinalJump = null;
    return ++lastScrollRequest;
  }

  function currentScrollTop() {
    return containerRef?.scrollTop ?? virtualizer.instance?.scrollOffset ?? 0;
  }

  async function scrollToOrdinalInternal(ordinal: number, call?: ScrollCall) {
    const reqId = endScrollOwnership();
    const sessionId = messages.sessionId;
    const isCurrent = () => requestIsCurrent(reqId, sessionId);
    activeFollowScrollRequest = null;
    activeScrollWork = reqId;
    try {
      const abandon = () => {
        if (isCurrent() && ui.selectedOrdinal === ordinal) ui.selectedOrdinal = null;
        return false;
      };
      // A rewrite can renumber messages, so a jump to a tool call stops once its ordinal holds a different message.
      const targetHolds = () => {
        if (call === undefined) return true;
        // Without a tool ID, a position can name another call after a rewrite, so the revision must still match.
        if (!call.toolUseId && call.revision !== undefined && messages.loadedRevision !== call.revision) {
          return abandon();
        }
        if (call.index === undefined) return true;
        const message = messages.messages.find((m) => m.ordinal === ordinal);
        if (message === undefined) return true;
        const held = findToolCallByIndex(message.tool_calls, call.index);
        if (held === undefined || (held.tool_use_id ?? "") !== call.toolUseId) return abandon();
        // Some agents derive tool IDs from the call's position, so a rewrite can reuse one for another call.
        return (call.fingerprint === undefined ||
          toolCallFingerprint(held.tool_name, held.input_json ?? "") === call.fingerprint) || abandon();
      };
      if (!isCurrent() || !targetHolds()) return endScrollOwnership(reqId);

      // A fork's inherited messages stay hidden behind its boundary row until
      // shown, so a jump to one shows them first.
      if (revealInherited(ordinal)) {
        await tick();
        await raf();
        if (!isCurrent() || !targetHolds()) return endScrollOwnership(reqId);
      }

      if (!messages.messages.some((message) => message.ordinal === ordinal)) {
        await messages.ensureOrdinalLoaded(ordinal);
        if (!isCurrent() || !targetHolds()) return endScrollOwnership(reqId);
        // Loading needs one frame for Svelte and another for resize observation.
        await raf();
        if (!isCurrent()) return endScrollOwnership(reqId);
        await raf();
        if (!isCurrent() || !targetHolds()) return endScrollOwnership(reqId);
      }

      // A message inside a collapsed empty row has no card until the row opens.
      const emptyGroup = displayItemsAsc.find(
        (item) => item.kind === "empty-group" && item.ordinals.includes(ordinal),
      );
      if (emptyGroup && !emptyGroupOpen(emptyGroup)) {
        setEmptyGroupOpen(emptyGroup.ordinals, true);
        // Let the opened row render and be measured before the jump scrolls
        // into it. A row that grows above the scroll position makes the
        // virtualizer shift the scroll by the growth, past the target card.
        await tick();
        await raf();
        if (!isCurrent()) return endScrollOwnership(reqId);
        await raf();
        if (!isCurrent() || !targetHolds()) return endScrollOwnership(reqId);
      }

      const settled = await scrollToDisplayIndex(() => displayIndexOf(ordinal), 0, 0, reqId, "start", targetHolds);
      if (!isCurrent() || !targetHolds() || !settled) return endScrollOwnership(reqId);
      ordinalJump = { reqId, ordinal, sessionId, targetHolds, until: performance.now() + 5000, sawLoadingOlder: false };
    } finally {
      if (activeScrollWork === reqId) activeScrollWork = null;
    }
  }

  export function scrollToOrdinal(ordinal: number, call?: ScrollCall) {
    void scrollToOrdinalInternal(ordinal, call);
  }

  function scrollToLatestInternal() {
    const reqId = endScrollOwnership();
    activeFollowScrollRequest = reqId;
    const idx = getLatestDisplayIndex(
      displayItemsAsc.length,
      ui.sortNewestFirst,
    );
    if (idx < 0) return;
    scrollToDisplayIndex(
      () => idx,
      0,
      0,
      reqId,
      ui.sortNewestFirst ? "start" : "end",
    );
    startFollowLatestSettle(reqId);
  }

  function forceLatestEdge() {
    if (!containerRef) return;
    containerRef.scrollTop = ui.sortNewestFirst
      ? 0
      : containerRef.scrollHeight;
  }

  function startFollowLatestSettle(reqId: number) {
    if (followSettleTimer !== null) {
      clearTimeout(followSettleTimer);
      followSettleTimer = null;
    }

    const tick = () => {
      followSettleTimer = null;
      if (
        reqId !== lastScrollRequest ||
        !ui.followLatest ||
        !containerRef
      ) {
        return;
      }

      forceLatestEdge();
      followSettleTimer = setTimeout(tick, 100);
    };

    tick();
  }

  function queueFollowLatestScroll() {
    if (!ui.followLatest) return;
    if (followingScrollRaf !== null) {
      cancelAnimationFrame(followingScrollRaf);
    }
    followingScrollRaf = requestAnimationFrame(() => {
      followingScrollRaf = null;
      if (!ui.followLatest) return;
      scrollToLatestInternal();
    });
  }

  function latestDisplaySignature(): string {
    const item = displayItemsAsc[displayItemsAsc.length - 1];
    if (!item) return "";
    if (item.kind !== "message") {
      return item.messages
        .map((m) => `${m.ordinal}:${m.content_length}:${m.timestamp}`)
        .join("|");
    }
    const m = item.message;
    return `${m.ordinal}:${m.content_length}:${m.timestamp}`;
  }

  function itemOrdinals(item: DisplayItem): number[] {
    if (item.kind === "message") return [item.message.ordinal];
    const source = ui.sortNewestFirst
      ? [...item.messages].reverse()
      : item.messages;
    return source.map((message) => message.ordinal);
  }

  $effect(() => {
    const follow = ui.followLatest;
    if (!follow) {
      cancelFollowLatestWork();
    }
  });

  $effect(() => {
    const follow = ui.followLatest;
    const request = ui.followLatestRequest;
    const count = displayItemsAsc.length;
    const latest = latestDisplaySignature();
    const newestFirst = ui.sortNewestFirst;
    const sessionId = messages.sessionId;
    if (!follow || count === 0 || !sessionId) return;
    void request;
    void latest;
    void newestFirst;
    queueFollowLatestScroll();
  });

  export function scrollToLatest() {
    scrollToLatestInternal();
  }

  async function scrollToBottomInternal() {
    const reqId = endScrollOwnership();
    activeFollowScrollRequest = null;
    activeScrollWork = reqId;
    restoreTarget = null;
    activeRestoreRequest = null;
    // The reader chose to leave the current find match.
    searchRevealDetached = true;
    try {
      // Newest first, the bottom row is the oldest message, which a long
      // session may not have loaded yet.
      if (ui.sortNewestFirst && messages.hasOlder) {
        await messages.ensureOrdinalLoaded(0);
        if (reqId !== lastScrollRequest) return;
        await raf();
        await raf();
        if (reqId !== lastScrollRequest) return;
      }
      if (displayItemsAsc.length === 0) return;
      const landed = await scrollToDisplayIndex(
        () => displayItemsAsc.length - 1,
        0,
        0,
        reqId,
        "end",
      );
      if (!landed || reqId !== lastScrollRequest) return;
      await settleScrollEnd({
        getScrollElement: () => containerRef,
        isCurrent: () => !destroyed && reqId === lastScrollRequest,
        nextFrame: raf,
      });
    } finally {
      if (activeScrollWork === reqId) activeScrollWork = null;
    }
  }

  // Requests made before this list mounted belong to a list that is gone.
  let handledBottomRequest = ui.scrollToBottomRequest;
  $effect(() => {
    const request = ui.scrollToBottomRequest;
    if (request === handledBottomRequest) return;
    handledBottomRequest = request;
    untrack(() => void scrollToBottomInternal());
  });

  export function getDisplayItems(): DisplayItem[] {
    return displayItemsAsc;
  }

  export function getNormalDisplayItems(): DisplayItem[] {
    return normalDisplayItemsAsc;
  }

  let searchRevealKey = $derived.by(() => {
    const match = inSessionSearch.resolvedCurrent;
    return match ? `${match.ordinal}:${match.blockKey}:${match.occurrence}` : "";
  });

  // Display row of the current match. Rows inserted above it, such as older
  // history, move it; rows appended below it, such as live updates in
  // oldest-first order, do not.
  let searchMatchRow = $derived.by(() => {
    const match = inSessionSearch.resolvedCurrent;
    if (!match) return -1;
    const ascIndex = displayItemsAsc.findIndex((item) => item.ordinals.includes(match.ordinal));
    if (ascIndex < 0) return -1;
    return ui.sortNewestFirst ? displayItemsAsc.length - 1 - ascIndex : ascIndex;
  });

  // The navigation the last reveal served, and the transcript it scrolled.
  let lastSearchReveal: { target: string; root: HTMLElement } | null = null;
  // Set once the reader scrolls after a reveal, so later row movement
  // cannot pull the transcript back to the match.
  let searchRevealDetached = false;

  async function revealSearchMatch(match: Match, sessionId: string, reqId: number): Promise<boolean> {
    return revealMatch({
      ordinal: match.ordinal,
      blockKey: match.blockKey,
      getContainer: () => containerRef,
      isCurrent: () => requestIsCurrent(reqId, sessionId) && inSessionSearch.isActive,
      ensureLoaded: (ordinal) => {
        revealInherited(ordinal);
        return messages.ensureOrdinalLoaded(ordinal);
      },
      mountMessage: () => scrollToDisplayIndex(() => displayIndexOf(match.ordinal), 0, 0, reqId),
      scrollToOffset: (offset) => virtualizer.instance?.scrollToOffset(
        Math.round(offset), { align: "start" },
      ),
      afterUpdate: tick,
      nextFrame: raf,
    });
  }

  $effect(() => {
    const request = inSessionSearch.navigationRevision;
    const key = searchRevealKey;
    const sessionId = messages.sessionId;
    const row = searchMatchRow;
    const newestFirst = ui.sortNewestFirst;
    const root = containerRef;
    // An active query without a renderable occurrence starts no reveal; the
    // cleanup of the previous run already dropped any pending one, so a
    // filtered-out block cannot be mounted or scrolled into view.
    if (!inSessionSearch.isActive || !key || !sessionId || !root) return;
    void row;
    return untrack(() => {
      const match = inSessionSearch.resolvedCurrent;
      if (!match) return;
      const target = `${sessionId}|${request}|${key}|${newestFirst}`;
      const navigated =
        lastSearchReveal?.target !== target || lastSearchReveal.root !== root;
      lastSearchReveal = { target, root };
      if (navigated) {
        searchRevealDetached = false;
      } else if (searchRevealDetached || ui.followLatest) {
        // Only the match's row moved. A reader who scrolled away or now
        // follows the latest message keeps their place.
        return;
      }
      const reqId = endScrollOwnership();
      activeFollowScrollRequest = null;
      activeScrollWork = reqId;
      ui.selectOrdinal(match.ordinal);
      ui.setFollowLatest(false);
      void revealSearchMatch(match, sessionId, reqId)
        .then((revealed) => {
          if (!revealed) endScrollOwnership(reqId);
        })
        .catch((error: unknown) => {
          if (reqId === lastScrollRequest) console.warn("Could not reveal search occurrence", error);
          endScrollOwnership(reqId);
        })
        .finally(() => {
          if (activeScrollWork === reqId) activeScrollWork = null;
        });
      return () => {
        endScrollOwnership(reqId);
      };
    });
  });

  let effectiveLayout = $derived(
    resolveMessageLayout(ui.messageLayout, inSessionSearch.isActive),
  );

  let readProgressDivider = $derived.by(() => {
    const sessionId = messages.sessionId;
    const currentToken = messages.activeSessionToken;
    const marker = sessionId
      ? readProgress.get(sessionId)
      : null;
    const latestOrdinal = latestLoadedOrdinal;
    if (
      !sessionId ||
      !currentToken ||
      !marker ||
      marker.token === currentToken ||
      latestOrdinal === null
    ) {
      return null;
    }

    const unreadBoundary = unreadBoundaryOrdinal(latestOrdinal);

    const items = ui.sortNewestFirst
      ? [...displayItemsAsc].reverse()
      : displayItemsAsc;

    if (ui.sortNewestFirst) {
      if (messages.activeSessionUnreadOrdinal === null) {
        return null;
      }
      const dividerBoundary = marker.ordinal !== null &&
          unreadBoundary === marker.ordinal + 1
        ? marker.ordinal
        : unreadBoundary;
      for (const item of items) {
        for (const ordinal of itemOrdinals(item)) {
          if (ordinal <= dividerBoundary) {
            return {
              ordinal,
              label: m.read_progress_earlier_messages(),
            };
          }
        }
      }
      return null;
    }

    for (const item of items) {
      for (const ordinal of itemOrdinals(item)) {
        if (ordinal >= unreadBoundary) {
          return {
            ordinal,
            label: m.read_progress_new_messages(),
          };
        }
      }
    }
    return null;
  });

  // Arm position restore when entering a session that has a remembered
  // anchor. Deep links and search navigation (pendingScrollOrdinal) and
  // follow-latest win over restore.
  $effect(() => {
    const sid = messages.sessionId;
    untrack(() => {
      // Invalidate scroll work queued for the previous session so its
      // retry loop cannot scroll the new session's list.
      endScrollOwnership();
      activeRestoreRequest = null;
      if (!sid) {
        restoreTarget = null;
        return;
      }
      if (restoreTarget?.sessionId === sid) return;
      const anchor = scrollMemory.get(sid);
      const pendingMatchesSession =
        ui.pendingScrollOrdinal !== null &&
        (ui.pendingScrollSession === null ||
          ui.pendingScrollSession === sid);
      restoreTarget =
        anchor && !pendingMatchesSession && !ui.followLatest
          ? { sessionId: sid, anchor }
          : null;
    });
  });

  // Restore the remembered position once messages have loaded.
  $effect(() => {
    const sid = messages.sessionId;
    const loading = messages.loading;
    const count = displayItemsAsc.length;
    untrack(() => {
      const target = restoreTarget;
      if (!target || target.sessionId !== sid) return;
      if (loading || count === 0) return;
      restoreTarget = null;
      if (ui.followLatest || ui.pendingScrollOrdinal !== null) return;
      void restoreScrollAnchor(target.anchor);
    });
  });

  // The list keeps its scroll offset when rows change above the reader,
  // such as older history loading or, newest first, new messages arriving,
  // and when a filter, the transcript mode, or the sort order rebuilds the
  // rows, so the reader would land somewhere else. Read the row at the top
  // before the change lands and put it back where it was once the list has
  // laid the new rows out.
  let heldPosition:
    | { sessionId: string; ordinal: number; offsetPx: number; rowOffsetPx: number }
    | null = null;
  // Settles once the reader's place is back; null while nothing holds it.
  let positionHold: Promise<void> | null = null;
  // The session whose rows the list last laid out, and the session whose
  // filters, transcript mode, and sort order it last laid out.
  let laidOutSessionId: string | null = null;
  let laidOutViewSessionId: string | null = null;

  /** Whether a jump, a search reveal, a position restore, or follow latest
   *  owns the viewport, so a change must not hold the reader's place. */
  function scrollWorkActive() {
    return (
      ui.followLatest ||
      ui.pendingScrollOrdinal !== null ||
      restoreTarget?.sessionId === messages.sessionId ||
      isRestoring() ||
      ordinalJump !== null ||
      (activeScrollWork !== null && activeScrollWork === lastScrollRequest)
    );
  }

  /** The topmost row on screen and how far the viewport top sits below its
   *  top, in the list's offsets. It is read from the rows the browser laid
   *  out, so it is what the reader sees even while the rows are changing.
   *  Older calls can join the front of a tool group, so inside a row that
   *  holds several cards the position belongs to the topmost card on screen;
   *  the offset below the row's own top is kept for a card that is gone. */
  function readOnScreenPosition(root: HTMLElement) {
    const sizer = root.firstElementChild;
    if (!(sizer instanceof HTMLElement)) return null;
    const viewTop = root.getBoundingClientRect().top;
    const sizerTop = sizer.getBoundingClientRect().top;
    let top: { row: HTMLElement; ordinal: number; start: number } | null = null;
    for (const row of sizer.children) {
      if (!(row instanceof HTMLElement)) continue;
      const rect = row.getBoundingClientRect();
      const ordinal = Number(row.dataset.ordinal);
      if (rect.bottom <= viewTop || !Number.isInteger(ordinal)) continue;
      const start = rect.top - sizerTop;
      if (top === null || start < top.start) top = { row, ordinal, start };
    }
    if (top === null) return null;
    const rowOffsetPx = root.scrollTop - top.start;
    const cards = [...top.row.querySelectorAll<HTMLElement>("[data-message-ordinal]")];
    const card = cards.find((node) => node.getBoundingClientRect().bottom > viewTop) ?? cards.at(-1);
    if (!card) return { ordinal: top.ordinal, offsetPx: rowOffsetPx, rowOffsetPx };
    return {
      ordinal: Number(card.dataset.messageOrdinal),
      offsetPx: root.scrollTop - (card.getBoundingClientRect().top - sizerTop),
      rowOffsetPx,
    };
  }

  function holdReadingPosition(sessionId: string) {
    // A burst of changes keeps the place read before the first of them.
    if (heldPosition !== null || !containerRef) return;
    // Rows from the session shown before a switch are not a place to hold.
    if (containerRef.dataset.messagesSessionId !== sessionId) return;
    if (scrollWorkActive()) return;
    const onScreen = readOnScreenPosition(containerRef);
    if (!onScreen) return;
    heldPosition = { sessionId, ...onScreen };
    const hold: Promise<void> = tick().then(restoreHeldPosition).finally(() => {
      if (positionHold === hold) positionHold = null;
    });
    positionHold = hold;
  }

  async function restoreHeldPosition() {
    const held = heldPosition;
    heldPosition = null;
    if (!held || destroyed || messages.sessionId !== held.sessionId) return;
    if (scrollWorkActive()) return;
    const holdsRow =
      displayItemsAsc[findAnchorIndexAsc(displayItemsAsc, held.ordinal)]
        ?.ordinals.includes(held.ordinal) ?? false;
    const cardOffset = getMemberOffset(anchorDisplayIndex(held.ordinal), held.ordinal);
    const offsetPx = !holdsRow
      ? 0
      : cardOffset > 0
        ? cardOffset + held.offsetPx
        : held.rowOffsetPx;
    const v = virtualizer.instance;
    const target = v
      ? anchorScrollOffset(v, anchorDisplayIndex(held.ordinal), offsetPx)
      : null;
    // A change that left the row in place, such as rows added below the
    // reader, needs no hold, so nothing else scrolling now is pulled back.
    if (target === null || Math.abs(currentScrollTop() - target) <= 1) return;
    const reqId = endScrollOwnership();
    // Rows that enter the viewport are measured over the next frames, so
    // keep the reader's row in place until the layout holds still.
    await settleScrollAnchor({
      resolveIndex: () => anchorDisplayIndex(held.ordinal),
      offsetPx,
      getVirtualizer: () => virtualizer.instance,
      getScrollTop: currentScrollTop,
      isCurrent: () => !destroyed && reqId === lastScrollRequest,
      nextFrame: raf,
    });
  }

  // Runs before the rows render, while the screen still shows the old ones.
  $effect.pre(() => {
    const sessionId = messages.sessionId;
    // Older history, live updates, and reloads all change the loaded rows.
    void messages.messages;
    void messages.messages.length;
    void messages.loadedRevision;
    untrack(() => {
      const sameSession =
        sessionId !== null && sessionId === laidOutSessionId;
      laidOutSessionId = sessionId;
      if (!sameSession) return;
      // A reader at the top of a newest-first list is watching the newest
      // messages, so new ones keep arriving into view there.
      if (
        ui.sortNewestFirst &&
        containerRef &&
        isAtLatestEdge(containerRef, true)
      ) {
        return;
      }
      holdReadingPosition(sessionId);
    });
  });

  // A filter, the transcript mode, or the sort order rebuilds the rows on
  // screen. The message being read stays put; a reader at the start of the
  // list stays at the start of the rebuilt one, so flipping the order there
  // shows its other end.
  $effect.pre(() => {
    const sessionId = messages.sessionId;
    void ui.visibleBlocks;
    void ui.transcriptMode;
    void ui.sortNewestFirst;
    untrack(() => {
      const sameSession =
        sessionId !== null && sessionId === laidOutViewSessionId;
      laidOutViewSessionId = sessionId;
      if (!sameSession || !containerRef || isAtListStart(containerRef)) return;
      holdReadingPosition(sessionId);
    });
  });
</script>

{#if !sessions.activeSessionId}
  <EmptyState title={m.message_list_empty()}>
    {#snippet icon()}
      <MessageSquareIcon size="36" strokeWidth="1.5" aria-hidden="true" />
    {/snippet}
  </EmptyState>
{:else if messages.loading && messages.messages.length === 0}
  <LoadingState align="center" label={m.message_list_loading()} />
{:else if sessions.activeSessionNotFound && messages.messages.length === 0}
  <div class="missing-session" {@attach errorTelemetry("session")}>
    <EmptyState
      title={m.message_list_session_not_found()}
      description={m.message_list_session_not_found_hint()}
    >
      {#snippet icon()}
        <CircleQuestionMarkIcon size="36" strokeWidth="1.5" aria-hidden="true" />
      {/snippet}
      <Button size="sm" onclick={() => void sessions.retryActiveSession()}>
        {m.message_list_session_not_found_retry()}
      </Button>
    </EmptyState>
  </div>
{:else if messages.loadError && messages.messages.length === 0}
  <LoadError
    class="message-list-error"
    message={messages.loadError}
    onRetry={() => void messages.retryLoad()}
    telemetry="session"
  />
{:else}
  {#if messages.loadError}
    <LoadError
      class="message-list-error"
      message={messages.loadError}
      onRetry={() => void messages.retryLoad()}
      telemetry="session"
    />
  {/if}
  <SessionFindView
    items={displayItemsAsc}
    totalSize={virtualizer.instance?.getTotalSize() ?? 0}
    newestFirst={ui.sortNewestFirst}
    rowOffset={(index) => virtualizer.instance?.getOffsetForIndex(index, "start")?.[0] ?? index * 120}
  >
  <div
    class="message-list-scroll layout-{effectiveLayout}"
    tabindex="-1"
    bind:this={containerRef}
    data-session-id={sessions.activeSessionId}
    data-messages-session-id={messages.sessionId}
    data-loaded={!messages.loading}
    onscroll={handleScroll}
    use:manualScrollIntent
  >
    <div
      style="height: {virtualizer.instance?.getTotalSize() ?? 0}px; width: 100%; position: relative;"
    >
      {#if displayItemsAsc.length === 0 && activeContinuationChain && sessions.activeSessionId}
        <div class="virtual-row">
          {#if topContinuation}
            <LogicalContinuationBanner
              position="top"
              sessionId={sessions.activeSessionId}
              previous={topContinuation}
              inactive={topContinuationInactive}
              editable={sessionContinuations.editable}
            />
          {/if}
          {#if activeContinuationChain.next.length > 0}
            <LogicalContinuationBanner
              position="bottom"
              sessionId={sessions.activeSessionId}
              next={activeContinuationChain.next}
              editable={sessionContinuations.editable}
            />
          {/if}
        </div>
      {/if}
      {#each virtualizer.instance?.getVirtualItems() ?? [] as row (row.key)}
        {@const ascIndex = ascIndexForRow(row.index, row.key)}
        {@const item = displayItemsAsc[ascIndex]}
        {@const markers = rowMarkers.get(ascIndex)}
        {#if item}
          {@const boundarySubtype = item.kind === "message" ? systemBoundarySubtype(item.message) : undefined}
          <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions (pointer shortcut for message selection; keyboard users select with j/k and the arrow keys, so a tab stop per message would add nothing) -->
          <div
            class="virtual-row"
            class:selected={ui.selectedOrdinal !== null &&
              item.ordinals.includes(ui.selectedOrdinal)}
            data-index={row.index}
            data-ordinal={item.ordinals[0]}
            style="position: absolute; top: 0; left: 0; width: 100%; transform: translateY({row.start}px);"
            use:measureElement={virtualizer.instance}
            onclick={(event) => {
              if (event.target instanceof Element && event.target.closest(".logical-continuation-banner")) {
                return;
              }
              const sel = window.getSelection();
              if (sel && sel.toString().length > 0) return;
              ui.selectOrdinal(clickedMemberOrdinal(item, event.target) ?? primaryOrdinal(item));
            }}
          >
            {#if !ui.sortNewestFirst}
              {#if ascIndex === 0 && topContinuation && sessions.activeSessionId}
                <LogicalContinuationBanner
                  position="top"
                  sessionId={sessions.activeSessionId}
                  previous={topContinuation}
                  inactive={topContinuationInactive}
                  editable={sessionContinuations.editable}
                />
              {/if}
              {#if ascIndex === leaveRowIndex && branchPoints?.leaves}
                <BranchLeaveCard leave={branchPoints.leaves} />
              {/if}
              {#each markers?.before ?? [] as point, i (i)}
                <BranchPointMarker {point} />
              {/each}
            {:else}
              {#if ascIndex === displayItemsAsc.length - 1 && (activeContinuationChain?.next.length ?? 0) > 0 && sessions.activeSessionId}
                <LogicalContinuationBanner
                  position="bottom"
                  sessionId={sessions.activeSessionId}
                  next={activeContinuationChain?.next ?? []}
                  editable={sessionContinuations.editable}
                />
              {/if}
              {#each markers?.after ?? [] as point, i (i)}
                <BranchPointMarker {point} />
              {/each}
            {/if}
            {#if item.kind !== "tool-group" && readProgressDivider !== null && item.ordinals.includes(readProgressDivider.ordinal)}
              <div class="read-progress-divider" role="separator" aria-label={m.read_progress_boundary()}>
                {readProgressDivider.label}
              </div>
            {/if}
            {#if item.kind === "tool-group"}
              <ToolCallGroup
                messages={item.messages}
                timestamp={item.timestamp}
                searchable={true}
                sortNewestFirst={ui.sortNewestFirst}
                divider={readProgressDivider !== null && item.ordinals.includes(readProgressDivider.ordinal)
                  ? readProgressDivider
                  : undefined}
              />
            {:else if item.kind === "empty-group"}
              <EmptyMessagesRow
                messages={item.messages}
                open={emptyGroupOpen(item)}
                onToggle={(open) => setEmptyGroupOpen(item.ordinals, open)}
              />
            {:else if item.message.is_compact_boundary}
              <CompactBoundaryDivider message={item.message} />
            {:else if item.message.is_system
              && item.message.source_subtype === "fork_boundary"}
              <ForkBoundaryDivider
                message={item.message}
                leave={branchPoints?.session_id === messages.sessionId ? branchPoints?.leaves : null}
                {inheritedCount}
                collapsed={inheritedCollapsed}
                onToggle={() => void toggleInherited()}
              />
            {:else if boundarySubtype}
              <SystemBoundaryCard
                subtype={boundarySubtype}
                content={item.message.content}
                timestamp={item.message.timestamp}
                ordinal={item.message.ordinal}
              />
            {:else}
              <MessageContent
                message={item.message}
                skillMessage={item.skill}
                searchOrdinal={item.message.ordinal}
                revealed={item.message.ordinal === sessionScope.revealedOrdinal}
                allowMutations={!sessionTrashed}
              />
            {/if}
            {#if !ui.sortNewestFirst}
              {#each markers?.after ?? [] as point, i (i)}
                <BranchPointMarker {point} />
              {/each}
              {#if ascIndex === displayItemsAsc.length - 1 && (activeContinuationChain?.next.length ?? 0) > 0 && sessions.activeSessionId}
                <LogicalContinuationBanner
                  position="bottom"
                  sessionId={sessions.activeSessionId}
                  next={activeContinuationChain?.next ?? []}
                  editable={sessionContinuations.editable}
                />
              {/if}
            {:else}
              {#each markers?.before ?? [] as point, i (i)}
                <BranchPointMarker {point} />
              {/each}
              {#if ascIndex === leaveRowIndex && branchPoints?.leaves}
                <BranchLeaveCard leave={branchPoints.leaves} />
              {/if}
              {#if ascIndex === 0 && topContinuation && sessions.activeSessionId}
                <LogicalContinuationBanner
                  position="top"
                  sessionId={sessions.activeSessionId}
                  previous={topContinuation}
                  inactive={topContinuationInactive}
                  editable={sessionContinuations.editable}
                />
              {/if}
            {/if}
          </div>
        {/if}
      {/each}
    </div>
  </div>
  </SessionFindView>
{/if}

<style>
  .missing-session {
    display: contents;
  }

  :global(.message-list-error) {
    margin: 8px 12px;
  }

  .message-list-scroll {
    outline: none;
    flex: 1;
    overflow-y: auto;
    overflow-x: hidden;
    padding: 8px 0;
    overflow-anchor: none;
  }

  /* Settings > Appearance > Reading width narrows the transcript to a
     centered column (--reading-column in app.css). The rows pad their sides
     instead of capping their children, so the full-width default keeps the
     12px gutters and every card's own margins. */
  .virtual-row {
    padding: 5px max(12px, calc((100% - var(--reading-column, 100%)) / 2));
    overflow-anchor: none;
  }

  .virtual-row.selected > :global(*) {
    outline: 2px solid var(--accent-blue);
    outline-offset: -2px;
    border-radius: var(--radius-md, 6px);
  }

  .read-progress-divider {
    display: flex;
    align-items: center;
    gap: 8px;
    margin-bottom: 8px;
    color: var(--accent-blue);
    font-size: 11px;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.06em;
  }

  .read-progress-divider::before,
  .read-progress-divider::after {
    content: "";
    height: 1px;
    flex: 1;
    background: color-mix(
      in srgb, var(--accent-blue) 35%, transparent
    );
  }

  /* ── Compact layout ── */
  .layout-compact {
    padding: 4px 0;
  }

  .layout-compact .virtual-row {
    padding: 2px max(12px, calc((100% - var(--reading-column, 100%)) / 2));
  }

  .layout-compact :global(.message) {
    padding: 6px 12px;
    border-left-width: 2px;
    border-radius: 0;
  }

  .layout-compact :global(.message-header) {
    margin-bottom: 4px;
    gap: 6px;
  }

  .layout-compact :global(.role-icon) {
    width: 16px;
    height: 16px;
    font-size: 9px;
  }

  .layout-compact :global(.role-label) {
    font-size: 10px;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    font-weight: 700;
  }

  .layout-compact :global(.timestamp),
  .layout-compact :global(.group-timestamp) {
    font-size: 10px;
  }

  .layout-compact :global(.text-content) {
    font-size: 13px;
    line-height: 1.55;
  }

  .layout-compact :global(.message-body) {
    gap: 4px;
  }

  /* ── Stream layout ── */
  .layout-stream {
    padding: 0;
  }

  .layout-stream .virtual-row {
    padding: 0 max(0px, calc((100% - var(--reading-column, 100%)) / 2));
  }

  .layout-stream :global(.message) {
    border-left: none;
    border-radius: 0;
    padding: 16px 24px;
  }

  .layout-stream :global(.message.is-user) {
    background: color-mix(
      in srgb,
      var(--accent-blue) 5%,
      transparent
    ) !important;
  }

  .layout-stream :global(.message:not(.is-user)) {
    background: transparent !important;
  }

  .layout-stream :global(.message-header) {
    display: none;
  }

  .layout-stream :global(.text-content) {
    font-size: 14px;
    line-height: 1.75;
  }

  /* ── Skim layout ── */
  .layout-skim {
    padding: 0;
  }

  .layout-skim .virtual-row {
    padding: 0 max(0px, calc((100% - var(--reading-column, 100%)) / 2));
  }

  .layout-skim :global(.message-header) {
    display: none;
  }

  .layout-skim :global(.tool-block) {
    border-left: none;
    border-radius: 0;
  }

  .layout-skim :global(.tool-chevron) {
    display: none;
  }

  /* Keep the one-line summary, but make the header non-interactive so a
     click cannot silently toggle hidden collapse state (which would
     surprise the user on switching back to a full layout). Row selection
     still works via the virtual-row wrapper behind the header. */
  .layout-skim :global(.tool-header) {
    padding: 1px 12px;
    pointer-events: none;
  }

  .layout-skim :global(.tool-meta),
  .layout-skim :global(.tool-content),
  .layout-skim :global(.diff-view),
  .layout-skim :global(.output-header),
  .layout-skim :global(.history-header),
  .layout-skim :global(.result-history),
  .layout-skim :global(.show-more-btn) {
    display: none;
  }

  .layout-skim :global(.tool-group-header),
  .layout-skim :global(.pg-header) {
    display: none;
  }

  .layout-skim :global(.tool-group),
  .layout-skim :global(.parallel-group) {
    border: none;
    margin: 0;
    padding: 0;
    background: transparent;
  }

  .layout-skim :global(.subagent-inline) {
    display: none;
  }
</style>

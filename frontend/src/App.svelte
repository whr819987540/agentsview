<script lang="ts">
  import { Button, FlashBanner, showFlash } from "@kenn-io/kit-ui";
  import { onMount, untrack } from "svelte";
  import { TrashIcon } from "./lib/icons.js";
  import { failureMessage } from "./lib/utils/failure.js";
  import AppHeader from "./lib/components/layout/AppHeader.svelte";
  import ThreeColumnLayout from "./lib/components/layout/ThreeColumnLayout.svelte";
  import SessionBreadcrumb from "./lib/components/layout/SessionBreadcrumb.svelte";
  import StatusBar from "./lib/components/layout/StatusBar.svelte";
  import SessionList from "./lib/components/sidebar/SessionList.svelte";
  import MessageList from "./lib/components/content/MessageList.svelte";
  import SessionRelationshipTree from "./lib/components/content/SessionRelationshipTree.svelte";
  import SessionContinuationTree from "./lib/components/content/SessionContinuationTree.svelte";
  import StateNotice from "./lib/components/shared/StateNotice.svelte";
  import SessionVitals from "./lib/components/content/SessionVitals.svelte";
  import { sessionActivity } from "./lib/stores/sessionActivity.svelte.js";
  import { sessionTiming } from "./lib/stores/sessionTiming.svelte.js";
  import CommandPalette from "./lib/components/command-palette/CommandPalette.svelte";
  import AboutModal from "./lib/components/modals/AboutModal.svelte";
  import GoToSessionModal from "./lib/components/modals/GoToSessionModal.svelte";
  import ShortcutsModal from "./lib/components/modals/ShortcutsModal.svelte";
  import PublishModal from "./lib/components/modals/PublishModal.svelte";
  import ResyncModal from "./lib/components/modals/ResyncModal.svelte";
  import UpdateModal from "./lib/components/modals/UpdateModal.svelte";
  import ConfirmDeleteModal from "./lib/components/modals/ConfirmDeleteModal.svelte";
  import InputTreeModal from "./lib/components/modals/InputTreeModal.svelte";
  import PerfDebugPanel from "./lib/components/debug/PerfDebugPanel.svelte";
  import AnalyticsPage from "./lib/components/analytics/AnalyticsPage.svelte";
  import DashboardLauncher from "./lib/components/analytics/DashboardLauncher.svelte";
  import EmptyArchivePanel from "./lib/components/content/EmptyArchivePanel.svelte";
  import UsagePage from "./lib/components/usage/UsagePage.svelte";
  import ActivityPage from "./lib/components/activity/ActivityPage.svelte";
  import TrendsPage from "./lib/components/trends/TrendsPage.svelte";
  import RecallPage from "./lib/components/recall/RecallPage.svelte";
  import QualityPage from "./lib/components/quality/QualityPage.svelte";
  import PinnedPage from "./lib/components/pinned/PinnedPage.svelte";
  import TrashPage from "./lib/components/trash/TrashPage.svelte";
  import RecentEditsPage from "./lib/components/recentedits/RecentEditsPage.svelte";
  import DataPage from "./lib/components/data/DataPage.svelte";
  import SettingsPage from "./lib/components/settings/SettingsPage.svelte";
  import { sessions } from "./lib/stores/sessions.svelte.js";
  import { filtersToParams } from "./lib/stores/sessionFilters.js";
  import { messages } from "./lib/stores/messages.svelte.js";
  import { sync } from "./lib/stores/sync.svelte.js";
  import { parseScrollCall, ui, type ScrollCall } from "./lib/stores/ui.svelte.js";
  import { router } from "./lib/stores/router.svelte.js";
  import { starred } from "./lib/stores/starred.svelte.js";
  import { sessionContinuations } from "./lib/stores/sessionContinuations.svelte.js";
  import { sessionEndMarks } from "./lib/stores/sessionEndMarks.svelte.js";
  import { pins } from "./lib/stores/pins.svelte.js";
  import { settings } from "./lib/stores/settings.svelte.js";
  import { analyticsPageDates } from "./lib/stores/analyticsPageDates.js";
  import {
    yokedDates,
    panelDateToSessionFilterParams,
    rangeToPanelDate,
    sessionParamsToPanelDate,
    type PanelDateState,
  } from "./lib/stores/yokedDates.svelte.js";
  import { m } from "./lib/i18n/index.js";
  import { documentTitle } from "./lib/utils/documentTitle.js";
  import AuthPrompt from "./lib/components/settings/AuthPrompt.svelte";
  import { setupVisibilityHealthCheck } from "./lib/utils/health.js";
  import { LIVE_SESSION_API_VERSION } from "./lib/api/remoteVersion.js";
  import { reportTelemetry, setupTelemetryReporting } from "./lib/utils/telemetry.js";
  import { registerShortcuts } from "./lib/utils/keyboard.js";
  import { registerMarkdownSelectionCopy } from "./lib/utils/selection-markdown.js";
  import { shouldAutoSwitchTranscriptModeToNormal } from "./lib/utils/transcript-mode.js";
  import {
    filterParamsEqual,
    hasFilterParams,
    hasSessionDateIntent,
    SESSION_ANALYTICS_WINDOW_PARAM,
    SESSION_FILTER_KEYS,
    sessionDateIntentCleared,
    sessionRouteParamsForDetailExit,
    sessionRouteParamsForFilters,
  } from "./lib/stores/sessionRouteParams.js";

  let restoringTrashedSession: boolean = $state(false);
  let remoteLiveAllowed = $derived(sync.remoteLiveAllowed);

  async function handleRestoreActiveSession(id: string) {
    if (restoringTrashedSession) return;
    restoringTrashedSession = true;
    try {
      await sessions.restoreSession(id);
    } catch (err) {
      showFlash(failureMessage(err), { tone: "danger" });
    } finally {
      restoringTrashedSession = false;
    }
  }
  let title = $derived(documentTitle({
    route: router.route,
    needsAuth: settings.needsAuth,
    sessionId: router.sessionId,
  }));
  import {
    findUserPromptOrdinal,
    primaryOrdinal,
    type DisplayItem,
  } from "./lib/utils/display-items.js";
  import {
    parseMessageContent,
    enrichSegments,
  } from "./lib/utils/content-parser.js";

  let messageListRef:
    | {
        scrollToOrdinal: (o: number, call?: ScrollCall) => void;
        getDisplayItems: () => DisplayItem[];
        getNormalDisplayItems: () => DisplayItem[];
      }
    | undefined = $state(undefined);

  // Reload messages when the route, selection, recovery version, or remote live availability changes.
  // Untrack message state to prevent reactive loops.
  let lastMessageLoadSessionId: string | null = null;
  let lastMessageLoadRoute: typeof router.route | null = null;
  let lastMessageLoadVersion: number | null = null;
  let lastMessageLoadLiveAllowed: boolean | null = null;
  $effect(() => {
    const route = router.route;
    const id = sessions.activeSessionId;
    const liveAllowed = remoteLiveAllowed;
    const loadVersion = sessions.activeSessionLoadVersion;
    let current = true;
    untrack(() => {
      const idChanged = id !== lastMessageLoadSessionId;
      const liveOnly = !idChanged && route === lastMessageLoadRoute && loadVersion === lastMessageLoadVersion && liveAllowed !== lastMessageLoadLiveAllowed;
      lastMessageLoadSessionId = id;
      lastMessageLoadRoute = route;
      lastMessageLoadVersion = loadVersion;
      lastMessageLoadLiveAllowed = liveAllowed;
      if (route !== "sessions") {
        sessions.cancelRouteReads();
        messages.cancelInFlight();
        sessionActivity.cancelInFlight();
        sessionTiming.cancelInFlight();
        pins.cancelSessionPinsRead();
        sync.unwatchSession();
        return;
      }
      // Preserve selection when a pending scroll is queued
      // for this specific session. Route-first navigation
      // (search results, insight evidence) queues ordinal +
      // URL before the deep-link effect selects the target,
      // so also match the routed session — but only when this
      // run wasn't triggered by a local selection change,
      // otherwise a stale URL would preserve the previous
      // navigation's intent across the user's new selection.
      // Clear if the pending scroll targets a different
      // session or there is no pending scroll.
      const pendingMatchesSession =
        ui.pendingScrollOrdinal !== null &&
        (ui.pendingScrollSession === null ||
          ui.pendingScrollSession === id ||
          (!idChanged && ui.pendingScrollSession === router.sessionId));
      if (!pendingMatchesSession && !liveOnly) {
        ui.clearSelection();
        ui.pendingScrollOrdinal = null;
        ui.pendingScrollSession = null;
      }
      if (id) {
        if (ui.isMobileViewport) {
          ui.closeSidebar();
        }
        const ready = liveAllowed ? sync.watchSession(
          id,
          async () => {
            const reads = [messages.reload(), sessions.refreshActiveSession(), sessions.loadChildSessions(id)];
            if (ui.vitalsOpen) {
              reads.push(sessionActivity.reload(id));
            } else {
              sessionActivity.invalidate();
            }
            return (await Promise.all(reads)).every(Boolean) && current;
          },
          (t) => {
            sessionTiming.applyEvent(t);
          },
        ) : Promise.resolve(false);
        messages.loadSession(id, ready);
        void ready.then((seen) => {
          if (!seen && current) sessions.loadChildSessions(id);
        });
      } else {
        sessionActivity.clear();
        sessionTiming.reset();
        messages.clear();
        sessions.childSessions = new Map();
        sync.unwatchSession();
      }
    });
    return () => {
      current = false;
    };
  });

  // Timing reads skip trashed sessions and answer 404, so load timing only
  // once the session is known to be live. Until then, drop the snapshot of
  // the session shown before, so its timing never shows under another one.
  $effect(() => {
    const id = sessions.activeSessionId;
    const trashed = sessions.activeSessionTrashed;
    const onSessions = router.route === "sessions";
    void sessions.activeSessionLoadVersion;
    untrack(() => {
      if (!id || !onSessions) return;
      if (trashed === false) void sessionTiming.load(id);
      else if (!sessionTiming.isForSession(id)) sessionTiming.reset();
    });
  });

  $effect(() => {
    if (router.route !== "sessions") return;
    const id = sessions.activeSessionId;
    // A replacement transcript can reuse a pinned row ID for a different reply.
    if (!id) {
      pins.clearSession();
    } else if (messages.sessionId === id && (messages.loadedRevision !== null || !messages.loading)) {
      void pins.loadForSession(id);
    }
  });

  // Queued by a msg=last link until the last message is known. A fork's
  // inherited context has negative ordinals (-1 is its newest row), so the
  // sentinel must be a value no message can have.
  const LAST_MESSAGE = Number.MIN_SAFE_INTEGER;

  // Scroll to pending ordinal once messages finish loading.
  // If the target message is hidden specifically because thinking
  // is disabled, auto-enable thinking so the message becomes visible.
  // Messages hidden by other block filters (tool/code/user/assistant)
  // are left alone — auto-changing unrelated filters is unexpected.
  $effect(() => {
    const ordinal = ui.pendingScrollOrdinal;
    const loading = messages.loading;
    const loadedSession = messages.sessionId;
    const thinkingVisible = ui.isBlockVisible("thinking");
    untrack(() => {
      if (ordinal === null || ordinal === LAST_MESSAGE || loading || !messageListRef) return;
      // A jump into another session is queued before that session loads, and
      // a stale anchor from a previous session must not scroll this one.
      const target = ui.pendingScrollSession;
      if (target !== null && target !== loadedSession) return;
      // A missing session keeps the anchor armed: recovery reloads
      // messages and re-runs this effect with them present.
      if (
        sessions.activeSessionNotFound && messages.messages.length === 0
      ) {
        return;
      }

      const items = messageListRef.getDisplayItems();
      const normalItems =
        messageListRef.getNormalDisplayItems();
      const found = items.some((item) =>
        item.ordinals.includes(ordinal),
      );

      if (!found) {
        if (
          shouldAutoSwitchTranscriptModeToNormal(
            ui.transcriptMode,
            ordinal,
            items,
            normalItems,
          )
        ) {
          ui.setTranscriptMode("normal");
          return; // effect re-runs with normal transcript mode
        }

        // Only auto-enable thinking if the ordinal is loaded
        // but filtered out *specifically* due to hidden thinking.
        // If it's outside the loaded window, don't change filters.
        // Auto-enable thinking filter when navigating to a message
        // that contains a thinking block.
        const msg = messages.messages.find(
          (m) => m.ordinal === ordinal,
        );
        if (msg && !thinkingVisible) {
          const segs = enrichSegments(
            parseMessageContent(msg),
            msg.tool_calls,
          );
          const hasThinkingSegment = segs.some(
            (s) => s.type === "thinking",
          );
          if (hasThinkingSegment) {
            ui.setBlockVisible("thinking", true);
            return; // effect re-runs with thinking visible
          }
        }
      }

      const call = ui.pendingScrollCall;
      ui.pendingScrollOrdinal = null;
      ui.pendingScrollSession = null;
      ui.pendingScrollCall = null;
      // Ensure highlight is set (the session-change effect
      // may have cleared it before this effect ran). The list clears it
      // again when the message no longer holds the expected call.
      ui.selectedOrdinal = ordinal;
      messageListRef.scrollToOrdinal(ordinal, call ?? undefined);
    });
  });

  function navigateMessage(delta: number) {
    const items = messageListRef?.getDisplayItems();
    if (!items || items.length === 0) return;

    const sorted = ui.sortNewestFirst
      ? [...items].reverse()
      : items;

    const selected = ui.selectedOrdinal;
    if (selected === null) {
      const first = sorted[0]!;
      navigateToMessageOrdinal(primaryOrdinal(first));
      return;
    }

    const curIdx = sorted.findIndex((item) =>
      item.ordinals.includes(selected),
    );
    const nextIdx = Math.max(
      0,
      Math.min(sorted.length - 1, curIdx + delta),
    );
    if (nextIdx === curIdx) return;

    const next = sorted[nextIdx]!;
    navigateToMessageOrdinal(primaryOrdinal(next));
  }

  function navigateUserPrompt(delta: number) {
    const items = messageListRef?.getDisplayItems();
    if (!items || items.length === 0) return;

    const ordinal = findUserPromptOrdinal(
      items,
      ui.selectedOrdinal,
      ui.sortNewestFirst ? -delta : delta,
      ui.isBlockVisible("user"),
    );
    if (ordinal !== undefined) navigateToMessageOrdinal(ordinal);
  }

  function navigateToMessageOrdinal(ordinal: number) {
    if (ui.followLatest) {
      ui.setFollowLatest(false);
    }
    ui.selectOrdinal(ordinal);
    messageListRef?.scrollToOrdinal(ordinal);
  }

  function clearYokeForClearedSessionDates(
    nextParams: Record<string, string>,
  ): void {
    if (sessionDateIntentCleared(router.params, nextParams)) {
      yokedDates.clear();
    }
  }

  // Session route params composed from filters must carry the rolling
  // intent: a URL with concrete dates but no window_days re-enters
  // initFromParams as an explicit fixed range, so the rolling
  // persistence would be lost after one reload.
  function sessionFilterRouteParams(): Record<string, string> {
    const params = filtersToParams(sessions.filters);
    if (starred.filterOnly) params.starred = "true";
    if (sessions.dateFiltersWindowDays !== null) {
      params[SESSION_ANALYTICS_WINDOW_PARAM] = String(
        sessions.dateFiltersWindowDays,
      );
    }
    return params;
  }

  const SESSION_FILTER_ORIGIN_STATE_KEY = "agentsviewSessionFilterOrigin";
  type SessionFilterOrigin = "bare" | "root" | "saved";
  const SESSION_DATE_FILTER_KEYS: ReadonlySet<string> = new Set([
    "date",
    "date_from",
    "date_to",
    SESSION_ANALYTICS_WINDOW_PARAM,
  ]);

  function hasNonDateFilterParams(params: Record<string, string>): boolean {
    return Object.keys(params).some(
      (key) => SESSION_FILTER_KEYS.has(key) && !SESSION_DATE_FILTER_KEYS.has(key),
    );
  }

  function stripSessionDateParams(
    params: Record<string, string>,
  ): Record<string, string> {
    const next = { ...params };
    for (const key of SESSION_DATE_FILTER_KEYS) {
      delete next[key];
    }
    return next;
  }

  function readSessionFilterOrigin(state: unknown): SessionFilterOrigin | null {
    if (!state || typeof state !== "object") return null;
    const value = (state as Record<string, unknown>)[
      SESSION_FILTER_ORIGIN_STATE_KEY
    ];
    return value === "bare" || value === "root" || value === "saved" ? value : null;
  }

  function withSessionFilterOrigin(
    state: unknown,
    origin: SessionFilterOrigin,
  ): Record<string, unknown> {
    const base =
      state && typeof state === "object" && !Array.isArray(state)
        ? { ...(state as Record<string, unknown>) }
        : {};
    base[SESSION_FILTER_ORIGIN_STATE_KEY] = origin;
    return base;
  }

  function stampSessionFilterOrigin(origin: SessionFilterOrigin): void {
    const currentUrl =
      window.location.pathname + window.location.search + window.location.hash;
    window.history.replaceState(
      withSessionFilterOrigin(window.history.state, origin),
      "",
      currentUrl,
    );
  }

  function applySessionDateState(
    state: PanelDateState,
    routeParams: Record<string, string>,
    options: { preservePersistenceHold?: boolean } = {},
  ): Record<string, string> | null {
    const dateParams = panelDateToSessionFilterParams(state);
    if (Object.keys(dateParams).length === 0) return null;
    sessions.applyPanelDateFilters(
      dateParams,
      state.mode === "rolling" ? state.windowDays ?? null : null,
      options,
    );
    const params = { ...routeParams };
    for (const key of [
      "date",
      "date_from",
      "date_to",
      SESSION_ANALYTICS_WINDOW_PARAM,
    ]) {
      delete params[key];
    }
    Object.assign(params, sessionFilterRouteParams());
    if (
      state.mode === "rolling" &&
      state.windowDays
    ) {
      params[SESSION_ANALYTICS_WINDOW_PARAM] = String(
        state.windowDays,
      );
    }
    return params;
  }

  function sessionEntryDateParams(
    routeParams: Record<string, string>,
  ): Record<string, string> | null {
    if (hasSessionDateIntent(routeParams)) return null;
    const retained = analyticsPageDates.restoreWithIntent("sessions");
    const shared = yokedDates.seedForPanel();
    const state = shared
      ? rangeToPanelDate(shared)
      : retained.explicitDateIntent
        ? retained.state
        : null;
    return state ? applySessionDateState(state, routeParams) : null;
  }

  function bareSessionEntryDateParams(
    routeParams: Record<string, string>,
  ): Record<string, string> | null {
    const shared = yokedDates.seedForPanel();
    const state = shared ? rangeToPanelDate(shared) : null;
    return state
      ? applySessionDateState(state, routeParams, {
          preservePersistenceHold: true,
        })
      : null;
  }

  let lastDetailFilterParamsSignature: string | null = $state(null);
  let previousDateRestoreRoute: string | null = null;
  let previousRootLanding = false;
  let rootResetPending = $state(false);
  let rootDetailOpened = false;
  let rootDetailDateRestoreSuppressed = $state(false);
  let rootDetailExitDateRestorePending = $state(false);
  let previousSessionId: string | null = null;
  let previousActiveSessionId: string | null = null;
  let lastPopstateSeq = router.popstateSeq;
  let bareDeepLinkProvenance = false;
  let bareDeepLinkSeededParams: Record<string, string> | null = null;

  function clearRootDetailDateRestoreSuppressed(): void {
    rootDetailDateRestoreSuppressed = false;
    rootDetailExitDateRestorePending = false;
  }

  function clearRootFilterProvenance(): void {
    rootResetPending = false;
    rootDetailOpened = false;
    bareDeepLinkProvenance = false;
    bareDeepLinkSeededParams = null;
    clearRootDetailDateRestoreSuppressed();
  }

  // React to route changes: reload sessions and apply URL params.
  // Only apply URL deep-link params (initFromParams) when the URL
  // actually contains filter keys — a bare /sessions preserves the
  // current store state (restored from localStorage), while the bare
  // root landing (/) and an initial or popped bare session deep-link
  // (/sessions/<id>) start unfiltered without overwriting saved
  // filters.
  // Track route, params, and popstateSeq — NOT sessionId.
  $effect.pre(() => {
    const route = router.route;
    const params = router.params;
    const popstateSeq = router.popstateSeq;
    const hasSessionFilterParams =
      route === "sessions" && hasFilterParams(params);
    const hasNonDateSessionFilterParams =
      route === "sessions" && hasNonDateFilterParams(params);
    const rootLanding = router.isRootPath && !hasSessionFilterParams;
    const sessionFiltersHeld =
      route !== "sessions" ? sessions.filterPersistenceHeld : null;
    const enteringRootLanding = rootLanding && !previousRootLanding;
    const leavingRootLanding =
      previousRootLanding &&
      route === "sessions" &&
      !hasSessionFilterParams &&
      !rootLanding;
    const enteringSessionsRoute =
      route === "sessions" && previousDateRestoreRoute !== "sessions";
    const leavingSessionsRoute =
      previousDateRestoreRoute === "sessions" && route !== "sessions";
    const wasRootLanding = previousRootLanding;
    const wasSessionsRoute = previousDateRestoreRoute === "sessions";
    untrack(() => {
      let effectiveParams = params;
      const isInitialRoute = previousDateRestoreRoute === null;
      const isPopState = popstateSeq !== lastPopstateSeq;
      lastPopstateSeq = popstateSeq;
      previousDateRestoreRoute = route;
      previousRootLanding = rootLanding;
      const sid = router.sessionId;
      let currentHistoryOrigin = readSessionFilterOrigin(window.history.state);
      const directRootToList = leavingRootLanding && sid === null;
      const enteringSessions = enteringSessionsRoute || directRootToList;
      const bareEntryOnInitial =
        isInitialRoute &&
        route === "sessions" &&
        !rootLanding &&
        ((sid !== null && !hasSessionFilterParams) ||
          (currentHistoryOrigin === "bare" && !hasNonDateSessionFilterParams));
      const returningToBareSessionEntry =
        isPopState &&
        route === "sessions" &&
        !rootLanding &&
        ((currentHistoryOrigin === "bare" && !hasNonDateSessionFilterParams) ||
          (sid !== null &&
            currentHistoryOrigin === null &&
            !hasSessionFilterParams));
      const enteringBareSessionEntry =
        bareEntryOnInitial || returningToBareSessionEntry;
      const returningToRootSessionEntry =
        (isPopState || isInitialRoute) &&
        route === "sessions" &&
        !rootLanding &&
        currentHistoryOrigin === "root" &&
        !hasSessionFilterParams;
      const matchesBareSeededParams =
        !isPopState &&
        rootResetPending &&
        bareDeepLinkSeededParams !== null &&
        route === "sessions" &&
        filterParamsEqual(params, bareDeepLinkSeededParams);
      const closingRootDetail =
        rootDetailOpened && previousSessionId !== null && sid === null &&
        route === "sessions";
      const openingRootDerivedDetail =
        rootResetPending && sid !== null && route === "sessions" &&
        (!hasSessionFilterParams || matchesBareSeededParams) &&
        (wasRootLanding ||
          (wasSessionsRoute && previousSessionId === null));
      const returningToSavedSessionDetail =
        isPopState &&
        rootResetPending &&
        route === "sessions" &&
        sid !== null &&
        !hasSessionFilterParams &&
        currentHistoryOrigin === "saved";
      const enteringUnfilteredSessionDetail =
        rootResetPending &&
        !wasRootLanding &&
        route === "sessions" &&
        sid !== null &&
        !hasSessionFilterParams &&
        !enteringBareSessionEntry &&
        !returningToRootSessionEntry &&
        (enteringSessionsRoute || returningToSavedSessionDetail);
      const persistenceHeld =
        sessionFiltersHeld ?? sessions.filterPersistenceHeld;
      if (enteringRootLanding) {
        sessions.resetFiltersForRoot();
        rootResetPending = true;
        rootDetailOpened = false;
        bareDeepLinkProvenance = false;
        bareDeepLinkSeededParams = null;
        rootDetailDateRestoreSuppressed = false;
        rootDetailExitDateRestorePending = false;
      } else if (enteringBareSessionEntry) {
        sessions.resetFiltersForRoot({ preserveActiveSession: sid !== null });
        rootResetPending = true;
        rootDetailOpened = sid !== null;
        bareDeepLinkProvenance = true;
        bareDeepLinkSeededParams = null;
        rootDetailDateRestoreSuppressed = true;
        rootDetailExitDateRestorePending = sid === null;
        if (currentHistoryOrigin !== "bare") {
          stampSessionFilterOrigin("bare");
          currentHistoryOrigin = "bare";
        }
      } else if (returningToRootSessionEntry) {
        sessions.resetFiltersForRoot({ preserveActiveSession: sid !== null });
        rootResetPending = true;
        rootDetailOpened = sid !== null;
        bareDeepLinkProvenance = false;
        bareDeepLinkSeededParams = null;
        rootDetailDateRestoreSuppressed = true;
        rootDetailExitDateRestorePending = sid === null;
      } else if (enteringUnfilteredSessionDetail) {
        sessions.restoreSavedFilters({
          preserveActiveSession: isPopState && sid !== null,
        });
        clearRootFilterProvenance();
        if (currentHistoryOrigin !== "saved") {
          stampSessionFilterOrigin("saved");
          currentHistoryOrigin = "saved";
        }
      } else if (
        !rootLanding &&
        !hasSessionFilterParams &&
        route === "sessions" &&
        sid === null &&
        enteringSessions &&
        rootResetPending &&
        !rootDetailOpened
      ) {
        sessions.restoreSavedFilters();
        clearRootFilterProvenance();
      } else if (hasSessionFilterParams) {
        if (!matchesBareSeededParams) {
          if (rootResetPending) {
            effectiveParams = sessionEntryDateParams(params) ?? params;
            if (!filterParamsEqual(params, effectiveParams)) {
              router.replaceParams(effectiveParams);
            }
          }
          clearRootFilterProvenance();
        }
      } else if (rootResetPending && !persistenceHeld) {
        clearRootFilterProvenance();
      }
      if (
        !enteringBareSessionEntry &&
        !returningToRootSessionEntry &&
        !isPopState &&
        rootResetPending &&
        sessions.filterPersistenceHeld &&
        route === "sessions" &&
        !rootLanding
      ) {
        const derivedOrigin: SessionFilterOrigin = bareDeepLinkProvenance
          ? "bare"
          : "root";
        if (currentHistoryOrigin !== derivedOrigin) {
          stampSessionFilterOrigin(derivedOrigin);
          currentHistoryOrigin = derivedOrigin;
        }
      }
      if (
        !enteringBareSessionEntry &&
        !returningToRootSessionEntry &&
        !isPopState &&
        enteringSessionsRoute &&
        !wasRootLanding &&
        route === "sessions" &&
        sid !== null &&
        !hasSessionFilterParams
      ) {
        if (currentHistoryOrigin !== "saved") {
          stampSessionFilterOrigin("saved");
          currentHistoryOrigin = "saved";
        }
      }
      if (leavingSessionsRoute) {
        rootDetailOpened = false;
        bareDeepLinkProvenance = false;
        bareDeepLinkSeededParams = null;
        rootDetailDateRestoreSuppressed = false;
        rootDetailExitDateRestorePending = false;
      } else if (openingRootDerivedDetail) {
        rootDetailOpened = true;
        rootDetailDateRestoreSuppressed = true;
        rootDetailExitDateRestorePending = false;
      } else if (
        closingRootDetail &&
        !rootLanding &&
        (!hasSessionFilterParams || matchesBareSeededParams)
      ) {
        rootDetailOpened = false;
        rootDetailDateRestoreSuppressed = true;
        rootDetailExitDateRestorePending = true;
      }
      previousSessionId = sid;
      if (
        route === "sessions" &&
        hasFilterParams(effectiveParams) &&
        !enteringBareSessionEntry &&
        !returningToRootSessionEntry &&
        !matchesBareSeededParams &&
        (!sid || enteringSessions || isPopState)
      ) {
        sessions.initFromParams(effectiveParams, {
          preserveActiveSession: isPopState && sid !== null,
        });
      }
      if (enteringBareSessionEntry) {
        const entryParams = bareSessionEntryDateParams(effectiveParams);
        if (entryParams) {
          bareDeepLinkSeededParams = entryParams;
          if (!filterParamsEqual(effectiveParams, entryParams)) {
            router.replaceParams(entryParams, {
              historyState: withSessionFilterOrigin(window.history.state, "bare"),
            });
          }
        } else {
          bareDeepLinkSeededParams = null;
          if (hasSessionDateIntent(effectiveParams)) {
            router.replaceParams(stripSessionDateParams(effectiveParams), {
              historyState: withSessionFilterOrigin(window.history.state, "bare"),
            });
          }
        }
      } else if (
        enteringSessions &&
        !rootLanding &&
        !returningToRootSessionEntry
      ) {
        const explicitState = sessionParamsToPanelDate(effectiveParams);
        if (explicitState) yokedDates.updateFromPanel(explicitState);
        const entryParams =
          explicitState?.mode === "rolling"
            ? applySessionDateState(explicitState, effectiveParams)
            : sessionEntryDateParams(effectiveParams);
        if (entryParams) router.replaceParams(entryParams);
      }
      if (route === "sessions") {
        sessions.load();
      }
      sessions.loadProjects();
      sessions.loadAgents();
      sessions.loadMachines();
    });
  });

  // The active session clears before the URL sync clears the routed id. Mark
  // the root-detail exit before AnalyticsPage remounts for that transition.
  $effect.pre(() => {
    const activeSessionId = sessions.activeSessionId;
    untrack(() => {
      const activeSessionChanged =
        previousActiveSessionId !== activeSessionId;
      const hadActiveSession = previousActiveSessionId !== null;
      previousActiveSessionId = activeSessionId;
      if (
        activeSessionChanged &&
        hadActiveSession &&
        activeSessionId === null &&
        router.route === "sessions" &&
        router.sessionId !== null &&
        rootDetailDateRestoreSuppressed
      ) {
        rootDetailExitDateRestorePending = true;
      }
    });
  });

  // Deep-link: select and hydrate the routed session. Tracking
  // activeSession (not just the URL) makes hydration self-healing:
  // if a sidebar reload rebuilds the list mid-flight and the routed
  // row is lost or reverts to index-only, this re-fires and
  // re-hydrates. Refires caused by session-state changes (rather
  // than a URL change) act only while the routed session is still
  // the active one, so a newer local selection that has not synced
  // to the URL yet is never snapped back. navigateToSession dedupes
  // in-flight requests, and a failed fetch changes no state this
  // effect tracks, so this cannot loop.
  let lastRoutedSessionId: string | null = null;
  $effect(() => {
    const sid = router.sessionId;
    const hydrated = sessions.activeSession !== undefined;
    untrack(() => {
      if (!sid) {
        lastRoutedSessionId = null;
        return;
      }
      const sidChanged = sid !== lastRoutedSessionId;
      lastRoutedSessionId = sid;
      if (sidChanged) {
        if (sid !== sessions.activeSessionId || !hydrated) {
          void sessions.navigateToSession(sid);
        }
      } else if (sid === sessions.activeSessionId && !hydrated) {
        void sessions.navigateToSession(sid);
      }
    });
  });

  onMount(setupTelemetryReporting);

  // Telemetry: one session_viewed per transcript visit, sent once the
  // session's metadata hydrates. The store keeps the active id while
  // another page shows, so leaving the transcript resets the visit.
  let viewedSessionId: string | null = null;
  let selectedSessionId: string | null = null;
  $effect(() => {
    const route = router.route;
    const activeId = sessions.activeSessionId;
    const session = sessions.activeSession;
    const routedId = router.sessionId;
    untrack(() => {
      if (activeId !== selectedSessionId) {
        selectedSessionId = activeId;
        viewedSessionId = null;
      }
      if (route !== "sessions" || activeId === null) {
        viewedSessionId = null;
        return;
      }
      // Wait for the URL to name the session, so a stale selection left from another page is not counted.
      if (session && session.id === activeId && routedId === activeId && activeId !== viewedSessionId) {
        viewedSessionId = activeId;
        reportTelemetry("session_viewed", { agent: session.agent });
      }
    });
  });

  function reportScreenView(): void {
    if (settings.needsAuth && router.route !== "settings") return;
    const screen = router.route === "token-usage" ? "usage" : router.route;
    reportTelemetry("screen_viewed", { screen, surface: "web" });
  }

  $effect(() => {
    reportScreenView();
  });

  // Telemetry: one analytics_viewed per analytics page visit; token-usage is the usage page.
  let lastAnalyticsPage: string | null = null;
  $effect(() => {
    const route = router.route;
    let page: string | null = null;
    if (route === "usage" || route === "token-usage") {
      page = "usage";
    } else if (route === "activity" || route === "trends" || route === "quality") {
      page = route;
    }
    untrack(() => {
      if (page !== null && page !== lastAnalyticsPage) {
        reportTelemetry("analytics_viewed", { page });
      }
      lastAnalyticsPage = page;
    });
  });

  // Deep-link: clear the selection when the URL drops its session.
  // Tracks the route alongside the session id: entering bare /sessions
  // from a non-session page leaves the id null both sides, so a
  // session-id-only dependency would not rerun and a stale active
  // session would keep showing instead of the list. Route is
  // authoritative URL state that local selection does not mutate, so
  // tracking it cannot trigger a spurious deselect.
  $effect(() => {
    const sid = router.sessionId;
    const route = router.route;
    untrack(() => {
      if (
        !sid && route === "sessions" &&
        sessions.activeSessionId !== null
      ) {
        sessions.deselectSession();
      }
    });
  });

  let linkedMsgParam = $derived(router.params["msg"] ?? null);
  let linkedCallParam = $derived(router.params["call"]);
  let linkedToolUseId = $derived(router.params["tool_use_id"]);
  let linkedRevision = $derived(router.params["rev"]);
  let linkedFingerprint = $derived(router.params["fp"]);

  // Deep-link: apply the ?msg param. Kept separate from the
  // hydration effect above so scroll intent is not re-applied
  // every time hydration state changes.
  $effect(() => {
    const sid = router.sessionId;
    const msgParam = linkedMsgParam;
    const call = parseScrollCall(linkedCallParam, linkedToolUseId, linkedRevision, linkedFingerprint);
    untrack(() => {
      ui.linkedMessage = null;
      if (sid && !msgParam && ui.pendingScrollOrdinal === LAST_MESSAGE && ui.pendingScrollSession === sid) {
        // The link was dropped before it resolved, so cancel the pending jump.
        ui.clearScrollState();
      }
      if (!sid || !msgParam) return;
      if (msgParam === "last") {
        ui.pendingScrollOrdinal = LAST_MESSAGE;
        ui.pendingScrollSession = sid;
      } else if (/^-?\d+$/.test(msgParam)) {
        const ordinal = Number(msgParam);
        ui.linkedMessage = { sessionId: sid, ordinal };
        ui.scrollToOrdinal(ordinal, sid, call);
      }
    });
  });

  // Resolve msg=last once messages are loaded.
  $effect(() => {
    const pending = ui.pendingScrollOrdinal;
    const loading = messages.loading;
    const msgs = messages.messages;
    // A complete history or a newest-first window includes the final message.
    const hasLast = messages.historyComplete || messages.hasOlder;
    untrack(() => {
      if (pending !== LAST_MESSAGE || loading || !hasLast || msgs.length === 0) return;
      const target = ui.pendingScrollSession;
      // Only the msg=last link queues this sentinel, and it always names its session.
      if (target === null || target !== messages.sessionId) return;
      const lastOrdinal = msgs[msgs.length - 1]!.ordinal;
      // Reveal the last message even if the filters would hide it, like a numeric link.
      ui.linkedMessage = { sessionId: target, ordinal: lastOrdinal };
      ui.scrollToOrdinal(lastOrdinal, target);
    });
  });

  // Sync active session to URL.
  $effect(() => {
    const activeId = sessions.activeSessionId;
    const currentUrlSessionId = router.sessionId;
    const filterParams = sessionFilterRouteParams();
    const filterParamsSignature = JSON.stringify(filterParams);
    untrack(() => {
      if (router.route !== "sessions") {
        lastDetailFilterParamsSignature = null;
        return;
      }
      if (activeId) {
        const nextParams = sessionRouteParamsForFilters(
          filterParams,
          router.params,
        );
        if (activeId === currentUrlSessionId) {
          if (
            lastDetailFilterParamsSignature !== null &&
            lastDetailFilterParamsSignature !== filterParamsSignature &&
            !filterParamsEqual(router.params, nextParams)
          ) {
            clearYokeForClearedSessionDates(nextParams);
            router.replaceParams(nextParams);
          }
          lastDetailFilterParamsSignature = filterParamsSignature;
          return;
        }
        clearYokeForClearedSessionDates(nextParams);
        router.navigateToSession(activeId, nextParams);
        lastDetailFilterParamsSignature = filterParamsSignature;
      } else {
        if (currentUrlSessionId === null) {
          lastDetailFilterParamsSignature = null;
          return;
        }
        const filterChangedOnDetail =
          lastDetailFilterParamsSignature !== null &&
          lastDetailFilterParamsSignature !== filterParamsSignature;
        const nextParams = filterChangedOnDetail
          ? sessionRouteParamsForFilters(
              filterParams,
              router.params,
            )
          : sessionRouteParamsForDetailExit(
              filterParams,
              router.params,
            );
        clearYokeForClearedSessionDates(nextParams);
        router.navigateFromSession(nextParams);
        lastDetailFilterParamsSignature = null;
      }
    });
  });

  // URL write-back: keep query string in sync with filter state
  // when on /sessions with no session selected, so users can
  // share/bookmark the view and the URL reflects what's shown.
  // Tracks route so a tab switch back to /sessions also syncs
  // the URL with localStorage-restored filters.
  $effect(() => {
    const route = router.route;
    const rootLanding = router.isRootPath && !hasFilterParams(router.params);
    const sessionFilterParams = sessionFilterRouteParams();
    const newParams = sessionRouteParamsForFilters(
      sessionFilterParams,
      router.params,
    );
    untrack(() => {
      if (route !== "sessions") return;
      if (router.sessionId) return;
      if (rootLanding && Object.keys(sessionFilterParams).length === 0) {
        return;
      }
      if (rootLanding) {
        clearYokeForClearedSessionDates(newParams);
        router.navigateToSessions(newParams);
        return;
      }
      if (!router.isRootPath && filterParamsEqual(router.params, newParams)) {
        return;
      }
      if (
        rootResetPending &&
        bareDeepLinkProvenance &&
        sessions.filterPersistenceHeld &&
        bareDeepLinkSeededParams !== null &&
        filterParamsEqual(newParams, bareDeepLinkSeededParams)
      ) {
        router.replaceParams(newParams, {
          historyState: withSessionFilterOrigin(window.history.state, "bare"),
        });
        return;
      }
      clearYokeForClearedSessionDates(newParams);
      router.replaceParams(newParams);
    });
  });

  function showAbout() {
    if (ui.activeModal === "resync" && sync.syncing) return;
    ui.activeModal = "about";
  }

  $effect(() => {
    const saveError = settings.saveError;
    if (saveError) {
      untrack(() => showFlash(saveError, { tone: "danger" }));
    }
  });

  onMount(() => {
    settings.load();
    starred.load();
    void sessionEndMarks.load();
    void sessionContinuations.load();
    sync.loadStatus();
    sync.loadStats(sessions.metadataParams);
    sync.loadVersion();
    sync.checkForUpdate();
    sync.startPolling();

    const healthCleanup = setupVisibilityHealthCheck({
      onBackendDegraded: () => sync.markBackendDegraded(),
    });

    window.addEventListener("show-about", showAbout);
    const copyCleanup = registerMarkdownSelectionCopy(document);
    const cleanup = registerShortcuts({
      navigateMessage,
      navigateUserPrompt,
    });
    return () => {
      healthCleanup();
      cleanup();
      copyCleanup();
      window.removeEventListener("show-about", showAbout);
      sync.stopPolling();
      sync.unwatchSession();
    };
  });

</script>

<svelte:head><title>{title}</title></svelte:head>

<FlashBanner toneLabels={{ danger: m.settings_save_error_label() }} />

{#if settings.needsAuth && router.route !== "settings"}
  <div class="auth-overlay">
    <div class="auth-card">
      <AuthPrompt />
    </div>
  </div>
{:else}

<AppHeader />

{#if router.route === "usage" || router.route === "token-usage"}
  <div class="page-scroll">
    <UsagePage />
  </div>
{:else if router.route === "activity"}
  <div class="page-scroll">
    <ActivityPage />
  </div>
{:else if router.route === "trends"}
  <div class="page-scroll">
    <TrendsPage />
  </div>
{:else if router.route === "recall"}
  <div class="page-scroll">
    <RecallPage />
  </div>
{:else if router.route === "quality"}
  <div class="page-scroll">
    <QualityPage />
  </div>
{:else if router.route === "pinned"}
  <div class="page-scroll">
    <PinnedPage />
  </div>
{:else if router.route === "trash"}
  <div class="page-scroll">
    <TrashPage />
  </div>
{:else if router.route === "recent-edits"}
  <div class="page-scroll">
    <RecentEditsPage />
  </div>
{:else if router.route === "data"}
  <div class="fixed-page-host">
    <DataPage />
  </div>
{:else if router.route === "settings"}
  <div class="fixed-page-host settings-page-host">
    <SettingsPage />
  </div>
{:else}
  <ThreeColumnLayout>
    {#snippet sidebar()}
      <SessionList />
    {/snippet}

    {#snippet content()}
      {#if sessions.activeSessionId}
        {@const session = sessions.activeSession}
        <SessionBreadcrumb
          session={session}
          onBack={() => sessions.deselectSession()}
        />
        {#if session?.deleted_at}
          <StateNotice
            class="session-trashed-notice"
            role="status"
            description={m.session_trashed_notice()}
          >
            {#snippet icon()}
              <TrashIcon size="15" strokeWidth="1.8" />
            {/snippet}
            {#snippet actions()}
              <Button
                size="sm"
                surface="soft"
                label={m.trash_restore()}
                disabled={restoringTrashedSession}
                onclick={() => void handleRestoreActiveSession(session.id)}
              />
            {/snippet}
          </StateNotice>
        {/if}
        {#if !remoteLiveAllowed && sync.serverVersion}
          <StateNotice
            class="session-live-notice"
            role="status"
            description={m.settings_remote_live_updates_unavailable({
              apiVersion: String(sync.serverVersion.api_version),
              requiredVersion: String(LIVE_SESSION_API_VERSION),
            })}
          />
        {/if}
        <MessageList bind:this={messageListRef} />
      {:else if sessions.archiveEmpty}
        <EmptyArchivePanel />
      {:else if !ui.dashboardOpened}
        <DashboardLauncher />
      {:else}
        <AnalyticsPage
          suppressSessionDateRestore={rootDetailDateRestoreSuppressed}
          suppressSessionDateRefresh={rootResetPending}
          onSessionDateRestoreSuppressed={
            rootDetailExitDateRestorePending
              ? clearRootDetailDateRestoreSuppressed
              : undefined
          }
        />
      {/if}
    {/snippet}

    {#snippet vitals()}
      {#if sessions.activeSessionId}
        <!-- The tree reads skip trashed sessions, and the continuation
             tree edits links, so a trashed session shows neither. -->
        {#if sessions.activeSessionTrashed === false}
          <SessionRelationshipTree sessionId={sessions.activeSessionId} />
          <SessionContinuationTree
            sessionId={sessions.activeSessionId}
            session={sessions.activeSession}
          />
        {/if}
        <SessionVitals
          sessionId={sessions.activeSessionId}
          session={sessions.activeSession}
          timingReadable={sessions.activeSessionTrashed === false}
          onFilterLabel={(label) => sessions.addLabelFilter(label)}
        />
      {/if}
    {/snippet}
  </ThreeColumnLayout>
{/if}

<StatusBar />
<PerfDebugPanel />

{#if ui.activeModal === "about"}
  <AboutModal />
{/if}

{#if ui.activeModal === "commandPalette"}
  <CommandPalette />
{/if}

{#if ui.activeModal === "goToSession"}
  <GoToSessionModal />
{/if}

{#if ui.activeModal === "shortcuts"}
  <ShortcutsModal />
{/if}

{#if ui.activeModal === "publish"}
  <PublishModal />
{/if}

{#if ui.activeModal === "resync"}
  <ResyncModal />
{/if}

{#if ui.activeModal === "update"}
  <UpdateModal />
{/if}

{#if ui.activeModal === "confirmDelete"}
  <ConfirmDeleteModal />
{/if}

{#if ui.activeModal === "inputTree" && sessions.activeSessionId}
  <InputTreeModal sessionId={sessions.activeSessionId} />
{/if}

{/if}

{#if sessions.recentlyDeleted.length > 0}
  <!-- kit-ui-check-ignore: undo toast sits at the bottom with an inline restore action; kit-ui FlashBanner sits at the top. The fork keeps the toast's own look, without upstream's bordered Undo and close buttons. -->
  <div class="undo-toast">
    <span>{m.app_undo_session_deleted()}</span>
    <button
      class="undo-btn"
      onclick={async (e) => {
        const btn = e.currentTarget;
        if (btn.disabled) return;
        const last = sessions.recentlyDeleted[sessions.recentlyDeleted.length - 1];
        if (!last) return;
        btn.disabled = true;
        try {
          await sessions.restoreRecentlyDeleted(last);
        } catch {
          // restore failed — toast will remain
        } finally {
          btn.disabled = false;
        }
      }}
    >
      {m.app_undo_undo()}
    </button>
  </div>
{/if}

<style>
  .page-scroll {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
  }

  /* Match the transcript's reading column. */
  :global(.session-live-notice),
  :global(.session-trashed-notice) {
    --column-inset: calc((100% - var(--reading-column)) / 2);
    flex-shrink: 0;
    margin: 8px max(12px, var(--column-inset)) 0;
  }

  :global(.session-trashed-notice) {
    align-items: center;
  }

  :global(.session-trashed-notice .state-notice__icon) {
    margin-top: 0;
  }

  :global(.session-live-notice .state-notice__description) {
    color: var(--accent-amber, #f59e0b);
  }

  /* Settings and Data scroll inside their own panes. Keep these hosts apart from
     .page-scroll because a stable gutter would also apply to hidden overflow. */
  .fixed-page-host {
    flex: 1;
    min-height: 0;
    display: flex;
    overflow: hidden;
  }

  /* kit-ui-check-ignore: undo toast sits at the bottom with an inline restore action; kit-ui FlashBanner sits at the top. */
  .undo-toast {
    position: fixed;
    bottom: 40px;
    left: 50%;
    transform: translateX(-50%);
    display: flex;
    align-items: center;
    gap: 12px;
    /* Without this, left: 50% leaves it half a phone's width to lay out in. */
    width: max-content;
    max-width: calc(100vw - 32px);
    background: var(--bg-surface);
    border: 1px solid var(--border-default);
    border-radius: 8px;
    padding: 10px 18px;
    box-shadow: 0 6px 24px var(--overlay-bg);
    z-index: var(--z-overlay);
    font-size: 13px;
    color: var(--text-primary);
    animation: slide-up 0.2s ease-out;
  }

  @keyframes slide-up {
    from {
      opacity: 0;
      transform: translateX(-50%) translateY(10px);
    }
    to {
      opacity: 1;
      transform: translateX(-50%) translateY(0);
    }
  }

  .undo-btn {
    background: none;
    border: none;
    color: var(--accent-blue);
    font-size: 13px;
    font-weight: 600;
    cursor: pointer;
    padding: 2px 6px;
    border-radius: 4px;
  }

  .undo-btn:hover {
    background: color-mix(in srgb, var(--accent-blue) 12%, transparent);
  }

  .auth-overlay {
    display: flex;
    align-items: center;
    justify-content: center;
    height: 100vh;
    background: var(--bg-default);
  }

  .auth-card {
    text-align: center;
    max-width: 420px;
    padding: 32px 24px;
    background: var(--bg-surface);
    border: 1px solid var(--border-default);
    border-radius: 12px;
    box-shadow: var(--shadow-lg);
  }
</style>

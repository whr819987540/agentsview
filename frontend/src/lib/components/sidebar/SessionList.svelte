<script lang="ts">
  import { onDestroy, onMount, tick, untrack } from "svelte";
  import { showFlash } from "@kenn-io/kit-ui";
  import { oneOf } from "../../utils/settings.js";
  import { desktopSetting } from "../../api/desktopPreferences.js";
  import { m } from "../../i18n/index.js";
  import { sessions } from "../../stores/sessions.svelte.js";
  import type { SessionGroup } from "../../stores/sessionGroups.js";
  import { ui } from "../../stores/ui.svelte.js";
  import { starred } from "../../stores/starred.svelte.js";
  import { sessionFolders } from "../../stores/sessionFolders.svelte.js";
  import { sessionContinuations } from "../../stores/sessionContinuations.svelte.js";
  import { sessionEndMarks } from "../../stores/sessionEndMarks.svelte.js";
  import SessionItem from "./SessionItem.svelte";
  import SessionFolderRow from "./SessionFolderRow.svelte";
  import SessionFilterControl from "../filters/SessionFilterControl.svelte";
  import SidebarToggleButton from "../layout/SidebarToggleButton.svelte";
  import {
    ChevronDownIcon,
    ChevronRightIcon,
    ChevronsDownUpIcon,
    ChevronsUpDownIcon,
    FolderIcon,
    FolderPlusIcon,
    UserRoundIcon,
    UsersRoundIcon,
  } from "../../icons.js";
  import { TrashIcon, CheckIcon } from "../../icons.js";
  import { formatNumber } from "../../utils/format.js";
  import { agentColor } from "../../utils/agents.js";
  import { registerSessionList } from "../../utils/arrow-target.js";
  import LoadError from "../shared/LoadError.svelte";
  import {
    type DisplayItem,
    type ExpandTarget,
    type FolderView,
    type GroupMode,
    ITEM_HEIGHT,
    OVERSCAN,
    STORAGE_KEY_GROUP,
    getLegacyGroupMode,
    adjacentVisibleSessionId,
    assignGroupFolders,
    buildGroupSections,
    buildDisplayItems,
    bulkExpandKeys,
    childNodeKey,
    computeTotalSize,
    expandKeysToReveal,
    filterGroupSessions,
    findStart,
    groupPrimary,
    subagentDescendantMatcher,
    toggleExpandInSet,
    visualTreeDepth,
  } from "./session-list-utils.js";
  import { endSidebarDrag, isFolderDrag, sidebarDragFor } from "./session-drag.js";
  import TreeGuides from "../shared/TreeGuides.svelte";

  const EXPANDED_FOLDERS_KEY = "agentsview-sidebar-expanded-folders";

  function readExpandedFolders(): Set<number> {
    try {
      const raw = localStorage?.getItem(EXPANDED_FOLDERS_KEY);
      const ids: unknown = raw ? JSON.parse(raw) : [];
      if (Array.isArray(ids)) {
        return new Set(ids.filter((id): id is number => Number.isInteger(id)));
      }
    } catch {
      // Corrupt or unavailable storage: start with folders collapsed.
    }
    return new Set();
  }

  let containerRef: HTMLDivElement | undefined = $state(undefined);
  let scrollTop = $state(0);
  // Suppress infinite-scroll loadMore() at the offset landed by programmatic
  // reveal of an appended deep-linked session so pagination does not insert
  // newer rows above it and push it off screen before the user scrolls.
  let revealScrollTop: number | null = $state(null);
  let viewportHeight = $state(0);
  let scrollRaf: number | null = $state(null);

  const groupSetting = desktopSetting<GroupMode>(
    "groupMode", STORAGE_KEY_GROUP, getLegacyGroupMode(), oneOf(["none", "agent", "project"]),
  );
  let groupMode: GroupMode = $state(groupSetting.value);
  // Sections start collapsed when grouping is enabled. "Expand all" makes
  // open the default, so sections that load later open too. The labels in
  // toggledSections differ from the default.
  let sectionsExpanded = $state(false);
  let toggledSections: Set<string> = $state(new Set());
  // Track which continuation chains are expanded.
  let expandedGroups: Set<string> = $state(new Set());
  // Folders start collapsed; the expanded ones are remembered per browser.
  let expandedFolders: Set<number> = $state(readExpandedFolders());
  let renamingFolderId: number | null = $state(null);
  // Folder a dragged session or folder would land in; null is the project
  // top level.
  let dropTarget: number | null | undefined = $state(undefined);
  let projectMenu: { x: number; y: number; project: string } | null = $state(null);
  let detachSidebar: (() => void) | null = null;
  let listNavigationEpoch = $state(0);

  function navigateVisibleSession(delta: number) {
    listNavigationEpoch++;
    const id = adjacentVisibleSessionId(
      displayItems,
      sessions.activeSessionId,
      delta,
    );
    if (id) sessions.selectSession(id);
  }

  onMount(() => {
    void sessionFolders.load();
    void sessionContinuations.refresh();
    detachSidebar = sessions.attachSidebar();
    const element = containerRef;
    if (!element) return;
    return registerSessionList(element, navigateVisibleSession);
  });

  $effect(() => {
    groupSetting.set(groupMode);
  });

  let groups = $derived.by(() => {
    let out = sessions.groupedSessions;
    if (!ui.agentFilterWholeTree && sessions.filters.agent) {
      const allowed = new Set(sessions.filters.agent.split(",").filter(Boolean));
      out = filterGroupSessions(out, (s) => allowed.has(s.agent));
    }
    if (!starred.filterOnly) return out;
    return filterGroupSessions(out, (s) => starred.isStarred(s.id));
  });

  // Build grouped structure when groupMode is not "none".
  let groupSections = $derived.by(() =>
    buildGroupSections(groups, groupMode),
  );

  // Derive effective collapsed set synchronously so the first
  // render is already collapsed (no flicker).
  let collapsed = $derived.by(() => {
    if (groupMode === "none") return new Set<string>();
    return new Set(
      groupSections
        .map((s) => s.label)
        .filter((label) => toggledSections.has(label) === sectionsExpanded),
    );
  });

  // Folders show in project sections, or when the list is filtered to
  // one project.
  let folderProject = $derived(
    groupMode === "none" ? sessions.filters.project || null : null,
  );
  let folderView: FolderView | undefined = $derived.by(() => {
    if (groupMode !== "project" && folderProject === null) return undefined;
    const folderProjects = new Map(
      sessionFolders.folders.map((f) => [f.id, f.project]),
    );
    return {
      project: folderProject,
      foldersByProject: sessionFolders.foldersByProject,
      groupFolder: assignGroupFolders(
        groups,
        sessionFolders.folderIdBySession,
        folderProjects,
      ),
      expanded: expandedFolders,
    };
  });

  /** The folders of the projects the list shows. */
  let viewFolderIds = $derived.by(() => {
    const view = folderView;
    if (!view) return [];
    const projects =
      view.project !== null ? [view.project] : groupSections.map((s) => s.label);
    return projects.flatMap((project) =>
      (view.foldersByProject.get(project) ?? []).map((f) => f.id),
    );
  });

  // Build flat display items for virtual scrolling.
  let displayItems = $derived.by(() =>
    buildDisplayItems(
      groups,
      groupSections,
      groupMode,
      collapsed,
      expandedGroups,
      folderView,
      ui.alwaysShowYear,
    ),
  );

  // When include_children is enabled the API total includes
  // child/subagent sessions.  The header should show the count of
  // root-level groups the user actually sees in the sidebar.
  let totalCount = $derived(
    starred.filterOnly
      ? groups.reduce((n, g) => n + g.sessions.length, 0)
      : sessions.total,
  );
  let totalSize = $derived(computeTotalSize(displayItems));
  let visibleItems = $derived.by(() => {
    if (displayItems.length === 0) return [];
    const start = findStart(displayItems, scrollTop);
    const end = scrollTop + viewportHeight + OVERSCAN * ITEM_HEIGHT;
    const result: typeof displayItems = [];
    for (let i = start; i < displayItems.length; i++) {
      const item = displayItems[i]!;
      if (item.top > end) break;
      result.push(item);
    }
    return result;
  });

  function setGroupMode(mode: GroupMode) {
    groupMode = mode;
    sectionsExpanded = false;
    toggledSections = new Set();
  }

  function toggleGroupByAgent() {
    setGroupMode(groupMode === "agent" ? "none" : "agent");
  }

  function toggleGroupByProject() {
    setGroupMode(groupMode === "project" ? "none" : "project");
  }

  function toggleGroup(label: string) {
    const next = new Set(toggledSections);
    if (next.has(label)) {
      next.delete(label);
    } else {
      next.add(label);
    }
    toggledSections = next;
  }

  function setFoldersExpanded(folderIds: readonly number[], expanded: boolean) {
    const changed = folderIds.filter((id) => expandedFolders.has(id) !== expanded);
    if (changed.length === 0) return;
    const next = new Set(expandedFolders);
    for (const id of changed) {
      if (expanded) next.add(id);
      else next.delete(id);
    }
    expandedFolders = next;
    try {
      localStorage?.setItem(EXPANDED_FOLDERS_KEY, JSON.stringify([...next]));
    } catch {
      // Storage full or unavailable: the state lasts for this page only.
    }
  }

  /** The sessions a root row files into a folder, primary first. */
  function folderSessionIds(group: SessionGroup): string[] {
    const members = group.allSessions ?? group.sessions;
    return [
      group.primarySessionId,
      ...members.map((s) => s.id).filter((id) => id !== group.primarySessionId),
    ];
  }

  /** Create a folder at the project's top level, or inside parentId, and
   *  open its name editor. */
  async function createFolder(project: string, parentId: number | null = null) {
    projectMenu = null;
    try {
      const folder = await sessionFolders.create(
        project,
        sessionFolders.availableName(project, m.sidebar_folder_default_name()),
        parentId,
      );
      if (groupMode !== "none" && collapsed.has(project)) toggleGroup(project);
      if (parentId !== null) {
        setFoldersExpanded([parentId, ...sessionFolders.ancestorIds(parentId)], true);
      }
      renamingFolderId = folder.id;
      await tick();
      const row = displayItems.find((it) => it.id === `folder:${folder.id}`);
      if (row && containerRef) {
        const viewTop = containerRef.scrollTop;
        const viewBottom = viewTop + containerRef.clientHeight;
        if (row.top < viewTop || row.top + row.height > viewBottom) {
          containerRef.scrollTop = Math.max(0, row.top - ITEM_HEIGHT);
        }
      }
    } catch {
      showFlash(m.sidebar_folder_save_failed(), { tone: "danger" });
    }
  }

  function acceptedDrag(e: DragEvent, item: DisplayItem) {
    if (item.dropFolderId === undefined || !sessionFolders.editable) return null;
    const drag = sidebarDragFor(e);
    if (!drag || drag.project !== item.dropProject) return null;
    // A folder cannot go into itself or one of its subfolders.
    if (
      isFolderDrag(drag) &&
      item.dropFolderId !== null &&
      sessionFolders.subtreeIds(drag.folderId).has(item.dropFolderId)
    ) {
      return null;
    }
    return drag;
  }

  function handleDragOver(e: DragEvent, item: DisplayItem) {
    if (!acceptedDrag(e, item)) return;
    e.preventDefault();
    if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
    dropTarget = item.dropFolderId;
  }

  function handleDragLeave(e: DragEvent, item: DisplayItem) {
    const into = e.relatedTarget;
    if (into instanceof Node && (e.currentTarget as Node).contains(into)) return;
    if (dropTarget === item.dropFolderId) dropTarget = undefined;
  }

  async function handleDrop(e: DragEvent, item: DisplayItem) {
    const drag = acceptedDrag(e, item);
    dropTarget = undefined;
    endSidebarDrag();
    if (!drag || item.dropFolderId === undefined) return;
    e.preventDefault();
    const target = item.dropFolderId;
    if (isFolderDrag(drag)) {
      if (target === sessionFolders.parentId(drag.folderId)) return;
      try {
        await sessionFolders.moveFolder(drag.folderId, target);
      } catch {
        showFlash(m.sidebar_folder_move_folder_failed(), { tone: "danger" });
      }
      return;
    }
    if (target === sessionFolders.folderIdForSessions(drag.project, drag.sessionIds)) {
      return;
    }
    try {
      if (target === null) {
        await sessionFolders.removeSessions(drag.sessionIds);
      } else {
        await sessionFolders.moveSessions(target, drag.sessionIds);
      }
    } catch {
      showFlash(m.sidebar_folder_move_failed(), { tone: "danger" });
    }
  }

  $effect(() => {
    if (!projectMenu) return;
    function close() {
      projectMenu = null;
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        // Claim the key so the global Escape does not also leave the session.
        e.preventDefault();
        close();
      }
    }
    const id = setTimeout(() => {
      document.addEventListener("click", close, { once: true });
      document.addEventListener("contextmenu", close, { once: true });
    }, 0);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      clearTimeout(id);
      document.removeEventListener("click", close);
      document.removeEventListener("contextmenu", close);
      document.removeEventListener("keydown", onKeyDown);
    };
  });

  function mountOverlay(node: HTMLElement) {
    document.body.appendChild(node);
    return {
      destroy() {
        node.remove();
      },
    };
  }

  function handleContinuationLinked(parentId: string, childId: string) {
    void tick().then(() => {
      const owner = groups.find(
        (g) =>
          g.sessions.some((s) => s.id === childId) ||
          g.sessions.some((s) => s.id === parentId),
      );
      if (!owner) return;
      const keys = owner.sessions.some((s) => s.id === childId)
        ? expandKeysToReveal(owner, childId)
        : [
            owner.key,
            ...expandKeysToReveal(owner, parentId),
            ...(parentId !== owner.primarySessionId
              ? [childNodeKey(owner.key, parentId)]
              : []),
          ];
      if (keys.some((key) => !expandedGroups.has(key))) {
        expandedGroups = new Set([...expandedGroups, ...keys]);
      }
    });
  }

  function toggleExpand(g: SessionGroup, target: ExpandTarget) {
    expandedGroups = toggleExpandInSet(expandedGroups, g, target);
  }

  // "Expand all" and "Collapse all" act on sections, folders, and session
  // chains, but never on subagents: a chain whose only children are
  // subagents stays closed, and each Subagents sub-group keeps its state.
  function expandAll() {
    sectionsExpanded = true;
    toggledSections = new Set();
    setFoldersExpanded(viewFolderIds, true);
    const next = new Set(expandedGroups);
    for (const g of groups) {
      for (const key of bulkExpandKeys(g)) next.add(key);
    }
    expandedGroups = next;
  }

  function collapseAll() {
    sectionsExpanded = false;
    toggledSections = new Set();
    setFoldersExpanded(viewFolderIds, false);
    expandedGroups = new Set(
      [...expandedGroups].filter((key) => key.startsWith("subagent:")),
    );
  }

  function isRowOpen(item: DisplayItem): boolean {
    if (item.type === "header") return !collapsed.has(item.label);
    if (item.type === "folder") return !!item.folder && expandedFolders.has(item.folder.id);
    return (
      item.type === "session" &&
      !item.isChild &&
      !!item.group &&
      item.group.sessions.length > 1 &&
      expandedGroups.has(item.group.key)
    );
  }

  function canRowOpen(item: DisplayItem): boolean {
    if (item.type === "header" || item.type === "folder") return true;
    return (
      item.type === "session" &&
      !item.isChild &&
      !!item.group &&
      bulkExpandKeys(item.group).length > 0
    );
  }

  // One header button: "Collapse all" while any listed row is open,
  // otherwise "Expand all" when a row can open.
  let bulkAction: "collapse" | "expand" | null = $derived.by(() => {
    if (displayItems.some(isRowOpen)) return "collapse";
    return displayItems.some(canRowOpen) ? "expand" : null;
  });

  function sessionForItem(item: DisplayItem) {
    if (item.type !== "session") return undefined;
    if (item.isChild) return item.session;
    return item.group ? groupPrimary(item.group) : undefined;
  }

  function needsVisibleHydration(item: DisplayItem): boolean {
    const session = sessionForItem(item);
    if (!session?.is_index_only || sessions.details.has(session.id)) return false;
    return !session.display_name;
  }

  function hydrationIdsForItems(items: DisplayItem[]): string[] {
    const ids: string[] = [];
    const seen = new Set<string>();
    for (const item of items) {
      if (!needsVisibleHydration(item)) continue;
      const id = sessionForItem(item)?.id;
      if (!id || seen.has(id)) continue;
      seen.add(id);
      ids.push(id);
    }
    return ids;
  }

  let pendingHydrationIds = $derived(hydrationIdsForItems(visibleItems));
  let sidebarLoaded = $derived(
    sessions.sidebarIndexVersion > 0 && !sessions.loading,
  );
  let visibleHydrated = $derived(
    sidebarLoaded && pendingHydrationIds.length === 0,
  );

  function requestHydration(ids: string[], version: number) {
    if (ids.length === 0) return;
    void sessions.hydrateVisibleSessions(ids, version);
  }

  $effect(() => {
    if (!containerRef) return;
    void ui.sidebarOpen;
    viewportHeight = containerRef.clientHeight;
    const ro = new ResizeObserver(() => {
      if (!containerRef) return;
      viewportHeight = containerRef.clientHeight;
    });
    ro.observe(containerRef);
    return () => ro.disconnect();
  });

  // Scroll to the active session when it changes (e.g. from
  // the command palette or a direct deep link). Expands collapsed
  // groups and scrolls the item into view. Waits for an in-flight
  // sidebar load and re-runs once the first sidebar index lands so a
  // single-row deep-link fetch does not latch scrollTop = 0 before the
  // full list arrives. Rebuilds that keep the active session in the
  // group it was revealed in do not re-trigger, so collapsing that
  // group keeps it collapsed. A rebuild that moves it to another group
  // reveals it again: a fork opened directly can load as its own group
  // before the sidebar index places it under its root. Folders that load
  // after the reveal can file the session into a closed one, so they reveal
  // it once more, unless the reader moved the list or closed its section by
  // then. Later folder changes do not: filing the open session into a closed
  // folder leaves that folder closed.
  let prevRevealedId: string | null = null;
  let prevRevealedGroupKey: string | null = null;
  let prevRevealedIndexed = false;
  let prevRevealedFolders = false;
  let revealedAtTop = 0;
  let movedBeforeFolders = false;
  $effect.pre(() => {
    // Checked before the folders reach the DOM: a list they make shorter
    // moves its own scroll position.
    if (!sessionFolders.loaded) return;
    untrack(() => {
      movedBeforeFolders =
        containerRef !== undefined &&
        Math.abs(containerRef.scrollTop - revealedAtTop) > 1;
    });
  });
  $effect(() => {
    const activeId = sessions.activeSessionId;
    if (!activeId) {
      prevRevealedId = null;
      prevRevealedGroupKey = null;
      prevRevealedIndexed = false;
      prevRevealedFolders = false;
      revealScrollTop = null;
      return;
    }
    const indexed = sessions.sidebarIndexVersion > 0;
    const foldersLoaded = sessionFolders.loaded;
    const revealed =
      activeId === prevRevealedId &&
      (prevRevealedIndexed || !indexed) &&
      groups.some(
        (g) =>
          g.key === prevRevealedGroupKey &&
          g.sessions.some((s) => s.id === activeId),
      );
    if (revealed) {
      if (prevRevealedFolders || !foldersLoaded) return;
      if (!folderView || movedBeforeFolders) {
        prevRevealedFolders = true;
        return;
      }
    }
    if (sessions.loading) return;
    if (!containerRef || !ui.sidebarOpen) return;
    // Track viewportHeight so reopening or resizing from 0px re-runs reveal,
    // while checking the live DOM height so a hidden display:none container
    // never latches prevRevealedId or desyncs virtual scrollTop.
    void viewportHeight;
    const clientHeight = containerRef.clientHeight;
    if (clientHeight <= 0) return;
    // Read displayItems inside the effect so Svelte tracks
    // it — needed to re-run after a group expansion.
    const items = displayItems;
    // Try to find the exact child row first (when expanded).
    let item = items.find(
      (it) =>
        it.type === "session" &&
        it.isChild &&
        it.session?.id === activeId,
    );
    // Fall back to the parent row only if the active session
    // IS the primary (visible as the root row). If it's a
    // child hidden in a collapsed subgroup, fall through to
    // the auto-expand path below instead.
    if (!item) {
      item = items.find(
        (it) =>
          it.type === "session" &&
          !it.isChild &&
          it.group?.primarySessionId === activeId,
      );
    }
    if (!item) {
      // Session may be hidden in a collapsed group section.
      // Expand it — the effect will re-run when displayItems
      // updates, and prevRevealedId is still unset so the
      // second pass will proceed to scroll.
      if (groupMode !== "none") {
        for (const section of groupSections) {
          const owns = section.groups.some((g) =>
            g.sessions.some((s) => s.id === activeId),
          );
          if (owns && collapsed.has(section.label)) {
            if (revealed) prevRevealedFolders = true;
            else toggleGroup(section.label);
            return;
          }
        }
      }
      // Session may be filed in a collapsed folder, or in a folder inside
      // a collapsed one.
      if (folderView) {
        const owner = groups.find((g) =>
          g.sessions.some((s) => s.id === activeId),
        );
        const folderId = owner && folderView.groupFolder.get(owner.key);
        if (folderId !== undefined) {
          const path = [folderId, ...sessionFolders.ancestorIds(folderId)];
          if (path.some((id) => !expandedFolders.has(id))) {
            setFoldersExpanded(path, true);
            return;
          }
        }
      }
      // Only a folder can have hidden a session already revealed; the reader
      // closed anything else.
      if (revealed) {
        prevRevealedFolders = true;
        return;
      }
      // Session may be inside a collapsed continuation chain or nested child.
      // Auto-expand the ancestor path to reveal it.
      for (const g of groups) {
        const match = g.sessions.find((s) => s.id === activeId);
        if (!match) continue;
        if (match.id === g.primarySessionId) break; // already primary
        const keys = expandKeysToReveal(g, match.id);
        // Write only when a key is new. This effect reads
        // expandedGroups, so a fresh Set on every pass would
        // re-run the effect until Svelte aborts the flush.
        if (keys.some((key) => !expandedGroups.has(key))) {
          expandedGroups = new Set([...expandedGroups, ...keys]);
        }
        return;
      }
      return;
    }
    // Item found — mark as revealed so subsequent
    // displayItems rebuilds don't re-trigger.
    prevRevealedId = activeId;
    prevRevealedGroupKey = item.group?.key ?? null;
    prevRevealedIndexed = indexed;
    prevRevealedFolders = foldersLoaded;
    const holdRevealScroll = sessions.isAppendedSession(activeId);
    const itemBottom = item.top + item.height;
    const viewTop = containerRef.scrollTop;
    const viewBottom = viewTop + clientHeight;
    if (item.top >= viewTop && itemBottom <= viewBottom) {
      revealedAtTop = viewTop;
      if (!holdRevealScroll) revealScrollTop = null;
      return;
    }
    const maxTop = Math.max(0, totalSize - clientHeight);
    const nextTop = Math.min(
      maxTop,
      Math.max(0, item.top - clientHeight / 2 + item.height / 2),
    );
    containerRef.scrollTop = nextTop;
    const landedTop = containerRef.scrollTop;
    revealedAtTop = landedTop;
    revealScrollTop = holdRevealScroll ? landedTop : null;
    scrollTop = landedTop;
  });

  // Explicit keyboard navigation (ArrowDown/ArrowUp or ]/[) releases any
  // appended-session reveal hold, including when already at the loaded tail.
  let lastNavigationEpoch: number | null = null;
  let lastListNavigationEpoch = 0;
  $effect(() => {
    const storeEpoch = sessions.navigationEpoch;
    const listEpoch = listNavigationEpoch;
    if (lastNavigationEpoch === null) {
      lastNavigationEpoch = storeEpoch;
      lastListNavigationEpoch = listEpoch;
      return;
    }
    if (
      storeEpoch !== lastNavigationEpoch ||
      listEpoch !== lastListNavigationEpoch
    ) {
      lastNavigationEpoch = storeEpoch;
      lastListNavigationEpoch = listEpoch;
      clearRevealScrollHold();
    }
  });

  $effect(() => {
    const version = sessions.sidebarIndexVersion;
    requestHydration(pendingHydrationIds, version);
  });

  $effect(() => {
    if (
      !containerRef ||
      !sessions.nextCursor ||
      sessions.loading ||
      scrollTop <= 0 ||
      viewportHeight <= 0 ||
      totalSize <= viewportHeight ||
      (revealScrollTop !== null && Math.abs(scrollTop - revealScrollTop) <= 1)
    ) {
      return;
    }
    const distanceToBottom = totalSize - (scrollTop + viewportHeight);
    if (distanceToBottom < ITEM_HEIGHT * 30) {
      void sessions.loadMore();
    }
  });

  // Clamp stale scrollTop when count shrinks.
  $effect(() => {
    if (!containerRef) return;
    const maxTop = Math.max(
      0,
      totalSize - containerRef.clientHeight,
    );
    if (scrollTop > maxTop) {
      scrollTop = maxTop;
      containerRef.scrollTop = maxTop;
      if (revealScrollTop !== null) revealScrollTop = maxTop;
    }
  });

  let batchDeleting = $state(false);

  let allVisibleSessionIds = $derived.by(() => {
    const ids: string[] = [];
    const seen = new Set<string>();
    for (const item of displayItems) {
      const session = sessionForItem(item);
      if (!session || seen.has(session.id)) continue;
      seen.add(session.id);
      ids.push(session.id);
    }
    return ids;
  });

  let allSelected = $derived(
    allVisibleSessionIds.length > 0 &&
    allVisibleSessionIds.every((id) => sessions.selectedIds.has(id)),
  );
  let visibleSelectedSessionIds = $derived(
    allVisibleSessionIds.filter((id) => sessions.selectedIds.has(id)),
  );

  async function handleBatchDelete() {
    if (batchDeleting) return;
    const ids = visibleSelectedSessionIds;
    if (ids.length === 0) return;
    batchDeleting = true;
    try {
      await sessions.batchDeleteSessions(ids);
    } catch {
      // silently fail
    } finally {
      batchDeleting = false;
    }
  }

  // Ranges follow the rendered order, so rows inside collapsed groups
  // and filtered-out sessions stay out of a shift-click range.
  function selectRangeTo(id: string) {
    sessions.selectRange(allVisibleSessionIds, id);
  }

  function handleSelectAllVisible() {
    if (allSelected) {
      sessions.clearSelection();
    } else {
      sessions.selectAll(allVisibleSessionIds);
    }
  }

  function clearRevealScrollHold() {
    if (revealScrollTop !== null) revealScrollTop = null;
  }

  $effect(() => {
    const el = containerRef;
    if (!el) return;
    el.addEventListener("wheel", clearRevealScrollHold, { passive: true });
    el.addEventListener("pointerdown", clearRevealScrollHold, { passive: true });
    el.addEventListener("touchmove", clearRevealScrollHold, { passive: true });
    return () => {
      el.removeEventListener("wheel", clearRevealScrollHold);
      el.removeEventListener("pointerdown", clearRevealScrollHold);
      el.removeEventListener("touchmove", clearRevealScrollHold);
    };
  });

  function handleScroll() {
    if (!containerRef) return;
    if (scrollRaf !== null) return;
    scrollRaf = requestAnimationFrame(() => {
      scrollRaf = null;
      if (!containerRef) return;
      const next = containerRef.scrollTop;
      if (revealScrollTop !== null && Math.abs(next - revealScrollTop) > 1) {
        revealScrollTop = null;
      }
      scrollTop = next;
    });
  }

  // Rows toggled from their end button keep their place while the user
  // is still working in the list: the pointer is over it, or keyboard
  // focus is in it.
  let pointerInList = false;

  function keyboardFocusInList(): boolean {
    const active = document.activeElement;
    if (!(active instanceof Element) || !containerRef?.contains(active)) return false;
    try {
      return active.matches(":focus-visible");
    } catch {
      return true;
    }
  }

  function handleListPointerLeave() {
    pointerInList = false;
    if (!keyboardFocusInList()) sessionEndMarks.releaseSortHolds();
  }

  function handleListFocusOut(e: FocusEvent) {
    const next = e.relatedTarget;
    if (next instanceof Node && containerRef?.contains(next)) return;
    if (!pointerInList) sessionEndMarks.releaseSortHolds();
  }

  onDestroy(() => {
    sessionEndMarks.releaseSortHolds();
    detachSidebar?.();
    detachSidebar = null;
    if (scrollRaf !== null) {
      cancelAnimationFrame(scrollRaf);
      scrollRaf = null;
    }
  });

  function groupToggleLabel(expanded: boolean, name: string): string {
    return expanded
      ? m.sidebar_collapse_group({ name })
      : m.sidebar_expand_group({ name });
  }
</script>

<div class="session-list-header">
  <span class="session-count">
    {m.sidebar_session_count({
      count: totalCount,
      countLabel: formatNumber(totalCount),
    })}
  </span>
  <div class="header-actions">
    {#if sessions.loading}
      <span class="loading-indicator">{m.sidebar_loading()}</span>
    {/if}
    {#if bulkAction}
      {@const bulkLabel =
        bulkAction === "collapse" ? m.sidebar_collapse_all() : m.sidebar_expand_all()}
      <button
        class="select-toggle-btn"
        onclick={bulkAction === "collapse" ? collapseAll : expandAll}
        title={bulkLabel}
        aria-label={bulkLabel}
      >
        {#if bulkAction === "collapse"}
          <ChevronsDownUpIcon size="12" strokeWidth="2" aria-hidden="true" />
        {:else}
          <ChevronsUpDownIcon size="12" strokeWidth="2" aria-hidden="true" />
        {/if}
      </button>
    {/if}
    <button
      class="select-toggle-btn"
      class:active={sessions.selectMode}
      onclick={() => sessions.toggleSelectMode()}
      title={sessions.selectMode ? m.sidebar_exit_multi_select() : m.sidebar_multi_select()}
      aria-label={sessions.selectMode ? m.sidebar_exit_multi_select() : m.sidebar_multi_select()}
    >
      <CheckIcon size="12" strokeWidth="2" aria-hidden="true" />
    </button>
    {#if folderProject && sessionFolders.editable}
      <button
        class="select-toggle-btn"
        onclick={() => void createFolder(folderProject!)}
        title={m.sidebar_folder_create()}
        aria-label={m.sidebar_folder_create()}
      >
        <FolderPlusIcon size="12" strokeWidth="2" aria-hidden="true" />
      </button>
    {/if}
    <SessionFilterControl
      {groupMode}
      onToggleGroupByAgent={toggleGroupByAgent}
      onToggleGroupByProject={toggleGroupByProject}
      onClearGroupMode={() => setGroupMode("none")}
      onClearExtra={() => sessions.setTerminationFilter("")}
      extraSections={statusFilterSection}
    />
    {#if !ui.isMobileViewport}
      <SidebarToggleButton placement="sidebar" />
    {/if}
    {#snippet statusFilterSection()}
      <div class="filter-section">
        <div class="filter-section-label">{m.sidebar_status()}</div>
        <div class="pill-buttons">
          <button
            class="pill-btn pill-btn--status-active"
            class:active={sessions.hasTerminationStatus("active")}
            onclick={() => sessions.toggleTerminationStatus("active")}
            title={m.sidebar_active_title()}
          >
            {m.sidebar_active()}
          </button>
          <button
            class="pill-btn pill-btn--status-stale"
            class:active={sessions.hasTerminationStatus("stale")}
            onclick={() => sessions.toggleTerminationStatus("stale")}
            title={m.sidebar_stale_title()}
          >
            {m.sidebar_stale()}
          </button>
          <button
            class="pill-btn pill-btn--status-unclean"
            class:active={sessions.hasTerminationStatus("unclean")}
            onclick={() => sessions.toggleTerminationStatus("unclean")}
            title={m.sidebar_unclean_title()}
          >
            {m.sidebar_unclean()}
          </button>
        </div>
      </div>
    {/snippet}
  </div>
</div>

{#if sessions.sidebarLoadError}
  <LoadError
    class="sidebar-load-error"
    message={sessions.sidebarLoadError}
    onRetry={() => void sessions.retrySidebar()}
  />
{/if}

{#if sessions.selectMode}
  <div class="batch-toolbar">
    <button
      class="batch-select-all-btn"
      onclick={handleSelectAllVisible}
      title={allSelected ? m.sidebar_clear_selection() : m.sidebar_select_all_visible()}
    >
      {allSelected ? m.sidebar_batch_clear() : m.sidebar_batch_all()}
    </button>
    <span class="batch-count">
      {m.sidebar_selected_count({
        countLabel: formatNumber(visibleSelectedSessionIds.length),
      })}
    </span>
    <button
      class="batch-delete-btn"
      onclick={handleBatchDelete}
      disabled={visibleSelectedSessionIds.length === 0 || batchDeleting}
      title={m.sidebar_move_selected_to_trash()}
    >
      <TrashIcon size="11" strokeWidth="2" aria-hidden="true" />
      {batchDeleting ? m.sidebar_deleting() : m.sidebar_delete()}
    </button>
    <button
      class="batch-cancel-btn"
      onclick={() => sessions.toggleSelectMode()}
      title={m.sidebar_exit_multi_select()}
    >
      {m.sidebar_cancel()}
    </button>
  </div>
{/if}

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div
  class="session-list-scroll"
  bind:this={containerRef}
  data-sidebar-loaded={sidebarLoaded}
  data-visible-hydrated={visibleHydrated}
  onscroll={handleScroll}
  ondragend={() => (dropTarget = undefined)}
  onpointerover={() => (pointerInList = true)}
  onpointerleave={handleListPointerLeave}
  onfocusout={handleListFocusOut}
>
  <div
    style="height: {totalSize}px; width: 100%; position: relative;"
  >
    {#each visibleItems as item (item.id)}
      <!-- svelte-ignore a11y_no_static_element_interactions -->
      <div
        style="position: absolute; top: 0; left: 0; width: 100%; height: {item.height}px; transform: translateY({item.top}px);"
        ondragover={(e) => handleDragOver(e, item)}
        ondragleave={(e) => handleDragLeave(e, item)}
        ondrop={(e) => void handleDrop(e, item)}
      >
        {#if item.type === "folder" && item.folder}
          {@const folderId = item.folder.id}
          <SessionFolderRow
            folder={item.folder}
            count={item.count}
            inset={item.inset ?? 0}
            expanded={expandedFolders.has(folderId)}
            editable={sessionFolders.editable}
            renaming={renamingFolderId === folderId}
            dropActive={dropTarget === folderId}
            onToggle={() => setFoldersExpanded([folderId], !expandedFolders.has(folderId))}
            onRenameStart={() => (renamingFolderId = folderId)}
            onRenameEnd={() => {
              if (renamingFolderId === folderId) renamingFolderId = null;
            }}
            onCreateSubfolder={() => void createFolder(item.folder!.project, folderId)}
          />
        {:else if item.type === "gap"}
          <div class="folder-gap" aria-hidden="true"></div>
        {:else if item.type === "header"}
          <button
            class="group-header"
            onclick={() => toggleGroup(item.label)}
            oncontextmenu={(e) => {
              if (groupMode !== "project" || !sessionFolders.editable) return;
              e.preventDefault();
              projectMenu = { x: e.clientX, y: e.clientY, project: item.label };
            }}
            title={groupToggleLabel(!collapsed.has(item.label), item.label)}
            aria-label={groupToggleLabel(!collapsed.has(item.label), item.label)}
          >
            {#if collapsed.has(item.label)}
              <ChevronRightIcon class="chevron" size="10" strokeWidth="2.5" aria-hidden="true" />
            {:else}
              <ChevronDownIcon class="chevron" size="10" strokeWidth="2.5" aria-hidden="true" />
            {/if}
            {#if groupMode === "agent"}
              <span
                class="group-dot"
                style:background={agentColor(item.label)}
              ></span>
            {:else}
              <FolderIcon class="project-icon" size="11" strokeWidth="1.8" aria-hidden="true" />
            {/if}
            <span class="group-name">{item.label}</span>
            <span class="group-count">{item.count}</span>
          </button>
        {:else if item.type === "subagent-group" && item.group}
          {@const subKey = item.expandKey ?? `subagent:${item.group.key}`}
          {@const subExpanded = expandedGroups.has(subKey)}
          <button
            class="sub-group-header"
            style:padding-left="{8 + visualTreeDepth(item.depth ?? 1) * 16 + (item.inset ?? 0) * 14}px"
            onclick={() =>
              toggleExpand(item.group!, {
                kind: "subagent-group",
                expandKey: subKey,
                memberSessionIds: item.memberSessionIds,
              })}
            title={groupToggleLabel(subExpanded, m.sidebar_subagents())}
            aria-label={groupToggleLabel(subExpanded, m.sidebar_subagents())}
          >
            {#if item.guides}
              <TreeGuides guides={item.guides} offset={(item.inset ?? 0) * 14} reach={3} />
            {/if}
            {#if subExpanded}
              <ChevronDownIcon class="sub-group-arrow" size="10" strokeWidth="2.5" aria-hidden="true" />
            {:else}
              <ChevronRightIcon class="sub-group-arrow" size="10" strokeWidth="2.5" aria-hidden="true" />
            {/if}
            <UserRoundIcon class="sub-group-icon" size="10" strokeWidth="2" aria-hidden="true" />
            <span class="sub-group-label">{m.sidebar_subagents()}</span>
            <span class="sub-group-count">({item.count})</span>
          </button>
        {:else if item.type === "team-group" && item.group}
          {@const teamKey = item.expandKey ?? `team:${item.group.key}`}
          {@const teamExpanded = expandedGroups.has(teamKey)}
          <button
            class="sub-group-header"
            style:padding-left="{8 + visualTreeDepth(item.depth ?? 1) * 16 + (item.inset ?? 0) * 14}px"
            onclick={() => toggleExpand(item.group!, { kind: "team-group", expandKey: teamKey })}
            title={groupToggleLabel(teamExpanded, m.sidebar_team())}
            aria-label={groupToggleLabel(teamExpanded, m.sidebar_team())}
          >
            {#if item.guides}
              <TreeGuides guides={item.guides} offset={(item.inset ?? 0) * 14} reach={3} />
            {/if}
            {#if teamExpanded}
              <ChevronDownIcon class="sub-group-arrow" size="10" strokeWidth="2.5" aria-hidden="true" />
            {:else}
              <ChevronRightIcon class="sub-group-arrow" size="10" strokeWidth="2.5" aria-hidden="true" />
            {/if}
            <UsersRoundIcon class="sub-group-icon" size="12" strokeWidth="2" aria-hidden="true" />
            <span class="sub-group-label">{m.sidebar_team()}</span>
            <span class="sub-group-count">({item.count})</span>
          </button>
        {:else if item.isChild && item.session}
          {@const childKey = item.expandKey}
          {@const childExpanded = childKey ? expandedGroups.has(childKey) : false}
          {@const subtree = item.subtreeSessions}
          <SessionItem
            session={item.session}
            continuationCount={subtree ? subtree.length : 1}
            groupSessionIds={subtree ? subtree.map((s) => s.id) : undefined}
            groupSessions={subtree && !childExpanded ? subtree : undefined}
            endMarkGroup={item.branch
              ? (item.group?.allSessions ?? item.group?.sessions)
              : undefined}
            hideAgent={groupMode === "agent"}
            hideProject={groupMode === "project"}
            compact
            branch={item.branch ?? false}
            logicalContinuation={item.logicalContinuation ?? false}
            alignSession={item.group ? groupPrimary(item.group) : undefined}
            expanded={childExpanded}
            onToggleExpand={childKey && item.group
              ? () => toggleExpand(item.group!, { kind: "child", sessionId: item.session!.id })
              : undefined}
            depth={item.depth ?? 1}
            inset={item.inset ?? 0}
            guides={item.guides}
            selectMode={sessions.selectMode}
            selected={sessions.selectedIds.has(item.session.id)}
            onRangeSelect={selectRangeTo}
            onContinuationLinked={handleContinuationLinked}
          />
        {:else if item.group}
          {@const primary = groupPrimary(item.group)}
          {@const live = item.group.sessions.find(
            (s) => s.id === item.group!.liveSessionId,
          )}
          {@const children = item.group.sessions.filter((s) => s.id !== item.group!.primarySessionId)}
          {@const markGroup = item.group.allSessions ?? item.group.sessions}
          {@const groupHasSubagents = children.some(subagentDescendantMatcher(item.group!.sessions))}
          {@const groupHasTeammates = children.some((s) => s.is_teammate ?? sessions.view(s).first_message?.includes("<teammate-message") ?? false)}
          {#if primary}
            <SessionItem
              session={primary}
              statusSession={live}
              continuationCount={item.group.sessions.length}
              groupSessionIds={item.group.sessions.length > 1
                ? item.group.sessions.map((s) => s.id)
                : undefined}
              groupSessions={item.group.sessions.length > 1
                ? item.group.sessions
                : undefined}
              endMarkGroup={markGroup}
              endMarkRoot={markGroup.find((s) => s.id === item.group!.key)}
              hideAgent={groupMode === "agent"}
              hideProject={groupMode === "project"}
              expanded={expandedGroups.has(item.group.key)}
              onToggleExpand={item.group.sessions.length > 1
                ? () => toggleExpand(item.group!, { kind: "group" })
                : undefined}
              depth={0}
              inset={item.inset ?? 0}
              folderSessionIds={folderSessionIds(item.group)}
              hasSubagents={groupHasSubagents}
              hasTeammates={groupHasTeammates}
              selectMode={sessions.selectMode}
              selected={primary ? sessions.selectedIds.has(primary.id) : false}
              onRangeSelect={selectRangeTo}
              onContinuationLinked={handleContinuationLinked}
            />
          {/if}
        {/if}
      </div>
    {/each}
  </div>
</div>

{#if projectMenu}
  <div
    class="context-menu"
    use:mountOverlay
    style="left: {projectMenu.x}px; top: {projectMenu.y}px;"
  >
    <button
      class="context-menu-item"
      onclick={() => void createFolder(projectMenu!.project)}
    >
      {m.sidebar_folder_create()}
    </button>
  </div>
{/if}

<style>
  .session-list-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 8px 14px;
    font-size: 10px;
    color: var(--text-muted);
    border-bottom: 1px solid var(--border-muted);
    flex-shrink: 0;
    letter-spacing: 0.02em;
    text-transform: uppercase;
  }

  .session-count {
    font-weight: 600;
  }

  .header-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    position: relative;
  }

  .loading-indicator {
    color: var(--accent-green);
  }

  :global(.sidebar-load-error) {
    margin: 4px 8px;
  }

  /* Snippet rendered inside SessionFilterControl carries this
     component's CSS scope, so it doesn't see SessionFilterControl's
     own .filter-section / .pill-* base styles. Re-declare them
     here so the Status section's buttons render as pills with
     proper section spacing. */
  .filter-section {
    padding: 4px 0;
    border-top: 1px solid var(--border-muted);
    margin-top: 4px;
    padding-top: 8px;
  }

  .filter-section-label {
    font-size: 9px;
    font-weight: 600;
    color: var(--text-muted);
    text-transform: uppercase;
    letter-spacing: 0.04em;
    margin-bottom: 6px;
  }

  .pill-buttons {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
  }

  .pill-btn {
    display: flex;
    align-items: center;
    gap: 4px;
    padding: 2px 8px;
    font-size: 10px;
    color: var(--text-secondary);
    border: 1px solid var(--border-muted);
    border-radius: 4px;
    transition:
      background 0.1s,
      border-color 0.1s,
      color 0.1s;
  }

  .pill-btn:hover {
    background: var(--bg-surface-hover);
    border-color: var(--border-default);
  }

  /* Status filter pills mirror the dot indicators: green = active,
     amber = stale, red = unclean. Inactive state shows a faint
     colored border so the colors are recognizable without selection. */
  .pill-btn--status-active {
    color: color-mix(in srgb, var(--accent-green) 75%, var(--text-secondary));
    border-color: color-mix(in srgb, var(--accent-green) 35%, transparent);
  }
  .pill-btn--status-active:hover {
    border-color: color-mix(in srgb, var(--accent-green) 65%, transparent);
  }
  .pill-btn--status-active.active {
    background: color-mix(in srgb, var(--accent-green) 12%, transparent);
    border-color: var(--accent-green);
    color: var(--accent-green);
  }

  .pill-btn--status-stale {
    color: color-mix(in srgb, var(--accent-amber) 75%, var(--text-secondary));
    border-color: color-mix(in srgb, var(--accent-amber) 35%, transparent);
  }
  .pill-btn--status-stale:hover {
    border-color: color-mix(in srgb, var(--accent-amber) 65%, transparent);
  }
  .pill-btn--status-stale.active {
    background: color-mix(in srgb, var(--accent-amber) 12%, transparent);
    border-color: var(--accent-amber);
    color: var(--accent-amber);
  }

  .pill-btn--status-unclean {
    color: color-mix(in srgb, var(--accent-red) 75%, var(--text-secondary));
    border-color: color-mix(in srgb, var(--accent-red) 35%, transparent);
  }
  .pill-btn--status-unclean:hover {
    border-color: color-mix(in srgb, var(--accent-red) 65%, transparent);
  }
  .pill-btn--status-unclean.active {
    background: color-mix(in srgb, var(--accent-red) 12%, transparent);
    border-color: var(--accent-red);
    color: var(--accent-red);
  }

  .session-list-scroll {
    flex: 1;
    overflow-y: auto;
    overflow-x: hidden;
  }

  .folder-gap {
    height: 100%;
  }

  /* Group headers (agent and project) */
  .group-header {
    display: flex;
    align-items: center;
    gap: 6px;
    width: 100%;
    height: 28px;
    padding: 0 10px;
    font-size: 10px;
    font-weight: 600;
    color: var(--text-muted);
    text-transform: none;
    letter-spacing: 0.02em;
    background: var(--bg-inset);
    border-bottom: 1px solid var(--border-muted);
    cursor: pointer;
    transition: color 0.1s, background 0.1s;
    user-select: none;
  }

  :global(:root.dark[data-kit-theme][data-kit-host]) .group-header:not(:hover) {
    background: color-mix(in srgb, var(--bg-sidebar, var(--bg-surface)) 85%, var(--bg-surface-hover));
  }

  .group-header:hover {
    color: var(--text-secondary);
    background: var(--bg-surface-hover);
  }

  :global(.chevron) {
    flex-shrink: 0;
  }

  .group-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    flex-shrink: 0;
  }

  :global(.project-icon) {
    flex-shrink: 0;
    color: var(--text-muted);
  }

  .group-name {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .group-count {
    flex-shrink: 0;
    font-size: 9px;
    font-weight: 500;
    color: var(--text-muted);
    background: var(--bg-surface);
    padding: 0 5px;
    border-radius: 8px;
    line-height: 16px;
  }

  /* Sub-group headers (Subagents, Team) below a group's row */
  .sub-group-header {
    position: relative;
    display: flex;
    align-items: center;
    gap: var(--space-2);
    width: 100%;
    height: 28px;
    font-size: 11px;
    color: var(--text-muted);
    cursor: pointer;
    user-select: none;
    background: transparent;
    border: none;
    transition: background 0.1s;
  }

  .sub-group-header:hover {
    background: var(--bg-surface-hover);
  }

  /* Centre the 10 px arrow in a 16 px column, as a row's toggle is, so the
     tree line of the header's members runs down from its middle. */
  :global(.sub-group-arrow) {
    flex-shrink: 0;
    margin: 0 3px;
    color: var(--text-muted);
    opacity: 0.5;
  }

  :global(.sub-group-icon) {
    flex-shrink: 0;
    color: var(--text-muted);
    opacity: 0.6;
  }

  .sub-group-label {
    font-weight: 600;
    font-size: 10px;
    letter-spacing: 0.02em;
    text-transform: uppercase;
  }

  .sub-group-count {
    font-size: 9px;
    color: var(--text-muted);
    font-weight: 500;
  }

  .select-toggle-btn {
    all: unset;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 20px;
    height: 20px;
    border-radius: var(--radius-sm);
    color: var(--text-muted);
    cursor: pointer;
    transition: color 0.1s, background 0.1s;
  }

  .select-toggle-btn:hover {
    background: var(--bg-surface-hover);
    color: var(--text-secondary);
  }

  .select-toggle-btn.active {
    color: var(--accent-blue);
    background: color-mix(in srgb, var(--accent-blue) 12%, transparent);
  }

  .batch-toolbar {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 5px 10px;
    border-bottom: 1px solid var(--border-muted);
    background: color-mix(in srgb, var(--accent-blue) 5%, var(--bg-inset));
    flex-shrink: 0;
  }

  .batch-select-all-btn {
    all: unset;
    font-size: 10px;
    font-weight: 600;
    color: var(--text-secondary);
    cursor: pointer;
    padding: 2px 6px;
    border-radius: var(--radius-sm);
    text-transform: uppercase;
    letter-spacing: 0.03em;
  }

  .batch-select-all-btn:hover {
    background: var(--bg-surface-hover);
    color: var(--text-primary);
  }

  .batch-count {
    flex: 1;
    font-size: 10px;
    color: var(--text-muted);
    font-weight: 500;
  }

  .batch-delete-btn {
    all: unset;
    display: flex;
    align-items: center;
    gap: 4px;
    font-size: 10px;
    font-weight: 600;
    color: var(--bg-surface);
    background: var(--accent-red, #d32f2f);
    padding: 3px 8px;
    border-radius: var(--radius-sm);
    cursor: pointer;
  }

  .batch-delete-btn:hover:not(:disabled) {
    opacity: 0.9;
  }

  .batch-delete-btn:disabled {
    opacity: var(--opacity-disabled);
    cursor: default;
  }

  .batch-cancel-btn {
    all: unset;
    font-size: 10px;
    font-weight: 500;
    color: var(--text-secondary);
    cursor: pointer;
    padding: 2px 6px;
    border-radius: var(--radius-sm);
  }

  .batch-cancel-btn:hover {
    background: var(--bg-surface-hover);
    color: var(--text-primary);
  }

</style>

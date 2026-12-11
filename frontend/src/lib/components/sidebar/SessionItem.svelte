<script lang="ts">
  import { m } from "../../i18n/index.js";
  import { failureMessage } from "../../utils/failure.js";
  import { getSessionStatus } from "../../stores/sessionStatus.svelte.js";
  import { sessions } from "../../stores/sessions.svelte.js";
  import { ui } from "../../stores/ui.svelte.js";
  import type { SessionGroupInput } from "../../stores/sessionGroups.js";
  import {
    buildReadProgressToken,
    readProgress,
  } from "../../stores/read-progress.svelte.js";
  import { starred } from "../../stores/starred.svelte.js";
  import { sessionFolders } from "../../stores/sessionFolders.svelte.js";
  import {
    buildCombinedLinkGraph,
    isSubagentHierarchy,
    sessionContinuations,
  } from "../../stores/sessionContinuations.svelte.js";
  import {
    branchSessions,
    rowSessions,
    sessionEndMarks,
  } from "../../stores/sessionEndMarks.svelte.js";
  import {
    formatNumber,
    formatRelativeTime,
    formatTimestamp,
  } from "../../utils/format.js";
  import {
    hasMultipleCanonicalMachines,
    sessionMachineDisplay,
  } from "../../utils/machines.js";
  import {
    agentInk as getAgentInk,
    agentLabel,
    agentShortLabel,
    entrypointBadge,
  } from "../../utils/agents.js";
  import {
    normalizeMessagePreview,
    previewMessage,
  } from "../../utils/messages.js";
  import {
    ChevronDownIcon,
    ChevronRightIcon,
    CircleCheckIcon,
    ClockIcon,
    CornerDownRightIcon,
    GitForkIcon,
    StarIcon,
    UserRoundIcon,
    UsersRoundIcon,
    XIcon,
  } from "../../icons.js";
  import { Button, IconButton, showFlash, StatusDot } from "@kenn-io/kit-ui";
  import { sessionStatusLabel } from "../../utils/sessionStatus.js";
  import { router } from "../../stores/router.svelte.js";
  import { sync } from "../../stores/sync.svelte.js";
  import ProjectTypeahead from "../layout/ProjectTypeahead.svelte";
  import SessionFolderPicker from "./SessionFolderPicker.svelte";
  import SessionContinuationPicker from "./SessionContinuationPicker.svelte";
  import type { ContinuationPickerMode } from "./session-continuation-picker.js";
  import { visualTreeDepth } from "./session-list-utils.js";
  import TreeGuides from "../shared/TreeGuides.svelte";
  import { endSidebarDrag, startSessionDrag } from "./session-drag.js";

  interface Props {
    session: SessionGroupInput;
    continuationCount?: number;
    groupSessionIds?: string[];
    /** Optional full session objects in this row's group. When
     * provided, the status dot uses the group's freshest activity
     * for the time-based tier — so a parent in tool_call_pending
     * with a subagent currently writing stays green/working
     * instead of decaying to stale. The parent's parser status
     * still wins over freshness for awaiting_user (a fork running
     * in parallel doesn't change that the parent is waiting). */
    groupSessions?: SessionGroupInput[];
    /** Every session of the row's group, including ones a filter such as
     * starred-only hides. A root row's end mark covers the whole row, so the
     * row reads and changes its mark across all of them; a branch row's mark
     * covers the branch's sessions among them. */
    endMarkGroup?: SessionGroupInput[];
    /** The session a root row's end mark goes on: the group's root, so the
     * row mark never lands on a fork that holds its own branch mark. Defaults
     * to the shown session. */
    endMarkRoot?: SessionGroupInput;
    /** The session whose parser status the dot reads, when it is not
     * the one the row shows. A continuation chain's row shows its root
     * but the state of its newest continuation. */
    statusSession?: SessionGroupInput;
    hideAgent?: boolean;
    hideProject?: boolean;
    /** Render in compact mode (smaller, used for child sessions). */
    compact?: boolean;
    /** A compact child row that is a branch of the tree, such as a fork. It
     * holds its own star and end mark; other child rows, such as subagents,
     * hold neither. */
    branch?: boolean;
    /** True when this child row is linked via a manual logical continuation. */
    logicalContinuation?: boolean;
    /** Callback invoked after linking a logical continuation from the picker. */
    onContinuationLinked?: (parentId: string, childId: string) => void;
    /** The session the group's row shows, used to detect cross-agent
     * logical continuation child rows. */
    alignSession?: SessionGroupInput;
    /** Whether this item's continuation chain is expanded. */
    expanded?: boolean;
    /** Callback to toggle continuation chain expand/collapse. */
    onToggleExpand?: () => void;
    /** Nesting depth: 0 = root, 1 = child, 2 = grandchild. */
    depth?: number;
    /** Tree lines that join a child row to its parent, one entry per level
     * from 1 to `depth`; see `DisplayItem.guides`. */
    guides?: readonly boolean[];
    /** Whether the group contains subagent children. */
    hasSubagents?: boolean;
    /** Whether the group contains teammate children. */
    hasTeammates?: boolean;
    /** Whether multi-select mode is active in the sidebar. */
    selectMode?: boolean;
    /** Whether this item is currently selected in multi-select mode. */
    selected?: boolean;
    /** Extends the selection to this session on a shift-click in
     * multi-select mode. Without it, a shift-click toggles the row. */
    onRangeSelect?: (id: string) => void;
    /** Sessions this row files into a folder, primary first. Set on
     * root rows; enables dragging and "Move to folder". */
    folderSessionIds?: string[];
    /** Extra indent levels, 1 inside a folder. */
    inset?: number;
  }

  let {
    session,
    continuationCount = 1,
    groupSessionIds,
    groupSessions,
    endMarkGroup,
    endMarkRoot,
    statusSession,
    hideAgent = false,
    hideProject = false,
    compact = false,
    branch = false,
    logicalContinuation = false,
    onContinuationLinked,
    alignSession,
    expanded = false,
    onToggleExpand,
    depth = 0,
    guides,
    hasSubagents = false,
    hasTeammates = false,
    selectMode = false,
    selected = false,
    onRangeSelect,
    folderSessionIds,
    inset = 0,
  }: Props = $props();

  let canFile = $derived(!!folderSessionIds && sessionFolders.editable);
  let visualDepth = $derived(visualTreeDepth(depth));
  let canSetLogicalPrevious = $derived(
    sessionContinuations.editable &&
      !session.parent_session_id &&
      session.relationship_type !== "subagent",
  );
  let hasLogicalPrevious = $derived(sessionContinuations.previousBySession.has(session.id));
  let canAddLogicalNext = $derived.by(() => {
    if (!sessionContinuations.editable) return false;
    if (session.relationship_type === "subagent") return false;
    const pool =
      endMarkGroup ?? (compact ? sessions.sessions : groupSessions) ?? sessions.sessions;
    const { byId, parentById } = buildCombinedLinkGraph(
      pool,
      sessionContinuations.previousBySession,
    );
    return !isSubagentHierarchy(session.id, byId, parentById);
  });

  let sessionStatus = $derived(
    getSessionStatus(statusSession ?? session, groupSessions),
  );

  // Root rows and branch rows hold a star and an end mark; other child rows
  // show their own live status and leave both to the row above them.
  let hasMarks = $derived(!compact || branch);
  let endMarkKind = $derived(compact && branch ? ("branch" as const) : ("row" as const));
  let endMarkSessions = $derived(
    endMarkKind === "branch"
      ? branchSessions(session, endMarkGroup ?? groupSessions)
      : rowSessions(endMarkRoot ?? session, endMarkGroup ?? groupSessions),
  );
  let isEnded = $derived(hasMarks && sessionEndMarks.isEnded(endMarkSessions, endMarkKind));
  // A later mark only lights its button: the row keeps its status and place.
  let isLater = $derived(hasMarks && sessionEndMarks.isLater(endMarkSessions, endMarkKind));
  // An ended row sorts as quiet, so its dot is quiet too; the filled end
  // button shows the mark.
  let dotStatus = $derived(isEnded ? "quiet" : sessionStatus);

  let isActive = $derived.by(() => {
    const aid = sessions.activeSessionId;
    if (!aid) return false;
    // Direct match (child rows, or root with no group).
    if (aid === session.id) return true;
    // Parent row: only highlight when the chain is collapsed
    // (i.e. the child is not visible as its own row).
    if (groupSessionIds && !expanded) {
      return groupSessionIds.includes(aid);
    }
    return false;
  });

  let agentInk = $derived(getAgentInk(session.agent));

  // Hosted copies can list several source machines for one session.
  function machineDisplay(s: SessionGroupInput) {
    return sessionMachineDisplay(s, sessions.machineLabels);
  }

  function hasMachineTag(s: SessionGroupInput): boolean {
    const { ids } = machineDisplay(s);
    if (!ids.some((id) => id !== "local")) return false;
    if (sessions.hasMultipleMachines) return true;
    return hasMultipleCanonicalMachines([], sessions.machineAliases, ids);
  }

  function agentTitle(s: SessionGroupInput): string {
    const label = agentLabel(s.agent, s.agent_label);
    const entry = entrypointBadge(s.entrypoint);
    return entry ? `${label} · ${entry}` : label;
  }

  let showMachine = $derived(!compact && hasMachineTag(session));

  // Show a compact agent tag on cross-agent logical continuation child rows so
  // switching agents (e.g. Claude plan -> Codex execution) stays visible.
  let showCrossAgentTag = $derived(
    compact &&
      logicalContinuation &&
      !!alignSession &&
      session.agent !== alignSession.agent,
  );

  let hasUnread = $derived.by(() => {
    const candidates = groupSessions && !expanded
      ? groupSessions
      : [session];
    return candidates.some((candidate) => {
      const token = buildReadProgressToken(candidate);
      return token !== null &&
        readProgress.hasUnread(candidate.id, token);
    });
  });

  /** Whether this session is a team member (received a <teammate-message>). */
  let isTeamSession = $derived(
    session.is_teammate
      ?? sessions.view(session).first_message?.includes("<teammate-message")
      ?? false,
  );

  /**
   * Clean display name: for teammate sessions, extract the unique task
   * description (e.g. "Task #2: Align ROADMAP.md...") instead of the
   * repetitive "You are a teammate on..." boilerplate.
   */
  let displayLabel = $derived.by((): { text: string; isShell: boolean } => {
    const name = session.display_name ?? null;
    if (name) {
      return { text: name, isShell: false };
    }
    let msg = sessions.view(session).first_message ?? "";
    if (msg.includes("<teammate-message")) {
      msg = msg
        .replace(/<teammate-message[^>]*>/g, "")
        .replace(/<\/teammate-message>/g, "")
        .trim();
      // Extract "Task #N: description" from the boilerplate.
      const taskMatch = msg.match(/Task\s*#?\d+[:\s]+(.+?)(?:\s+\d+\.|$)/s);
      if (taskMatch) {
        return { text: taskMatch[1]!.trim(), isShell: false };
      }
      // Fallback: skip the "You are a teammate on ..." boilerplate.
      const afterTeam = msg.match(/team[."]\s*[^.]*?[.]\s+(.+)/s)
        ?? msg.match(/You are a teammate[^.]*\.\s+(.+)/s);
      if (afterTeam) {
        return { text: afterTeam[1]!.trim(), isShell: false };
      }
    }
    const p = previewMessage(msg);
    if (p.text) return { text: p.text, isShell: p.isShell };
    return { text: session.project, isShell: false };
  });

  const userMessageCount = $derived(session.user_message_count ?? 0);
  let fullTime = $derived(formatTimestamp(session.ended_at ?? session.started_at, true));

  let timeStr = $derived(
    formatRelativeTime(session.ended_at ?? session.started_at, ui.alwaysShowYear),
  );

  let isStarred = $derived(starred.isStarred(session.id));
  let hasActiveMarks = $derived(hasMarks && (isLater || isEnded || isStarred));
  let showRootSideTags = $derived(!compact && (!hideAgent || showMachine));
  let hasMetaEnd = $derived(showRootSideTags || showCrossAgentTag || hasActiveMarks);

  let childCount = $derived(
    continuationCount > 1 ? continuationCount - 1 : 0,
  );

  let hasChildren = $derived(childCount > 0 && !!onToggleExpand);

  const sessionHref = $derived.by(() =>
    router.buildSessionHref(session.id),
  );

  /** Whether this is an orphaned teammate showing at root level. */
  let isOrphanedTeammate = $derived(
    depth === 0 && isTeamSession,
  );

  function handleStar(e: MouseEvent) {
    e.stopPropagation();
    starred.toggle(session.id);
  }

  function handleEnd(e: MouseEvent) {
    e.stopPropagation();
    // Re-sorting at once would slide the next row, and its button, under
    // the pointer, and move this button out from under focus. Branch rows
    // keep their order within the group.
    if (endMarkKind === "row") sessionEndMarks.holdSortPlace(endMarkSessions);
    void toggleEnded();
  }

  function handleLater(e: MouseEvent) {
    e.stopPropagation();
    // Marking an ended row later removes its done mark, which re-sorts it;
    // hold its place as the end button does.
    if (endMarkKind === "row") sessionEndMarks.holdSortPlace(endMarkSessions);
    void toggleLater();
  }

  function handleToggle(e: MouseEvent) {
    e.stopPropagation();
    onToggleExpand?.();
  }

  // Context menu state
  let sessionLinkRef: HTMLAnchorElement | undefined = $state(undefined);
  let contextMenu: { x: number; y: number } | null = $state(null);
  let folderPicker: { x: number; y: number } | null = $state(null);
  let continuationPicker: { x: number; y: number; mode: ContinuationPickerMode } | null = $state(null);
  let projectEditor: { x: number; y: number } | null = $state(null);
  let targetProject = $state("");
  let projectSaving = $state(false);
  let projectError = $state("");

  // Rename state
  let renaming = $state(false);
  let renameValue = $state("");
  let renameError = $state("");

  /** Focus the rename input and select its text as soon as it mounts. */
  function focusRenameInput(node: HTMLInputElement) {
    node.focus();
    node.select();
  }

  function mountOverlay(node: HTMLElement) {
    document.body.appendChild(node);
    return {
      destroy() {
        node.remove();
      },
    };
  }

  const MENU_EDGE_GAP = 4;

  /** Keeps the open context menu inside the viewport. Opened near the
   * bottom or right edge, it moves up or left so every action stays
   * visible; the page does not scroll to reveal a clipped menu. */
  function keepInViewport(node: HTMLElement, at: { x: number; y: number } | null) {
    const place = (point: { x: number; y: number } | null) => {
      if (!point) return;
      const { width, height } = node.getBoundingClientRect();
      const x = Math.max(
        MENU_EDGE_GAP,
        Math.min(point.x, window.innerWidth - MENU_EDGE_GAP - width),
      );
      const y = Math.max(
        MENU_EDGE_GAP,
        Math.min(point.y, window.innerHeight - MENU_EDGE_GAP - height),
      );
      node.style.left = `${x}px`;
      node.style.top = `${y}px`;
    };
    place(at);
    return { update: place };
  }

  function handleContextMenu(e: MouseEvent) {
    e.preventDefault();
    // Shift+F10 and the menu key carry no pointer position; open the menu
    // at the row instead.
    const hasPointer =
      Number.isFinite(e.clientX) &&
      Number.isFinite(e.clientY) &&
      (e.clientX !== 0 || e.clientY !== 0);
    if (!hasPointer && e.currentTarget instanceof HTMLElement) {
      const rect = e.currentTarget.getBoundingClientRect();
      contextMenu = { x: rect.left + 12, y: rect.bottom };
    } else {
      contextMenu = { x: e.clientX || 0, y: e.clientY || 0 };
    }
  }

  function closeContextMenu(restoreFocus = false) {
    contextMenu = null;
    if (restoreFocus) sessionLinkRef?.focus();
  }

  /** Moves keyboard focus into the opened menu so Shift+F10 and screen-reader
   * users can navigate its actions immediately. */
  function focusContextMenu(node: HTMLElement) {
    node.querySelector<HTMLButtonElement>('[role="menuitem"]')?.focus();
  }

  function handleMenuKeydown(e: KeyboardEvent) {
    const menu = e.currentTarget as HTMLElement;
    const items = Array.from(menu.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'));
    if (items.length === 0) return;
    const current = items.indexOf(document.activeElement as HTMLButtonElement);
    if (e.key === "ArrowDown") {
      e.preventDefault();
      items[(current + 1 + items.length) % items.length]?.focus();
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      items[(current - 1 + items.length) % items.length]?.focus();
    } else if (e.key === "Home") {
      e.preventDefault();
      items[0]?.focus();
    } else if (e.key === "End") {
      e.preventDefault();
      items[items.length - 1]?.focus();
    }
  }

  function startProjectEditor(e: MouseEvent) {
    e.stopPropagation();
    const origin = contextMenu;
    if (!origin) return;
    projectEditor = {
      x: Math.max(8, Math.min(origin.x, window.innerWidth - 316)),
      y: Math.max(8, Math.min(origin.y, window.innerHeight - 220)),
    };
    targetProject = "";
    projectError = "";
    closeContextMenu();
    void sessions.loadProjects();
  }

  async function assignProject() {
    const target = targetProject.trim();
    if (!target || projectSaving) return;
    projectSaving = true;
    projectError = "";
    try {
      const project = await sessions.assignSessionProject(session.id, target);
      projectEditor = null;
      showFlash(m.data_session_assignment_saved({ project }), { tone: "success" });
    } catch (error) {
      projectError = error instanceof Error
        ? error.message
        : m.data_session_assignment_failed();
    } finally {
      projectSaving = false;
    }
  }

  async function clearProjectAssignment() {
    if (projectSaving) return;
    projectSaving = true;
    projectError = "";
    try {
      const project = await sessions.clearSessionProjectAssignment(session.id);
      projectEditor = null;
      showFlash(m.data_session_assignment_cleared({ project }), { tone: "success" });
    } catch (error) {
      projectError = error instanceof Error
        ? error.message
        : m.data_session_assignment_clear_failed();
    } finally {
      projectSaving = false;
    }
  }

  async function toggleEnded() {
    closeContextMenu();
    try {
      await sessionEndMarks.toggle(endMarkSessions, endMarkKind);
    } catch {
      showFlash(m.session_end_mark_failed(), { tone: "danger" });
    }
  }

  async function toggleLater() {
    closeContextMenu();
    try {
      await sessionEndMarks.toggleLater(endMarkSessions, endMarkKind);
    } catch {
      showFlash(m.session_later_mark_failed(), { tone: "danger" });
    }
  }

  function openFolderPicker(e: MouseEvent) {
    e.stopPropagation();
    const origin = contextMenu;
    if (!origin) return;
    folderPicker = { x: origin.x, y: origin.y };
    closeContextMenu();
  }

  function openContinuationPicker(e: MouseEvent, mode: ContinuationPickerMode) {
    e.stopPropagation();
    const origin = contextMenu;
    if (!origin) return;
    continuationPicker = { x: origin.x, y: origin.y, mode };
    closeContextMenu();
  }

  async function clearLogicalContinuation() {
    closeContextMenu();
    try {
      await sessionContinuations.clearPrevious(session.id);
      showFlash(m.continuation_unlinked_flash(), { tone: "success" });
    } catch {
      showFlash(m.continuation_unlink_failed(), { tone: "danger" });
    }
  }

  function handleDragStart(e: DragEvent) {
    if (!canFile || !folderSessionIds) return;
    startSessionDrag(e, {
      project: session.project,
      sessionIds: folderSessionIds,
    });
  }

  function startRename() {
    renameError = "";
    renameValue =
      session.display_name
      ?? normalizeMessagePreview(sessions.view(session).first_message)
      ?? "";
    renaming = true;
    closeContextMenu();
  }

  async function submitRename() {
    if (!renaming) return;
    renaming = false;
    const name = renameValue.trim() || null;
    try {
      await sessions.renameSession(session.id, name);
    } catch (error) {
      renameError = failureMessage(error);
      renaming = true;
    }
  }

  async function handleDelete() {
    closeContextMenu();
    try {
      await sessions.deleteSession(session.id);
    } catch {
      // silently fail
    }
  }

  function handleDblClick(e: MouseEvent) {
    e.preventDefault();
    startRename();
  }

  /** Shift alone extends the selection in multi-select mode. Shift
   * combined with Ctrl, Cmd, or Alt keeps its browser meaning, such
   * as opening the link in a new tab. */
  function isRangeClick(e: MouseEvent): boolean {
    return (
      selectMode &&
      e.shiftKey &&
      !e.metaKey &&
      !e.ctrlKey &&
      !e.altKey &&
      e.button === 0
    );
  }

  function selectRange() {
    if (onRangeSelect) {
      onRangeSelect(session.id);
    } else {
      sessions.toggleSelection(session.id);
    }
  }

  function activateSession() {
    if (selectMode) {
      sessions.toggleSelection(session.id);
    } else {
      sessions.selectSession(session.id);
    }
  }

  /** The session link covers the whole row, so this handles clicks
   * almost anywhere on it. Modified clicks keep the browser's link
   * behavior, except a shift-click in multi-select mode. */
  function handleSessionClick(e: MouseEvent) {
    if (isRangeClick(e)) {
      e.preventDefault();
      selectRange();
      return;
    }
    if (
      e.metaKey ||
      e.ctrlKey ||
      e.shiftKey ||
      e.altKey ||
      e.button !== 0
    ) {
      return;
    }
    e.preventDefault();
    activateSession();
  }

  /** Space activates the row too, as it did when the row was a button. */
  function handleSessionKeydown(e: KeyboardEvent) {
    if (e.key !== " " || e.metaKey || e.ctrlKey || e.altKey) return;
    e.preventDefault();
    activateSession();
  }

  /** Clicks on the parts of the row that sit above the session link, such
   * as the status dot and the agent tag, open the session too. */
  function handleRowClick(e: MouseEvent) {
    const target = e.target;
    if (!(target instanceof Element)) {
      return;
    }
    if (target.closest("a, button, input")) {
      return;
    }
    if (isRangeClick(e)) {
      selectRange();
      return;
    }
    if (
      e.metaKey ||
      e.ctrlKey ||
      e.shiftKey ||
      e.altKey ||
      e.button !== 0
    ) {
      return;
    }
    activateSession();
  }

  function handleSelectClick(e: MouseEvent) {
    e.stopPropagation();
    e.preventDefault();
    if (isRangeClick(e)) {
      selectRange();
    } else {
      sessions.toggleSelection(session.id);
    }
  }

  $effect(() => {
    if (!contextMenu) return;
    function handler() {
      contextMenu = null;
    }
    const id = setTimeout(() => {
      document.addEventListener("click", handler, { once: true });
      document.addEventListener("contextmenu", handler, {
        once: true,
      });
    }, 0);
    return () => {
      clearTimeout(id);
      document.removeEventListener("click", handler);
      document.removeEventListener("contextmenu", handler);
    };
  });

  $effect(() => {
    if (!contextMenu && !projectEditor) return;
    function handler(e: KeyboardEvent) {
      if (e.key === "Escape" && !e.defaultPrevented) {
        // Claim Escape so the window-level shortcut handler does not also
        // deselect the open session transcript.
        e.preventDefault();
        const restore = !!contextMenu;
        contextMenu = null;
        projectEditor = null;
        if (restore) sessionLinkRef?.focus();
      }
    }
    document.addEventListener("keydown", handler);
    return () => document.removeEventListener("keydown", handler);
  });
</script>

<!-- The session link is the row's keyboard control; the row's own click
     handler only covers the parts that sit above the link. -->
<!-- svelte-ignore a11y_no_static_element_interactions -->
<!-- svelte-ignore a11y_click_events_have_key_events -->
<div
  class="session-item"
  class:active={isActive}
  class:compact
  class:years={ui.alwaysShowYear}
  class:depth-1={depth === 1}
  class:depth-2={depth >= 2}
  class:orphaned-teammate={isOrphanedTeammate}
  data-session-id={session.id}
  aria-current={isActive ? "page" : undefined}
  style:padding-left="{8 + visualDepth * 16 + inset * 14}px"
  draggable={canFile && !renaming ? "true" : undefined}
  ondragstart={handleDragStart}
  ondragend={endSidebarDrag}
  onclick={handleRowClick}
  oncontextmenu={handleContextMenu}
>
  {#if guides?.length}
    <!-- Stop the elbow before the chevron on collapsible child rows, or past
         the 16 px spacer just before the status dot on leaf rows. -->
    <TreeGuides {guides} offset={inset * 14} reach={hasChildren ? 3 : 18} />
  {/if}
  <!-- Tree expand/collapse or connector -->
  {#if hasChildren}
    <button
      type="button"
      class="tree-toggle"
      onclick={handleToggle}
      aria-expanded={expanded}
      aria-label={expanded ? m.sidebar_row_collapse() : m.sidebar_row_expand()}
    >
      {#if expanded}
        <ChevronDownIcon class="tree-arrow" size="10" strokeWidth="2.5" aria-hidden="true" />
      {:else}
        <ChevronRightIcon class="tree-arrow" size="10" strokeWidth="2.5" aria-hidden="true" />
      {/if}
    </button>
  {:else if depth > 0}
    <span class="tree-dash"></span>
  {:else}
    <span class="tree-spacer"></span>
  {/if}

  {#if selectMode}
    <button
      type="button"
      class="select-checkbox"
      class:checked={selected}
      onclick={handleSelectClick}
      tabindex="-1"
      aria-label={selected
        ? m.sidebar_row_deselect_session()
        : m.sidebar_row_select_session()}
    >
      {#if selected}
        <svg width="10" height="10" viewBox="0 0 12 12" fill="none" aria-hidden="true">
          <path d="M2.5 6L5 8.5L9.5 3.5" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" />
        </svg>
      {/if}
    </button>
  {/if}

  <span class="status-slot">
    <StatusDot status={dotStatus} label={sessionStatusLabel(dotStatus)} size={6} />
  </span>


  <div class="session-info">
    {#if renaming}
      <input
        bind:value={renameValue}
        class="rename-input"
        aria-label={m.sidebar_row_rename()}
        {@attach focusRenameInput}
        onclick={(e) => e.stopPropagation()}
        onblur={submitRename}
        onkeydown={(e) => {
          if (e.key === "Enter") {
            e.stopPropagation();
            submitRename();
          }
          if (e.key === "Escape") {
            e.stopPropagation();
            renaming = false;
          }
        }}
      />
      {#if renameError}<span class="rename-error" role="alert" title={renameError}>{renameError}</span>{/if}
    {:else}
      <!-- The link is the row's one primary control: its ::before stretches
           over the whole row, so a click almost anywhere opens the session.
           The toggle, checkbox, marks, and tags sit above it. -->
      <a
        bind:this={sessionLinkRef}
        class="session-info-link"
        href={sessionHref}
        aria-current={isActive ? "page" : undefined}
        draggable={canFile ? "false" : undefined}
        onclick={handleSessionClick}
        onkeydown={handleSessionKeydown}
      >
        <div class="session-name-row">
          <div
            class="session-name"
            class:shell={displayLabel.isShell}
            title={displayLabel.text}
            ondblclick={handleDblClick}
          >
            <!-- Keep these blocks adjacent: whitespace between them would
                 become part of the name's text. -->
            {#if session.relationship_type === "fork"}<span
                class="fork-mark"
                title={m.sidebar_fork_marker()}
                aria-label={m.sidebar_fork_marker()}
                role="img"
              ><GitForkIcon size="11" strokeWidth="2.2" aria-hidden="true" /></span>{:else if logicalContinuation}<span
                class="continuation-mark"
                title={m.sidebar_logical_continuation_marker()}
                aria-label={m.sidebar_logical_continuation_marker()}
                role="img"
              ><CornerDownRightIcon size="11" strokeWidth="2.2" aria-hidden="true" /></span>{/if}{#if displayLabel.isShell}<code
                >{displayLabel.text}</code
              >{:else}{displayLabel.text}{/if}
          </div>
          {#if !compact && !ui.alwaysShowYear}
            <span class="session-time" title={fullTime}>{timeStr}</span>
          {/if}
        </div>
        <div class="session-meta">
          {#if !hideProject}
            <span class="session-project" title={session.project}>{session.project}</span>
          {/if}
          {#if compact && !ui.alwaysShowYear}
            <span class="session-time" title={fullTime}>{timeStr}</span>
          {/if}
          {#if hasUnread}
            <span
              class="session-unread-indicator"
              role="status"
              aria-label={m.read_progress_unread_messages()}
              title={m.read_progress_unread_messages()}
            ></span>
          {/if}
          <span
            class="session-count"
            title={m.sidebar_row_user_message_count({
              count: userMessageCount,
              countLabel: formatNumber(userMessageCount),
            })}
          >{session.user_message_count}</span>
          {#if hasSubagents}
            <UserRoundIcon class="group-hint-icon" size="9" strokeWidth="2" aria-hidden="true" />
          {/if}
          {#if hasTeammates}
            <UsersRoundIcon class="group-hint-icon" size="11" strokeWidth="2" aria-hidden="true" />
          {/if}
          {#if childCount > 0 && !onToggleExpand}
            <span class="continuation-badge">x{continuationCount}</span>
          {/if}
          {#if starred.errors[session.id]}
            <span class="star-error" role="alert" title={starred.errors[session.id]}
              >{starred.errors[session.id]}</span
            >
          {/if}
          {#if hasMetaEnd}
            <span
              class="meta-end"
              class:meta-end--cross-agent={showCrossAgentTag}
              class:meta-end--marks-only={!showRootSideTags && !showCrossAgentTag}
            >
              {#if showRootSideTags}
                {#if showMachine}
                  {@const machines = machineDisplay(session)}
                  <span class="machine-tag" title={machines.title}>{machines.shortLabel}</span>
                {/if}
                {#if !hideAgent}
                  <span
                    class="agent-tag"
                    style:--agent-ink={agentInk}
                    title={agentTitle(session)}
                  >{agentShortLabel(session.agent, session.agent_label)}</span>
                {/if}
              {:else if showCrossAgentTag}
                <span
                  class="agent-tag"
                  style:--agent-ink={agentInk}
                  title={agentTitle(session)}
                >{agentShortLabel(session.agent, session.agent_label)}</span>
              {/if}
              {#if hasActiveMarks}
                <span class="row-marks" aria-hidden={sessionEndMarks.editable ? "true" : undefined}>
                  {#if isLater}
                    <span
                      class="row-mark row-mark--later"
                      role={!sessionEndMarks.editable ? "img" : undefined}
                      title={!sessionEndMarks.editable ? m.session_later_mark_label() : undefined}
                      aria-label={!sessionEndMarks.editable ? m.session_later_mark_label() : undefined}
                    >
                      <ClockIcon size="12" aria-hidden="true" />
                    </span>
                  {/if}
                  {#if isEnded}
                    <span
                      class="row-mark row-mark--ended"
                      role={!sessionEndMarks.editable ? "img" : undefined}
                      title={!sessionEndMarks.editable ? m.session_end_mark_label() : undefined}
                      aria-label={!sessionEndMarks.editable ? m.session_end_mark_label() : undefined}
                    >
                      <CircleCheckIcon size="12" aria-hidden="true" />
                    </span>
                  {/if}
                  {#if isStarred}
                    <span class="row-mark row-mark--starred" aria-hidden="true">
                      <StarIcon size="11" fill="currentColor" strokeWidth="0" aria-hidden="true" />
                    </span>
                  {/if}
                </span>
              {/if}
            </span>
          {/if}
        </div>
        <!-- A full date with its year takes a line of its own. -->
        {#if ui.alwaysShowYear}
          <div class="session-time-line">
            <span class="session-time" title={fullTime}>{timeStr}</span>
          </div>
        {/if}
      </a>
    {/if}
  </div>

  <!-- Floating hover/keyboard action bar anchored to Line 2 right so Line 1
       stays readable on hover and resting rows only show active marks. -->
  {#if hasMarks && !renaming}
    <div class="row-actions">
      {#if sessionEndMarks.editable}
        <span class="later-slot" class:later={isLater}>
          <IconButton
            size="sm"
            tone="info"
            ariaLabel={isLater ? m.session_later_mark_unmark() : m.session_later_mark_mark()}
            onclick={handleLater}
          >
            <ClockIcon size="13" aria-hidden="true" />
          </IconButton>
        </span>
      {/if}
      {#if sessionEndMarks.editable}
        <span class="end-slot" class:ended={isEnded}>
          <IconButton
            size="sm"
            tone="success"
            ariaLabel={isEnded ? m.session_end_mark_unmark() : m.session_end_mark_mark()}
            onclick={handleEnd}
          >
            <CircleCheckIcon size="13" aria-hidden="true" />
          </IconButton>
        </span>
      {/if}
      <button
        class="star-btn"
        class:starred={isStarred}
        onclick={handleStar}
        title={isStarred ? m.sidebar_row_unstar_session() : m.sidebar_row_star_session()}
        aria-label={isStarred ? m.sidebar_row_unstar_session() : m.sidebar_row_star_session()}
      >
        {#if isStarred}
          <StarIcon size="12" fill="currentColor" strokeWidth="0" aria-hidden="true" />
        {:else}
          <StarIcon size="12" strokeWidth="1.4" aria-hidden="true" />
        {/if}
      </button>
    </div>
  {/if}
</div>

{#if contextMenu}
  <div
    class="context-menu"
    role="menu"
    aria-label={m.sidebar_row_actions()}
    tabindex="-1"
    onkeydown={handleMenuKeydown}
    use:mountOverlay
    use:keepInViewport={contextMenu}
    use:focusContextMenu
  >
    <button type="button" role="menuitem" class="context-menu-item" onclick={startRename}>
      {m.sidebar_row_rename()}
    </button>
    {#if !sync.readOnly}
      <button type="button" role="menuitem" class="context-menu-item" onclick={startProjectEditor}>
        {m.sidebar_row_change_project()}
      </button>
    {/if}
    {#if canFile}
      <button type="button" role="menuitem" class="context-menu-item" onclick={openFolderPicker}>
        {m.sidebar_row_move_to_folder()}
      </button>
    {/if}
    {#if canSetLogicalPrevious}
      {#if !hasLogicalPrevious}
        <button
          type="button"
          role="menuitem"
          class="context-menu-item"
          onclick={(e) => openContinuationPicker(e, "set-previous")}
        >
          {m.continuation_menu_set_previous()}
        </button>
      {:else}
        <button
          type="button"
          role="menuitem"
          class="context-menu-item"
          onclick={(e) => openContinuationPicker(e, "set-previous")}
        >
          {m.continuation_menu_change_previous()}
        </button>
        <button
          type="button"
          role="menuitem"
          class="context-menu-item"
          onclick={() => void clearLogicalContinuation()}
        >
          {m.continuation_menu_clear_previous()}
        </button>
      {/if}
    {/if}
    {#if canAddLogicalNext}
      <button
        type="button"
        role="menuitem"
        class="context-menu-item"
        onclick={(e) => openContinuationPicker(e, "add-next")}
      >
        {m.continuation_menu_add_next()}
      </button>
    {/if}
    {#if hasMarks && sessionEndMarks.editable}
      <button
        type="button"
        role="menuitem"
        class="context-menu-item"
        onclick={() => void toggleLater()}
      >
        {isLater ? m.session_later_mark_unmark() : m.session_later_mark_mark()}
      </button>
      <button
        type="button"
        role="menuitem"
        class="context-menu-item"
        onclick={() => void toggleEnded()}
      >
        {isEnded ? m.session_end_mark_unmark() : m.session_end_mark_mark()}
      </button>
    {/if}
    <button
      type="button"
      role="menuitem"
      class="context-menu-item"
      onclick={() => {
        window.open(sessionHref, "_blank", "noopener");
        closeContextMenu(true);
      }}
    >
      {m.sidebar_row_open_in_new_tab()}
    </button>
    <button type="button" role="menuitem" class="context-menu-item danger" onclick={handleDelete}>
      {m.sidebar_row_delete()}
    </button>
  </div>
{/if}

{#if folderPicker && folderSessionIds}
  <SessionFolderPicker
    x={folderPicker.x}
    y={folderPicker.y}
    project={session.project}
    sessionIds={folderSessionIds}
    onclose={() => (folderPicker = null)}
  />
{/if}

{#if continuationPicker}
  <SessionContinuationPicker
    x={continuationPicker.x}
    y={continuationPicker.y}
    {session}
    mode={continuationPicker.mode}
    onclose={() => (continuationPicker = null)}
    onlinked={onContinuationLinked}
  />
{/if}

{#if projectEditor}
  <div
    class="project-editor kit-popover-card"
    use:mountOverlay
    style="left: {projectEditor.x}px; top: {projectEditor.y}px;"
  >
    <div class="project-editor-header">
      <div>
        <strong>{m.data_session_assignment_heading()}</strong>
        <span class:manual={session.project_assigned} class="project-assignment-status">
          {session.project_assigned
            ? m.data_session_assignment_manual()
            : m.data_session_assignment_automatic()}
        </span>
      </div>
      <IconButton
        size="sm"
        ariaLabel={m.data_workspace_close()}
        onclick={() => (projectEditor = null)}
      >
        <XIcon size="13" aria-hidden="true" />
      </IconButton>
    </div>
    <div class="project-editor-current">{session.project}</div>
    <ProjectTypeahead
      projects={sessions.projects}
      value={targetProject}
      onselect={(value) => (targetProject = value)}
      onquery={() => (projectError = "")}
      includeAll={false}
      allowCustom={true}
      customLabel={m.data_reclassify_use_custom_project({ query: "{query}" })}
      placeholder={m.data_session_assignment_target()}
      title={m.data_session_assignment_target()}
    />
    <div class="project-editor-actions">
      <Button
        size="sm"
        label={projectSaving
          ? m.data_session_assignment_saving()
          : m.data_session_assignment_save()}
        disabled={!targetProject.trim() || projectSaving}
        onclick={() => void assignProject()}
      />
      {#if session.project_assigned}
        <Button
          size="sm"
          label={projectSaving
            ? m.data_session_assignment_clearing()
            : m.data_session_assignment_use_automatic()}
          disabled={projectSaving}
          onclick={() => void clearProjectAssignment()}
        />
      {/if}
    </div>
    <p class:error-text={projectError} class="project-editor-feedback" role="status">
      {projectError}
    </p>
  </div>
{/if}

<style>
  .session-item {
    --row-bg: var(--bg-surface);
    display: flex;
    align-items: center;
    gap: var(--space-2);
    width: 100%;
    height: 42px;
    padding: 0 10px;
    padding-right: 10px;
    text-align: left;
    transition: background 0.1s, box-shadow 0.1s;
    user-select: none;
    -webkit-user-select: none;
    cursor: pointer;
    position: relative;
  }

  .session-item.compact {
    height: 34px;
    gap: 4px;
  }

  .session-item.depth-1,
  .session-item.depth-2 {
    background: transparent;
  }

  .session-item:hover {
    --row-bg: var(--bg-surface-hover);
    background: var(--row-bg);
  }

  .session-item.active {
    --row-bg: color-mix(in srgb, var(--accent-blue) 11%, var(--bg-surface-hover));
    background: var(--row-bg);
    box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--accent-blue) 28%, transparent);
  }

  .session-item.active::before {
    content: "";
    position: absolute;
    left: 0;
    top: 5px;
    bottom: 5px;
    width: 3px;
    border-radius: 0 2px 2px 0;
    background: var(--accent-blue);
  }

  .session-item.active .session-name {
    color: var(--text-primary);
    font-weight: 600;
  }

  .session-item.active .session-meta,
  .session-item.active .session-time {
    color: var(--text-secondary);
  }

  .fork-mark {
    display: inline-flex;
    vertical-align: -1px;
    margin-right: 4px;
    color: var(--accent-blue);
  }

  .continuation-mark {
    display: inline-flex;
    vertical-align: -1px;
    margin-right: 4px;
    color: var(--accent-teal-ink, var(--accent-teal));
  }

  /* Orphaned teammate at root level — dim it slightly */
  .session-item.orphaned-teammate {
    opacity: 0.6;
  }

  /* Tree toggle */
  .tree-toggle {
    all: unset;
    /* Above the stretched session link. */
    position: relative;
    z-index: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 16px;
    height: 100%;
    flex-shrink: 0;
    cursor: pointer;
    color: var(--text-muted);
    transition: color 0.1s;
  }

  .tree-toggle:hover {
    color: var(--text-primary);
  }

  :global(.tree-arrow) {
    flex-shrink: 0;
  }

  /* Spacer for leaf nodes — same width as toggle to align text */
  .tree-dash {
    width: 16px;
    flex-shrink: 0;
  }

  /* Empty spacer for root items without children */
  .tree-spacer {
    width: 16px;
    flex-shrink: 0;
  }

  /* The waiting bubble is 10px wide and the other status dots are 6px.
     One slot for both keeps the title in place when the status changes. */
  .status-slot {
    /* Above the stretched session link, so the dot's tooltip shows. */
    position: relative;
    z-index: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 10px;
    flex-shrink: 0;
  }

  .session-info {
    min-width: 0;
    flex: 1;
  }

  .session-info-link {
    display: flex;
    flex-direction: column;
    gap: 2px;
    color: inherit;
    text-decoration: none;
    min-width: 0;
  }

  .compact .session-info-link {
    gap: 1px;
  }

  /* Stretch the link over the whole row (the nearest positioned
     ancestor), so a click in the gutter or padding opens the session. */
  .session-info-link::before {
    content: "";
    position: absolute;
    /* kit-ui-check-ignore: an absolute stretched-link layer inside the row, not a viewport overlay. */
    inset: 0;
  }

  /* The focus ring outlines the whole row, as it did when the row itself
     took focus. */
  .session-info-link:focus-visible {
    outline: none;
  }

  .session-info-link:focus-visible::before {
    outline: var(--focus-ring);
    outline-offset: 1px;
  }

  /* The link's text sits above its stretched layer, so hover tooltips
     still show and a double-click can tell the title apart. */
  .session-name-row,
  .session-name,
  .session-meta,
  .session-time-line {
    position: relative;
  }

  .session-name-row {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .session-name {
    flex: 1;
    min-width: 0;
    font-size: 12px;
    font-weight: 450;
    color: var(--text-primary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    line-height: 16px;
    letter-spacing: -0.005em;
  }

  .session-name.shell > code {
    font-family: var(--font-mono);
    font-size: 0.95em;
    background: transparent;
    border: none;
    padding: 0;
    color: var(--text-secondary);
    letter-spacing: 0;
  }

  .compact .session-name {
    font-size: 11px;
    line-height: 14px;
    color: var(--text-secondary);
  }

  /* Compact resting indicators for active marks on Line 2 right, spending zero
     width on unmarked rows and fading out while the Line 2 hover bar is shown. */
  .row-marks {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    flex-shrink: 0;
    transition: opacity 0.12s;
  }

  .session-item:hover .row-marks,
  .session-item:has(.row-actions :focus-visible) .row-marks,
  .session-item:has(.session-info-link:focus-visible) .row-marks {
    opacity: 0;
  }

  .row-mark {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }

  .row-mark--later {
    color: var(--accent-blue);
  }

  .row-mark--ended {
    color: var(--accent-green);
  }

  .row-mark--later :global(circle),
  .row-mark--ended :global(circle) {
    fill: currentColor;
  }

  .row-mark--later :global(path),
  .row-mark--ended :global(path) {
    stroke: var(--row-bg);
  }

  .row-mark--starred {
    color: var(--accent-amber);
  }

  /* The row keeps its fixed height for the virtual list, so the error
     stays on one line under the input; the full text is in its title. */
  .rename-error {
    display: block;
    margin-top: 2px;
    color: var(--accent-red);
    font-size: 10px;
    line-height: 1.3;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .rename-input {
    font-size: 12px;
    font-weight: 450;
    color: var(--text-primary);
    background: var(--bg-surface-hover);
    border: 1px solid var(--accent-blue);
    border-radius: 3px;
    padding: 1px 4px;
    width: 100%;
    outline: none;
    line-height: 1.3;
  }

  .session-meta {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-width: 0;
    font-size: 10px;
    color: var(--text-muted);
    line-height: 13px;
    letter-spacing: 0.01em;
  }

  .compact .session-meta {
    font-size: 9px;
    line-height: 12px;
  }

  /* With "Always show year" on, the full date takes a third line. */
  .session-item.years {
    height: 56px;
  }

  .session-item.years.compact {
    height: 50px;
  }

  .session-time-line {
    font-size: 10px;
    color: var(--text-muted);
    line-height: 13px;
  }

  .compact .session-time-line {
    font-size: 9px;
    line-height: 12px;
  }

  /* In multi-select with full year dates, reclaim tree-dash slack on compact
     child rows so wide localized timestamps (such as Korean) still fit at 220px. */
  .session-item.years.compact:has(> .select-checkbox) > .tree-dash {
    width: 8px;
  }

  .session-item.years.compact > .tree-dash ~ .select-checkbox {
    margin-left: -8px;
  }

  .session-item.active .session-time-line {
    color: var(--text-secondary);
  }

  .star-error {
    min-width: 0;
    color: var(--accent-red);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  /* Project yields first so count, hostname, and agent stay legible. */
  .session-project {
    min-width: 0;
    flex: 0 100 auto;
    color: var(--text-secondary);
    font-weight: 500;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .meta-end {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    justify-content: flex-end;
    margin-left: auto;
    flex: 0 1 auto;
    min-width: 3.5em;
    max-width: 58%;
  }

  .meta-end--cross-agent {
    min-width: 0;
    max-width: 45%;
  }

  .meta-end--marks-only {
    min-width: 0;
  }

  /* Hostname yields before the agent label and caps its width so long hostnames
     stay compact; the full label remains in the tooltip. */
  .machine-tag {
    min-width: 0;
    flex-shrink: 1000;
    max-width: 68px;
    font-size: 9.5px;
    line-height: 13px;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  /* Agent label in its accent ink, normal case so it stays compact and meets
     contrast without shouting over titles. */
  .agent-tag {
    min-width: 0;
    flex-shrink: 1;
    font-size: 10px;
    font-weight: 500;
    line-height: 13px;
    color: color-mix(in srgb, var(--agent-ink, var(--text-muted)) 82%, var(--text-primary));
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .compact .agent-tag {
    font-size: 9px;
    line-height: 12px;
  }

  .session-time {
    white-space: nowrap;
    flex-shrink: 0;
    font-size: 10px;
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }

  .compact .session-time {
    font-size: 9px;
  }

  :global(.group-hint-icon) {
    flex-shrink: 0;
    color: var(--text-muted);
    opacity: 0.7;
  }

  .session-count {
    white-space: nowrap;
    flex-shrink: 0;
  }

  .session-unread-indicator {
    width: 7px;
    height: 7px;
    border-radius: 999px;
    background: var(--accent-blue);
    box-shadow: 0 0 0 1px color-mix(
      in srgb, var(--accent-blue) 24%, transparent
    );
    flex-shrink: 0;
  }

  /* A middle dot separates the count from the project or compact time before it. */
  .session-project + .session-count::before,
  .session-time + .session-count::before {
    content: "\00b7";
    margin-right: var(--space-3);
  }

  .continuation-badge {
    font-size: 9px;
    font-weight: 600;
    color: var(--accent-blue);
    white-space: nowrap;
    flex-shrink: 0;
  }

  /* Floating hover/keyboard action overlay anchored to Line 2 right so Line 1
     stays readable across widths and all root and branch buttons line up.
     Buttons keep 24x24px hit targets (WCAG 2.5.8), while the opaque backdrop
     clips to Line 2 so Line 1 text (and Line 3 in years mode) stays uncovered. */
  .row-actions {
    --actions-mask-top: 3px;
    --actions-mask-bottom: 1px;
    position: absolute;
    z-index: 2;
    bottom: 0;
    right: 2px;
    height: 24px;
    padding: 0 2px;
    display: flex;
    align-items: center;
    gap: 1px;
    background: linear-gradient(
      to bottom,
      transparent 0 var(--actions-mask-top),
      var(--row-bg) var(--actions-mask-top) calc(100% - var(--actions-mask-bottom)),
      transparent calc(100% - var(--actions-mask-bottom)) 100%
    );
    border-radius: 0 var(--radius-sm) var(--radius-sm) 0;
    opacity: 0;
    pointer-events: none;
    transition: opacity 0.12s;
  }

  .session-item.years .row-actions {
    --actions-mask-top: 3px;
    --actions-mask-bottom: 4px;
    top: 18px;
    bottom: auto;
  }

  .compact .row-actions {
    --actions-mask-top: 7px;
    --actions-mask-bottom: 1px;
    bottom: 0;
  }

  .compact .row-actions :global(svg) {
    transform: translateY(2.5px);
  }

  .session-item.years.compact .row-actions {
    --actions-mask-top: 5px;
    --actions-mask-bottom: 5px;
    top: 14px;
    bottom: auto;
  }

  .session-item.years.compact .row-actions :global(svg) {
    transform: none;
  }

  .row-actions::before {
    content: "";
    position: absolute;
    top: var(--actions-mask-top);
    bottom: var(--actions-mask-bottom);
    right: 100%;
    width: 14px;
    background: linear-gradient(to right, transparent, var(--row-bg));
    pointer-events: none;
  }

  .session-item:hover .row-actions,
  .row-actions:has(:focus-visible),
  .session-item:has(.session-info-link:focus-visible) .row-actions {
    opacity: 1;
    pointer-events: auto;
  }

  .star-btn {
    position: relative;
    width: 24px;
    height: 24px;
    display: flex;
    align-items: center;
    justify-content: center;
    border-radius: var(--radius-sm);
    color: var(--text-muted);
    flex-shrink: 0;
    transition: color 0.12s, background 0.12s;
  }

  .star-btn:hover {
    background: color-mix(in srgb, var(--text-primary) 6%, transparent);
    color: var(--text-secondary);
  }

  .star-btn.starred {
    color: var(--accent-amber);
  }

  .star-btn.starred:hover {
    color: var(--accent-amber);
    background: color-mix(in srgb, var(--accent-amber) 10%, transparent);
  }

  .later-slot,
  .end-slot {
    position: relative;
    display: flex;
    flex-shrink: 0;
  }

  .later-slot.later :global(svg) {
    color: var(--accent-blue);
  }

  .later-slot.later :global(circle) {
    fill: currentColor;
  }

  .later-slot.later :global(path) {
    stroke: var(--row-bg);
  }

  .end-slot.ended :global(svg) {
    color: var(--accent-green);
  }

  .end-slot.ended :global(circle) {
    fill: currentColor;
  }

  .end-slot.ended :global(path) {
    stroke: var(--row-bg);
  }

  :global(.context-menu) {
    position: fixed;
    z-index: var(--z-popover);
    background: var(--bg-surface);
    border: 1px solid var(--border-default);
    border-radius: 6px;
    box-shadow: var(--shadow-lg);
    padding: 4px 0;
    min-width: 120px;
  }

  :global(.context-menu .context-menu-item) {
    display: block;
    width: 100%;
    padding: 6px 14px;
    font-size: 12px;
    color: var(--text-primary);
    text-align: left;
    background: none;
    border: none;
    cursor: pointer;
    font-family: var(--font-sans);
  }

  :global(.context-menu .context-menu-item:hover) {
    background: var(--bg-surface-hover);
  }

  :global(.context-menu .context-menu-item:focus-visible) {
    background: var(--bg-surface-hover);
    outline: var(--focus-ring);
    outline-offset: -2px;
  }

  :global(.context-menu .context-menu-item.danger) {
    color: var(--accent-red, #e55);
  }

  :global(.context-menu .context-menu-item.danger:hover) {
    background: color-mix(in srgb, var(--accent-red, #e55) 10%, transparent);
  }

  :global(.project-editor) {
    position: fixed;
    z-index: var(--z-popover);
    display: flex;
    width: 300px;
    flex-direction: column;
    gap: 8px;
    padding: 10px;
  }

  :global(.project-editor-header),
  :global(.project-editor-header > div),
  :global(.project-editor-actions) {
    display: flex;
    align-items: center;
  }

  :global(.project-editor-header) {
    justify-content: space-between;
  }

  :global(.project-editor-header > div) {
    gap: var(--space-4);
  }

  :global(.project-editor-header strong) {
    color: var(--text-primary);
    font-size: 12px;
  }

  :global(.project-assignment-status) {
    color: var(--text-muted);
    font-size: 10px;
    font-weight: 550;
  }

  :global(.project-assignment-status.manual) {
    color: var(--accent-blue);
  }

  :global(.project-editor-current) {
    color: var(--text-secondary);
    font-size: 11px;
    overflow-wrap: anywhere;
  }

  :global(.project-editor-actions) {
    justify-content: flex-end;
    gap: 6px;
  }

  :global(.project-editor-feedback) {
    min-height: 16px;
    margin: 0;
    color: var(--text-muted);
    font-size: 10px;
  }

  :global(.project-editor-feedback.error-text) {
    color: var(--accent-red);
  }

  .select-checkbox {
    all: unset;
    /* Above the stretched session link. */
    position: relative;
    z-index: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 14px;
    height: 14px;
    flex-shrink: 0;
    border: 1.5px solid var(--border-default);
    border-radius: 3px;
    cursor: pointer;
    color: white;
    transition: background 0.1s, border-color 0.1s;
  }

  .select-checkbox:hover {
    border-color: var(--accent-blue);
  }

  .select-checkbox.checked {
    background: var(--accent-blue);
    border-color: var(--accent-blue);
  }
</style>

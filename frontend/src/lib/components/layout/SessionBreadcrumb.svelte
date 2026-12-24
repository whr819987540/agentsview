<script lang="ts">
  import DocbankStatus from "../content/DocbankStatus.svelte";
  import {
    ArrowDownToLineIcon,
    ChartColumnIcon,
    CheckIcon,
    ChevronDownIcon,
    CirclePlayIcon,
    CodeIcon,
    CopyIcon,
    EllipsisVerticalIcon,
    FileTextIcon,
    FolderIcon,
    AlignJustifyIcon,
    LightbulbIcon,
    LinkIcon,
    ListCollapseIcon,
    SearchIcon,
    SquareTerminalIcon,
    TriangleAlertIcon,
  } from "../../icons.js";
  import type { Session } from "../../api/types.js";
  import { copyToClipboard } from "../../utils/clipboard.js";
  import {
    agentColor,
    agentForeground,
    agentLabel,
    entrypointBadge,
  } from "../../utils/agents.js";
  import { formatCost } from "../../utils/format.js";
  import { normalizeMessagePreview } from "../../utils/messages.js";
  import { getGradeStyle, getGradeLabel } from "../../utils/grade.js";
  import { failureMessage } from "../../utils/failure.js";
  import { sessionDisplayId } from "../../utils/sessionDisplayId.js";
  import SessionFilterControl from "../filters/SessionFilterControl.svelte";
  import SidebarToggleButton from "./SidebarToggleButton.svelte";
  import { fitHeaderDensity } from "./header-density.js";
  import { SessionOpeners } from "./sessionOpeners.svelte.js";
  import {
    SessionUsage,
    type SessionUsageBreakdownEntry,
  } from "./sessionUsage.svelte.js";
  import SessionSignalPanels from "./SessionSignalPanels.svelte";
  import SessionPromptPicker from "./SessionPromptPicker.svelte";
  import { sessions } from "../../stores/sessions.svelte.js";
  import {
    buildCombinedLinkGraph,
    isSubagentHierarchy,
    sessionContinuations,
  } from "../../stores/sessionContinuations.svelte.js";
  import SessionContinuationPicker from "../sidebar/SessionContinuationPicker.svelte";
  import type { ContinuationPickerMode } from "../sidebar/session-continuation-picker.js";
  import {
    branchSessions,
    rowSessions,
    sessionEndMarks,
    type EndMarkKind,
    type EndMarkSession,
  } from "../../stores/sessionEndMarks.svelte.js";
  import { isBranchChild } from "../sidebar/session-list-utils.js";
  import { showFlash, Table, TableHeaderCell } from "@kenn-io/kit-ui";
  import { isComposingKey } from "../../search/find-input.js";
  import { getBasePath, router } from "../../stores/router.svelte.js";
  import { isRemoteConnection } from "../../api/runtime.js";
  import { modelAliases } from "../../stores/modelAliases.svelte.js";
  import { insights } from "../../stores/insights.svelte.js";
  import { sync } from "../../stores/sync.svelte.js";

  import { inSessionSearch } from "../../stores/inSessionSearch.svelte.js";
  import { messages as messagesStore } from "../../stores/messages.svelte.js";
  import { formatModelEffort } from "../../utils/model.js";
  import { ui } from "../../stores/ui.svelte.js";
  import { m } from "../../i18n/index.js";

  interface Props {
    session: Session | undefined;
    onBack: () => void;
  }

  let { session, onBack }: Props = $props();

  let continuationPicker = $state<{
    x: number;
    y: number;
    mode: ContinuationPickerMode;
  } | null>(null);

  let canSetLogicalPrevious = $derived(
    sessionContinuations.editable &&
      !!session &&
      !session.parent_session_id &&
      session.relationship_type !== "subagent",
  );

  let hasLogicalPrevious = $derived(
    !!session && sessionContinuations.previousBySession.has(session.id),
  );

  let canAddLogicalNext = $derived.by(() => {
    if (!sessionContinuations.editable || !session) return false;
    if (session.relationship_type === "subagent") return false;
    const { byId, parentById } = buildCombinedLinkGraph(
      sessions.sessions,
      sessionContinuations.previousBySession,
    );
    return !isSubagentHierarchy(session.id, byId, parentById);
  });

  function openContinuationPicker(mode: ContinuationPickerMode) {
    const rect = menuBtnEl?.getBoundingClientRect();
    continuationPicker = {
      x: rect ? rect.right - 320 : 120,
      y: rect ? rect.bottom + 4 : 60,
      mode,
    };
    closeMenu();
  }

  async function clearLogicalContinuation() {
    if (!session) return;
    const id = session.id;
    closeMenu();
    try {
      await sessionContinuations.clearPrevious(id);
      showFlash(m.continuation_unlinked_flash(), { tone: "success" });
    } catch {
      showFlash(m.continuation_unlink_failed(), { tone: "danger" });
    }
  }
  let copiedSessionId = $state("");
  let menuOpen = $state(false);
  let renaming = $state(false);
  let renameValue = $state("");
  // The name the editor opened with. Leaving it as it was saves nothing, so an
  // agent's title or the first message does not become a name the user chose.
  let renameInitial = "";
  // A rejected rename keeps the typed name and says why, so it can be
  // retried; the session it was for, so a switch drops it.
  let renameError = $state("");
  let renameSessionId = $state<string | undefined>();
  let renameInput = $state<HTMLInputElement | null>(null);
  let menuBtnEl = $state<HTMLButtonElement | null>(null);
  let actionsEl = $state<HTMLDivElement | null>(null);
  let menuEl = $state<HTMLDivElement | null>(null);

  $effect(() => {
    if (renameSessionId && renameSessionId !== session?.id) {
      renaming = false;
      renameError = "";
      renameSessionId = undefined;
    }
  });

  // A trashed session opened from search is read-only. Its usage,
  // directory, tool-sequence, rename, resume, and insight endpoints answer
  // 404, and the edits it would offer belong to live sessions, so the header
  // reads and offers those only for a live session.
  let liveSession = $derived(session?.deleted_at ? undefined : session);

  // The Resume/Open menu's state and the usage figures live in upstream's
  // shared helpers; this header keeps the fork's single-row markup.
  const openers = new SessionOpeners(() => liveSession);
  const usageStats = new SessionUsage(() => liveSession);

  // The fork writes the subagent count with the browser's grouping
  // ("1,500"), not the compact app format.
  let sessionCostTitle = $derived(
    usageStats.costIsRollup
      ? m.session_breadcrumb_total_cost_title({
          count: usageStats.rollupSubagentCount,
          countLabel: usageStats.rollupSubagentCount.toLocaleString(),
        })
      : m.session_breadcrumb_estimated_session_cost(),
  );

  let mainModelInfo = $derived(
    messagesStore.sessionId === session?.id
      ? messagesStore.displayMainModelInfo
      : { model: "", reasoningEffort: "" },
  );
  let mainModel = $derived(formatModelEffort(mainModelInfo));

  const gradeStyle = $derived(
    getGradeStyle(session?.health_grade),
  );

  function formatTokenCount(value: number): string {
    return Math.max(0, value).toLocaleString();
  }

  function formatBreakdownContext(entry: SessionUsageBreakdownEntry): string {
    const context =
      entry.input_tokens +
      entry.cache_creation_input_tokens +
      entry.cache_read_input_tokens;
    return formatTokenCount(context);
  }

  function formatBreakdownTitle(entry: SessionUsageBreakdownEntry): string {
    const parts = [
      entry.model ? modelAliases.name(entry.model) : entry.source,
      `${formatBreakdownContext(entry)} ctx`,
      `${formatTokenCount(entry.output_tokens)} out`,
    ];
    if (entry.has_cost) {
      parts.push(formatCost(entry.cost));
    }
    return parts.filter(Boolean).join(" · ");
  }

  async function copySessionId(
    rawId: string,
    sessionId: string,
  ) {
    const ok = await copyToClipboard(rawId);
    if (!ok) return;
    copiedSessionId = sessionId;
    setTimeout(() => {
      if (copiedSessionId === sessionId) copiedSessionId = "";
    }, 1500);
  }

  let copiedLinkId = $state("");
  let copiedLinkTimer: ReturnType<typeof setTimeout> | undefined;

  // A host app that embeds this page may set
  // `window.__KIT_UI_HOST_APP_LINK_BASE__` to a URL prefix ending in `/`, such
  // as `myapp://agentsview/`, for the archive on this computer only. Copy link
  // to session then copies that prefix plus the session route and filters.
  function hostSessionLink(href: string): string | null {
    const base = (window as { __KIT_UI_HOST_APP_LINK_BASE__?: unknown })
      .__KIT_UI_HOST_APP_LINK_BASE__;
    if (typeof base !== "string" || isRemoteConnection()) return null;
    return base + href.slice(getBasePath().length + 1);
  }

  async function copySessionLink() {
    if (!session) return;
    const id = session.id;
    const href = router.buildSessionHref(id);
    const url = hostSessionLink(href) ?? window.location.origin + href;
    const ok = await copyToClipboard(url);
    if (!ok) return;
    copiedLinkId = id;
    clearTimeout(copiedLinkTimer);
    copiedLinkTimer = setTimeout(() => {
      if (copiedLinkId === id) copiedLinkId = "";
    }, 1500);
  }

  function handleAgentAnalysis() {
    if (!session) return;
    insights.generateForSession(session);
    router.navigate("recall", { tab: "generated" });
  }

  const insightGenerationAvailable = $derived(
    sync.serverVersion?.insight_generation_available ??
      (sync.serverVersion?.read_only !== true),
  );

  function handleToolEffectiveness() {
    if (!session || !insightGenerationAvailable) return;
    closeMenu();
    insights.generateForSession(session, "tool_effectiveness");
    router.navigate("recall", { tab: "generated" });
  }

  function toggleMenu() {
    menuOpen = !menuOpen;
  }

  function closeMenu() {
    menuOpen = false;
  }

  function startRename() {
    renameError = "";
    if (!session) return;
    renameSessionId = session.id;
    renameValue =
      session.display_name
      ?? normalizeMessagePreview(session.first_message)
      ?? "";
    renameInitial = renameValue;
    renaming = true;
    closeMenu();
    requestAnimationFrame(() => renameInput?.select());
  }

  async function submitRename() {
    if (!renaming || !session) return;
    renaming = false;
    if (renameValue.trim() === renameInitial.trim()) return;
    const name = renameValue.trim() || null, id = session.id;
    try {
      await sessions.renameSession(id, name);
    } catch (error) {
      if (id !== session?.id) return;
      renameError = failureMessage(error);
      renaming = true;
    }
  }

  function cancelRename() {
    renaming = false;
    renameError = "";
  }

  interface EndMarkTarget {
    sessions: EndMarkSession[];
    kind: EndMarkKind;
  }

  /** The sidebar row whose end mark the header changes, as the sidebar
   *  shows it: a fork's own branch row, else the whole row of the group the
   *  session belongs to, with the row's shown session first. */
  function endMarkRow(current: Session): EndMarkTarget {
    const group = sessions.groupedSessions.find((g) =>
      g.sessions.some((s) => s.id === current.id),
    );
    if (!group) return { sessions: [current], kind: "row" };
    const own = group.sessions.find((s) => s.id === current.id);
    if (own && isBranchChild(own, group)) {
      return { sessions: branchSessions(own, group.sessions), kind: "branch" };
    }
    const shown = group.sessions.find((s) => s.id === group.primarySessionId) ?? current;
    return { sessions: rowSessions(shown, group.sessions), kind: "row" };
  }

  async function toggleEnded(row: EndMarkTarget) {
    closeMenu();
    try {
      await sessionEndMarks.toggle(row.sessions, row.kind);
    } catch {
      showFlash(m.session_end_mark_failed(), { tone: "danger" });
    }
  }

  async function toggleLater(row: EndMarkTarget) {
    closeMenu();
    try {
      await sessionEndMarks.toggleLater(row.sessions, row.kind);
    } catch {
      showFlash(m.session_later_mark_failed(), { tone: "danger" });
    }
  }

  async function handleDelete() {
    if (!session) return;
    closeMenu();
    try {
      await sessions.deleteSession(session.id);
    } catch {
      // silently fail
    }
  }

  async function handleRestore() {
    if (!session) return;
    closeMenu();
    try {
      await sessions.restoreSession(session.id);
    } catch (error) {
      showFlash(failureMessage(error), { tone: "danger" });
    }
  }

  function handleKeydown(e: KeyboardEvent) {
    if (e.key === "Escape") {
      if (renaming) {
        cancelRename();
      } else if (menuOpen) {
        closeMenu();
      } else if (openers.menuOpen) {
        openers.menuOpen = false;
      } else if (usageStats.breakdownOpen) {
        usageStats.breakdownOpen = false;
      } else if (usageStats.planUsageOpen) {
        usageStats.planUsageOpen = false;
      } else {
        return;
      }
      // Claim the key so the global Escape does not also leave the session.
      e.preventDefault();
      return;
    }
    if (openers.menuOpen && openers.isLocal) {
      // Number key shortcuts (1-9) for quick selection.
      const num = parseInt(e.key);
      if (num >= 1 && num <= 9) {
        const idx = num - 1;
        if (idx < openers.terminalOpeners.length) {
          e.preventDefault();
          void openers.resumeIn(openers.terminalOpeners[idx]!);
        }
      }
    }
  }

  function handleClickOutside(e: MouseEvent) {
    const target = e.target as Node;
    // Close actions menu
    if (menuOpen) {
      if (
        !menuEl?.contains(target) &&
        !menuBtnEl?.contains(target)
      ) {
        closeMenu();
      }
    }
    // Close open menu
    if (!(target as HTMLElement).closest?.(".open-group")) {
      openers.menuOpen = false;
    }
  }
</script>

<svelte:document
  onkeydown={handleKeydown}
  onclick={handleClickOutside}
/>

<div class="session-breadcrumb" data-usage-loaded={usageStats.loaded}>
  {#if !ui.isMobileViewport && !ui.sidebarOpen}
    <div
      class="sidebar-controls"
      data-sidebar-focus-region="content"
    >
      <SidebarToggleButton placement="content" />
      <SessionFilterControl
        showDisplay={false}
        showStarred={false}
        align="left"
      />
    </div>
  {/if}
  <button
    class="breadcrumb-link"
    onclick={onBack}
    title={m.session_breadcrumb_back_to_sessions()}
  >
    {m.session_breadcrumb_sessions()}
  </button>
  <span class="breadcrumb-sep">/</span>
  {#if renaming}
    <input
      class="rename-input"
      type="text"
      bind:value={renameValue}
      bind:this={renameInput}
      onkeydown={(e) => {
        if (isComposingKey(e)) {
          // Enter and Escape belong to the input method's candidate list.
          e.stopPropagation();
          return;
        }
        if (e.key === "Enter") submitRename();
        if (e.key === "Escape") {
          e.preventDefault();
          cancelRename();
        }
      }}
      onblur={submitRename}
    />
    {#if renameError}<span class="rename-error" role="alert" title={renameError}>{renameError}</span>{/if}
  {:else}
    <span class="breadcrumb-current">
      {session?.display_name ?? session?.project ?? ""}
    </span>
  {/if}
  {#if session}
    <span class="breadcrumb-meta" {@attach fitHeaderDensity(() => actionsEl)}>
      <span
        class="agent-badge"
        style:background={agentColor(session.agent)}
        style:color={agentForeground(session.agent)}
      >{agentLabel(session.agent, session.agent_label)}</span>
      {#if entrypointBadge(session.entrypoint)}
        <span class="agent-badge entrypoint-badge">{entrypointBadge(session.entrypoint)}</span>
      {/if}
      {#if session.agent === "antigravity-cli" && session.transcript_fidelity === "summary"}
        <a
          class="summary-badge"
          href="https://github.com/kenn-io/agentsview#antigravity-cli-high-resolution-transcripts"
          target="_blank"
          rel="noopener noreferrer"
          title={m.session_breadcrumb_summary_mode_tooltip()}
        >{m.session_breadcrumb_summary_mode()}</a>
      {/if}
      {#if session.parser_malformed_lines}
        <span
          class="malformed-badge"
          title={m.session_breadcrumb_malformed_lines_tooltip({
            count: session.parser_malformed_lines,
            countLabel: session.parser_malformed_lines.toLocaleString(),
          })}
        >{m.session_breadcrumb_malformed_lines({
          count: session.parser_malformed_lines,
          countLabel: session.parser_malformed_lines.toLocaleString(),
        })}</span>
      {/if}
      {#if (session.agent === "antigravity" || session.agent === "antigravity-cli") && session.decode_confidence === "low"}
        <span
          class="decode-badge"
          title={m.session_breadcrumb_antigravity_decode_confidence_low_tooltip()}
        >{m.session_breadcrumb_antigravity_decode_confidence_low()}</span>
      {/if}
      {#if session.started_at}
        <span class="session-time">
          {new Date(session.started_at).toLocaleDateString(
            undefined,
            {
              year: ui.alwaysShowYear ? "numeric" : undefined,
              month: "short",
              day: "numeric",
            },
          )}
          {new Date(session.started_at).toLocaleTimeString(
            undefined,
            { hour: "2-digit", minute: "2-digit" },
          )}
        </span>
      {/if}
      <button
        class="grade-badge"
        style:background={gradeStyle.bg}
        style:color={gradeStyle.text}
        style:border-color={gradeStyle.border}
        onclick={() => ui.toggleSignalPanel()}
        disabled={!liveSession}
        title={m.session_breadcrumb_session_health_and_tool_sequences()}
        aria-expanded={liveSession ? ui.signalPanelOpen : undefined}
      >
        {getGradeLabel(session.health_grade)}
      </button>
      {#if openers.showDropdown && liveSession}
        <span class="open-group">
          <button
            class="resume-btn"
            class:has-feedback-success={openers.feedback !== "" && openers.feedbackKind === "success"}
            class:has-feedback-error={openers.feedback !== "" && openers.feedbackKind === "error"}
            onclick={(e) => { e.stopPropagation(); openers.menuOpen = !openers.menuOpen; }}
            title={openers.canLaunch
              ? m.session_breadcrumb_resume_session_in_terminal()
              : m.session_breadcrumb_session_actions()}
            aria-label={openers.canLaunch
              ? m.session_breadcrumb_resume_session()
              : m.session_breadcrumb_session_actions()}
          >
            {#if openers.feedback}
              {#if openers.feedbackKind === "error"}
                <TriangleAlertIcon size="11" strokeWidth="2.2" aria-hidden="true" />
              {:else}
                <CheckIcon size="11" strokeWidth="2.4" aria-hidden="true" />
              {/if}
              {openers.feedback}
            {:else}
              {openers.canLaunch
                ? m.session_breadcrumb_resume()
                : m.session_breadcrumb_open()}
              <ChevronDownIcon size="8" strokeWidth="2.6" aria-hidden="true" />
            {/if}
          </button>
          {#if openers.menuOpen}
            <div class="open-menu">
              {#if openers.canLaunch}
                {#each openers.terminalOpeners as opener, i (opener.id)}
                  <button
                    class="open-menu-item"
                    onclick={() => void openers.resumeIn(opener)}
                  >
                    <span class="open-menu-num">{i + 1}</span>
                    <span class="open-menu-name">{opener.name}</span>
                  </button>
                {/each}
                <button class="open-menu-item" onclick={() => void openers.resumeDefault()}>
                  <span class="open-menu-num">
                    <SquareTerminalIcon size="10" strokeWidth="2" aria-hidden="true" />
                  </span>
                  <span class="open-menu-name">{m.session_breadcrumb_default_terminal()}</span>
                </button>
                {#if openers.codexLink}
                  <div class="open-menu-divider"></div>
                  <a
                    class="open-menu-item"
                    data-testid="codex-desktop-link"
                    href={openers.codexLink}
                    title={m.session_breadcrumb_open_in_codex_desktop()}
                  >
                    <span class="open-menu-num">
                      <CirclePlayIcon size="10" strokeWidth="2" aria-hidden="true" />
                    </span>
                    <span class="open-menu-name">{m.session_breadcrumb_open_in_codex_desktop()}</span>
                  </a>
                {/if}
                {#if openers.claudeLink}
                  <div class="open-menu-divider"></div>
                  <a
                    class="open-menu-item"
                    data-testid="claude-code-link"
                    href={openers.claudeLink}
                    title={m.session_breadcrumb_open_in_claude_code()}
                  >
                    <span class="open-menu-num">
                      <CirclePlayIcon size="10" strokeWidth="2" aria-hidden="true" />
                    </span>
                    <span class="open-menu-name">{m.session_breadcrumb_open_in_claude_code()}</span>
                  </a>
                {/if}
              {/if}
              {#if openers.canCopyCommand}
                {#if openers.canLaunch}<div class="open-menu-divider"></div>{/if}
                <button class="open-menu-item" onclick={() => void openers.copyResumeCommand()}>
                  <span class="open-menu-num">
                    <CopyIcon size="10" strokeWidth="2" aria-hidden="true" />
                  </span>
                  <span class="open-menu-name">{m.session_breadcrumb_copy_command()}</span>
                </button>
              {/if}
              {#if openers.isLocal}
              <button class="open-menu-item" onclick={() => void openers.copyFilePath()}>
                <span class="open-menu-num">
                  <FileTextIcon size="10" strokeWidth="2" aria-hidden="true" />
                </span>
                <span class="open-menu-name">{m.session_breadcrumb_copy_directory_path()}</span>
              </button>
              {#if openers.editorOpeners.length > 0 || openers.fileOpeners.length > 0}
                <div class="open-menu-divider"></div>
                <div class="open-menu-section">{m.session_breadcrumb_open_in()}</div>
                {#each openers.editorOpeners as opener (opener.id)}
                  <button
                    class="open-menu-item"
                    onclick={() => void openers.openIn(opener)}
                  >
                    <span class="open-menu-num">
                      {#if opener.id === "windows-terminal"}
                        <SquareTerminalIcon size="10" strokeWidth="2" aria-hidden="true" />
                      {:else}
                        <CodeIcon size="10" strokeWidth="2" aria-hidden="true" />
                      {/if}
                    </span>
                    <span class="open-menu-name">{opener.name}</span>
                  </button>
                {/each}
                {#each openers.fileOpeners as opener (opener.id)}
                  <button
                    class="open-menu-item"
                    onclick={() => void openers.openIn(opener)}
                  >
                    <span class="open-menu-num">
                      <FolderIcon size="10" strokeWidth="2" aria-hidden="true" />
                    </span>
                    <span class="open-menu-name">{opener.name}</span>
                  </button>
                {/each}
              {/if}
              {/if}
              {#if openers.canLaunch && openers.claudeDesktopOpener}
                <div class="open-menu-divider"></div>
                <button
                  class="open-menu-item"
                  onclick={() => void openers.resumeIn(openers.claudeDesktopOpener!)}
                >
                  <span class="open-menu-num">
                    <CirclePlayIcon size="10" strokeWidth="2" aria-hidden="true" />
                  </span>
                  <span class="open-menu-name">Claude Desktop</span>
                </button>
              {/if}
            </div>
          {/if}
        </span>
      {/if}
      {#if session.id}
        {@const rawId = sessionDisplayId(session.id)}
        <button
          class="session-id"
          title={m.session_breadcrumb_copy_session_id_value({ id: rawId })}
          onclick={() => copySessionId(rawId, session.id)}
        >
          {copiedSessionId === session.id
            ? m.session_breadcrumb_copied()
            : rawId.slice(0, 8)}
        </button>
      {/if}
      {#if usageStats.tokenSummary}
        <span class="token-badge token-badge--desktop">
          {usageStats.tokenSummary}
        </span>
        <span
          class="token-badge token-badge--mobile"
          title={usageStats.tokenSummary}
        >
          {usageStats.tokenSummary}
        </span>
      {/if}
      {#if usageStats.breakdownCount > 0}
        <!-- kit-ui-check-ignore: the fork's session header keeps its native usage disclosures so the header looks as it did. -->
        <details class="usage-breakdown" bind:open={usageStats.breakdownOpen}>
          <summary
            class="usage-breakdown-trigger"
            title={m.session_breadcrumb_usage_breakdown_title()}
          >
            {m.session_breadcrumb_usage_breakdown_steps({
              count: usageStats.breakdownCount,
              countLabel: usageStats.breakdownCount.toLocaleString(),
            })}
          </summary>
          {#if usageStats.breakdownOpen}
            <div class="usage-breakdown-menu">
              {#if usageStats.breakdownLoading}
                <div class="usage-breakdown-status">
                  {m.session_breadcrumb_usage_breakdown_loading()}
                </div>
              {:else if usageStats.breakdown.length === 0}
                <div class="usage-breakdown-status">
                  {m.session_breadcrumb_failed()}
                </div>
              {:else}
              {#each usageStats.breakdown as row (row.ordinal)}
                <div class="usage-breakdown-row" title={formatBreakdownTitle(row)}>
                  <span class="usage-breakdown-label">
                    {row.label}
                  </span>
                  <span class="usage-breakdown-model">
                    {row.model ? modelAliases.name(row.model) : row.source}
                  </span>
                  <span class="usage-breakdown-tokens">
                    {formatBreakdownContext(row)} ctx
                    <span aria-hidden="true">/</span>
                    {formatTokenCount(row.output_tokens)} out
                  </span>
                  {#if row.has_cost}
                    <span class="usage-breakdown-cost">
                      {formatCost(row.cost)}
                    </span>
                  {/if}
                </div>
              {/each}
              {/if}
            </div>
          {/if}
        </details>
      {/if}
      {#if usageStats.costLabel}
        <span class="cost-badge" title={sessionCostTitle}>
          {#if usageStats.costIsRollup}
            {m.session_breadcrumb_total_cost()}: {usageStats.costLabel}
          {:else}
            {usageStats.costLabel}
          {/if}
        </span>
      {/if}
      {#if usageStats.planUsageDisplay}
        {@const planUsage = usageStats.planUsageDisplay}
        <!-- Codex plan usage. describePlanUsage returns nothing for agents
             without plan usage, so other sessions never show this chip. -->
        <!-- kit-ui-check-ignore: the fork's session header keeps its native usage disclosures so the header looks as it did. -->
        <details class="plan-usage" bind:open={usageStats.planUsageOpen}>
          <summary
            class="usage-breakdown-trigger plan-usage-trigger"
            class:plan-usage-trigger--empty={!planUsage.hasFigures}
            title={usageStats.planUsageTitle}
          >
            {#if usageStats.planUsageWarnings.length > 0}
              <TriangleAlertIcon size="10" strokeWidth="2.2" aria-hidden="true" />
            {/if}
            {planUsage.trigger}
            {#if usageStats.planUsageSrText}
              <span class="kit-sr-only">, {usageStats.planUsageSrText}</span>
            {/if}
          </summary>
          {#if usageStats.planUsageOpen}
            {@const rootId = planUsage.countedUnder}
            {@const showFiveHour = planUsage.groups.some((g) => g.fiveHour)}
            <div class="usage-breakdown-menu plan-usage-menu">
              {#if rootId}
                <a
                  class="plan-usage-headline plan-usage-root"
                  href={router.buildSessionHref(rootId)}
                  onclick={(event) => {
                    event.preventDefault();
                    usageStats.planUsageOpen = false;
                    router.navigateToSession(rootId);
                  }}
                >
                  {usageStats.countedUnderLabel}
                </a>
              {:else}
                <div class="plan-usage-headline">{planUsage.headline}</div>
              {/if}
              {#if planUsage.staleNote}
                <div class="plan-usage-stale">{planUsage.staleNote}</div>
              {/if}
              {#if planUsage.totals.length > 0}
                <ul class="plan-usage-totals">
                  {#each planUsage.totals as line (line)}
                    <li>{line}</li>
                  {/each}
                </ul>
              {/if}
              {#if planUsage.groups.length > 0}
                <Table unsorted
                  class="plan-usage-groups"
                  stickyHeader={false}
                  aria-label={m.plan_usage_title()}
                >
                  {#snippet header()}
                    <TableHeaderCell label={m.plan_usage_col_split()} />
                    <TableHeaderCell label={m.plan_usage_col_weekly()} numeric />
                    {#if showFiveHour}
                      <TableHeaderCell label={m.plan_usage_col_five_hour()} numeric />
                    {/if}
                    <TableHeaderCell label={m.plan_usage_col_credits()} numeric />
                  {/snippet}
                  {#each planUsage.groups as group (group.key)}
                    <tr>
                      <td>{group.label}</td>
                      <td class="plan-usage-num">{group.weekly}</td>
                      {#if showFiveHour}
                        <td class="plan-usage-num">{group.fiveHour}</td>
                      {/if}
                      <td class="plan-usage-num">{group.credits}</td>
                    </tr>
                  {/each}
                </Table>
              {/if}
              {#if planUsage.hasFigures}
                <p class="plan-usage-note">{m.plan_usage_credits_note()}</p>
              {/if}
              {#if usageStats.captureCoverageLines.length > 0}
                <div class="plan-usage-capture">
                  {#each usageStats.captureCoverageLines as line (line)}
                    <div>{line}</div>
                  {/each}
                </div>
              {/if}
            </div>
          {/if}
        </details>
      {/if}
      {#if mainModelInfo.model}
        <span
          class="model-badge"
          class:model-badge--with-effort={mainModelInfo.reasoningEffort}
          title={mainModel}
        ><span class="model-badge__model">{mainModelInfo.model}</span>{#if mainModelInfo.reasoningEffort}{" "}<span class="model-badge__effort">{mainModelInfo.reasoningEffort}</span>{/if}</span>
      {/if}
      <div class="actions-wrapper" bind:this={actionsEl}>
        <button
          class="scroll-bottom-btn"
          title={m.message_list_scroll_to_bottom()}
          onclick={() => ui.scrollToBottom()}
          aria-label={m.message_list_scroll_to_bottom()}
        >
          <ArrowDownToLineIcon size="13" strokeWidth="2" aria-hidden="true" />
        </button>
        <button
          class="bulk-block-btn"
          title={m.message_list_collapse_visible_blocks()}
          onclick={() => ui.collapseVisibleBlocks()}
          aria-label={m.message_list_collapse_visible_blocks()}
        >
          <ListCollapseIcon size="13" strokeWidth="2" aria-hidden="true" />
        </button>
        <button
          class="bulk-block-btn"
          title={m.message_list_expand_visible_blocks()}
          onclick={() => ui.expandVisibleBlocks()}
          aria-label={m.message_list_expand_visible_blocks()}
        >
          <AlignJustifyIcon size="13" strokeWidth="2" aria-hidden="true" />
        </button>
        <button
          class="link-btn"
          class:link-btn--copied={copiedLinkId === session?.id}
          title={m.session_breadcrumb_copy_link_to_session()}
          onclick={copySessionLink}
          aria-label={m.session_breadcrumb_copy_link_to_session()}
        >
          {#if copiedLinkId === session?.id}
            <CheckIcon size="13" strokeWidth="2.4" aria-hidden="true" />
          {:else}
            <LinkIcon size="13" strokeWidth="2" aria-hidden="true" />
          {/if}
        </button>
        <button
          class="minimap-btn"
          class:minimap-btn--active={ui.vitalsOpen}
          title={ui.vitalsOpen
            ? m.session_breadcrumb_hide_session_analysis()
            : m.session_breadcrumb_show_session_analysis()}
          onclick={() => ui.toggleVitals()}
          aria-label={ui.vitalsOpen
            ? m.session_breadcrumb_hide_session_analysis()
            : m.session_breadcrumb_show_session_analysis()}
        >
          <ChartColumnIcon size="13" strokeWidth="2" aria-hidden="true" />
        </button>
        <!-- The fork header shows no prompt-picker button; the `t` shortcut
             opens the picker from this invisible anchor. -->
        <SessionPromptPicker hiddenTrigger />
        {#if liveSession}
          <button
            class="insight-btn"
            title={m.insights_page_agent_analysis()}
            aria-label={m.insights_page_agent_analysis()}
            onclick={handleAgentAnalysis}
          >
            <LightbulbIcon size="13" strokeWidth="2" aria-hidden="true" />
          </button>
        {/if}
        <button
          class="find-btn"
          class:find-btn--active={inSessionSearch.isOpen}
          title={m.session_breadcrumb_find_in_session_shortcut()}
          onclick={() => inSessionSearch.toggle()}
          aria-label={m.session_breadcrumb_find_in_session()}
        >
          <SearchIcon size="13" strokeWidth="2" aria-hidden="true" />
        </button>
        <button
          class="actions-btn"
          title={m.session_breadcrumb_session_actions()}
          aria-label={m.session_breadcrumb_session_actions()}
          bind:this={menuBtnEl}
          onclick={toggleMenu}
        >
          <EllipsisVerticalIcon size="14" strokeWidth="2.4" aria-hidden="true" />
        </button>
        {#if menuOpen}
          <div class="actions-menu" bind:this={menuEl}>
            <!-- Narrow headers have no room for the scroll and bulk block
                 buttons. -->
            <button
              class="actions-menu-item actions-menu-item--narrow"
              onclick={() => {
                ui.scrollToBottom();
                closeMenu();
              }}
            >
              {m.message_list_scroll_to_bottom()}
            </button>
            <button
              class="actions-menu-item actions-menu-item--narrow"
              onclick={() => {
                ui.collapseVisibleBlocks();
                closeMenu();
              }}
            >
              {m.message_list_collapse_visible_blocks()}
            </button>
            <button
              class="actions-menu-item actions-menu-item--narrow"
              onclick={() => {
                ui.expandVisibleBlocks();
                closeMenu();
              }}
            >
              {m.message_list_expand_visible_blocks()}
            </button>
            {#if liveSession}
              <button
                class="actions-menu-item"
                onclick={startRename}
              >
                {m.session_breadcrumb_rename()}
              </button>
              {#if sessionEndMarks.editable}
                {@const endRow = endMarkRow(session)}
                {@const later = sessionEndMarks.isLater(endRow.sessions, endRow.kind)}
                {@const ended = sessionEndMarks.isEnded(endRow.sessions, endRow.kind)}
                <button
                  class="actions-menu-item"
                  onclick={() => void toggleLater(endRow)}
                >
                  {later ? m.session_later_mark_unmark() : m.session_later_mark_mark()}
                </button>
                <button
                  class="actions-menu-item"
                  onclick={() => void toggleEnded(endRow)}
                >
                  {ended ? m.session_end_mark_unmark() : m.session_end_mark_mark()}
                </button>
              {/if}
              {#if canSetLogicalPrevious}
                {#if !hasLogicalPrevious}
                  <button
                    class="actions-menu-item"
                    onclick={() => openContinuationPicker("set-previous")}
                  >
                    {m.continuation_menu_set_previous()}
                  </button>
                {:else}
                  <button
                    class="actions-menu-item"
                    onclick={() => openContinuationPicker("set-previous")}
                  >
                    {m.continuation_menu_change_previous()}
                  </button>
                {/if}
              {/if}
              {#if sessionContinuations.editable && hasLogicalPrevious}
                <!-- Also offered for an inactive link, which a sync left
                     behind when this session gained a native parent or
                     became a subagent. -->
                <button
                  class="actions-menu-item"
                  onclick={() => void clearLogicalContinuation()}
                >
                  {m.continuation_menu_clear_previous()}
                </button>
              {/if}
              {#if canAddLogicalNext}
                <button
                  class="actions-menu-item"
                  onclick={() => openContinuationPicker("add-next")}
                >
                  {m.continuation_menu_add_next()}
                </button>
              {/if}
              {#if insightGenerationAvailable}
                <button
                  class="actions-menu-item"
                  onclick={handleToolEffectiveness}
                >
                  {m.session_breadcrumb_tool_effectiveness()}
                </button>
              {/if}
              <button
                class="actions-menu-item danger"
                onclick={handleDelete}
              >
                {m.session_breadcrumb_delete()}
              </button>
            {:else}
              <!-- A trashed session offers Restore where Delete was. -->
              <button
                class="actions-menu-item"
                onclick={() => void handleRestore()}
              >
                {m.trash_restore()}
              </button>
            {/if}
          </div>
        {/if}
      </div>
    </span>
  {/if}
</div>

<DocbankStatus />

{#if ui.signalPanelOpen && liveSession}
  <!-- The fork's diagnostics panel has no heading or close button; the
       grade chip opens and closes it. -->
  <SessionSignalPanels session={liveSession} />
{/if}

{#if continuationPicker && liveSession}
  <SessionContinuationPicker
    x={continuationPicker.x}
    y={continuationPicker.y}
    session={liveSession}
    mode={continuationPicker.mode}
    onclose={() => (continuationPicker = null)}
  />
{/if}

<style>
  .session-breadcrumb {
    display: flex;
    align-items: center;
    gap: 6px;
    height: 32px;
    padding: 0 14px;
    border-bottom: 1px solid var(--border-muted);
    flex-shrink: 0;
    font-size: 11px;
    color: var(--text-muted);
  }

  .sidebar-controls {
    position: relative;
    display: flex;
    align-items: center;
  }

  .breadcrumb-link {
    color: var(--text-muted);
    font-size: 11px;
    font-weight: 500;
    cursor: pointer;
    transition: color 0.12s;
  }

  .breadcrumb-link:hover {
    color: var(--accent-blue);
  }

  .breadcrumb-sep {
    opacity: 0.3;
    font-size: 10px;
  }

  .breadcrumb-current {
    color: var(--text-primary);
    font-weight: 500;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    flex: 1;
    min-width: 0;
  }

  .rename-input {
    flex: 1;
    min-width: 0;
    font-size: 11px;
    font-weight: 500;
    color: var(--text-primary);
    background: var(--bg-surface);
    border: 1px solid var(--accent-blue);
    border-radius: 4px;
    padding: 2px 6px;
    outline: none;
    font-family: inherit;
  }

  .rename-error {
    color: var(--accent-red);
    font-size: 11px;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    min-width: 0;
  }

  .breadcrumb-meta {
    display: flex;
    align-items: center;
    gap: 6px;
    margin-left: auto;
    min-width: 0;
    flex-shrink: 1;
  }

  .agent-badge {
    font-size: 9px;
    font-weight: 600;
    padding: 1px 6px;
    border-radius: 8px;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    color: white;
    flex-shrink: 0;
    background: var(--text-muted);
  }

  .entrypoint-badge {
    opacity: 0.8;
  }

  .summary-badge {
    font-size: 9px;
    font-weight: 600;
    padding: 1px 6px;
    border-radius: 8px;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    flex-shrink: 0;
    color: var(--accent-amber, #e0a458);
    background: color-mix(in srgb, var(--accent-amber, #e0a458) 18%, transparent);
    border: 1px solid color-mix(in srgb, var(--accent-amber, #e0a458) 40%, transparent);
    text-decoration: none;
    white-space: nowrap;
  }

  .summary-badge:hover {
    text-decoration: underline;
  }

  .malformed-badge {
    display: inline-flex;
    align-items: center;
    font-size: 9px;
    font-weight: 600;
    padding: 1px 6px;
    border-radius: 8px;
    letter-spacing: 0.02em;
    flex-shrink: 0;
    color: var(--accent-amber, #e0a458);
    background: color-mix(in srgb, var(--accent-amber, #e0a458) 18%, transparent);
    border: 1px solid color-mix(in srgb, var(--accent-amber, #e0a458) 40%, transparent);
    white-space: nowrap;
    cursor: default;
  }

  .decode-badge {
    font-size: 9px;
    font-weight: 600;
    padding: 1px 6px;
    border-radius: 8px;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    flex-shrink: 0;
    color: var(--accent-red, #e55);
    background: color-mix(in srgb, var(--accent-red, #e55) 16%, transparent);
    border: 1px solid color-mix(in srgb, var(--accent-red, #e55) 45%, transparent);
    white-space: nowrap;
    cursor: help;
  }

  .session-time {
    font-size: 10px;
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    flex-shrink: 0;
  }

  .grade-badge {
    display: inline-flex;
    align-items: center;
    padding: 1px 6px;
    border-radius: 4px;
    font-size: 11px;
    font-weight: 700;
    border: 1px solid;
    cursor: pointer;
    line-height: 1.4;
  }

  .grade-badge:hover:not(:disabled) {
    opacity: 0.85;
  }

  /* A trashed session shows its grade without the diagnostics panel. */
  .grade-badge:disabled {
    cursor: default;
  }

  .open-group {
    position: relative;
    display: flex;
    align-items: center;
    flex-shrink: 0;
  }

  .resume-btn {
    display: flex;
    align-items: center;
    gap: 4px;
    font-size: 10px;
    font-weight: 500;
    color: var(--text-muted);
    padding: 1px 8px;
    border-radius: 4px;
    background: var(--bg-tertiary);
    cursor: pointer;
    white-space: nowrap;
    flex-shrink: 0;
    transition: color 0.15s, background 0.15s;
  }

  .resume-btn:hover {
    color: var(--text-secondary);
    background: var(--bg-surface-hover);
  }

  .resume-btn.has-feedback-success {
    color: var(--accent-green, #2ea043);
  }

  .resume-btn.has-feedback-error {
    color: var(--accent-red, #e55);
  }

  .open-menu {
    position: absolute;
    top: 100%;
    right: 0;
    margin-top: 4px;
    background: var(--bg-primary);
    border: 1px solid var(--border-default);
    border-radius: 8px;
    padding: 4px;
    min-width: 200px;
    z-index: var(--z-popover);
    box-shadow: var(--shadow-lg);
  }

  .open-menu-item {
    display: flex;
    align-items: center;
    gap: var(--space-4);
    width: 100%;
    padding: 6px 10px;
    font-size: 13px;
    color: var(--text-primary);
    text-decoration: none;
    border-radius: 5px;
    cursor: pointer;
    transition: background 0.1s;
  }

  .open-menu-item:hover {
    background: var(--bg-surface-hover);
  }

  .open-menu-num {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 18px;
    font-size: 11px;
    font-weight: 500;
    color: var(--text-muted);
    flex-shrink: 0;
  }

  .open-menu-name {
    flex: 1;
    font-weight: 500;
  }

  .open-menu-divider {
    height: 1px;
    background: var(--border-muted);
    margin: 4px 0;
  }

  .open-menu-section {
    padding: 4px 10px 2px;
    font-size: 10px;
    font-weight: 600;
    color: var(--text-muted);
    text-transform: uppercase;
    letter-spacing: 0.04em;
  }

  .session-id {
    font-size: 10px;
    font-family: "SF Mono", "Menlo", "Consolas", monospace;
    color: var(--text-muted);
    cursor: pointer;
    padding: 1px 5px;
    border-radius: 4px;
    background: var(--bg-tertiary);
    transition: color 0.15s, background 0.15s;
    white-space: nowrap;
    flex-shrink: 0;
  }

  .session-id:hover {
    color: var(--text-secondary);
    background: var(--bg-surface-hover);
  }

  .token-badge {
    font-size: 10px;
    font-variant-numeric: tabular-nums;
    color: var(--text-muted);
    padding: 1px 5px;
    border-radius: 4px;
    background: var(--bg-tertiary);
    white-space: nowrap;
    flex-shrink: 0;
  }

  .token-badge--mobile {
    display: none;
    white-space: nowrap;
  }

  .cost-badge {
    font-size: 10px;
    font-variant-numeric: tabular-nums;
    color: var(--text-muted);
    padding: 1px 5px;
    border-radius: 4px;
    background: var(--bg-tertiary);
    white-space: nowrap;
    flex-shrink: 0;
  }

  .usage-breakdown,
  .plan-usage {
    position: relative;
    flex-shrink: 0;
  }

  .plan-usage-trigger {
    display: inline-flex;
    align-items: center;
    gap: 4px;
  }

  .plan-usage-trigger--empty {
    font-style: italic;
  }

  .plan-usage[open] .usage-breakdown-trigger {
    color: var(--text-secondary);
    background: var(--bg-surface-hover);
  }

  .plan-usage-menu {
    width: min(420px, calc(100vw - 24px));
    max-height: 360px;
    padding: 8px 10px;
    display: flex;
    flex-direction: column;
    gap: 6px;
    font-size: 11px;
    color: var(--text-secondary);
  }

  .plan-usage-headline {
    font-weight: 600;
    color: var(--text-primary);
  }

  .plan-usage-root {
    color: var(--accent-blue);
    text-decoration: none;
  }

  .plan-usage-root:hover {
    text-decoration: underline;
  }

  .plan-usage-stale {
    color: var(--accent-amber);
  }

  .plan-usage-totals {
    margin: 0;
    padding: 0;
    list-style: none;
    font-variant-numeric: tabular-nums;
  }

  .plan-usage-menu :global(.plan-usage-groups) {
    flex: none;
    border: 1px solid var(--border-muted);
    border-radius: 4px;
  }

  .plan-usage-num {
    text-align: right;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .plan-usage-note,
  .plan-usage-capture {
    margin: 0;
    color: var(--text-muted);
    line-height: 1.4;
  }

  .plan-usage-capture {
    padding-top: 6px;
    border-top: 1px solid var(--border-muted);
  }

  .usage-breakdown-trigger {
    list-style: none;
    font-size: 10px;
    font-variant-numeric: tabular-nums;
    color: var(--text-muted);
    padding: 1px 5px;
    border-radius: 4px;
    background: var(--bg-tertiary);
    white-space: nowrap;
    cursor: pointer;
  }

  .usage-breakdown-trigger::-webkit-details-marker {
    display: none;
  }

  .usage-breakdown[open] .usage-breakdown-trigger,
  .usage-breakdown-trigger:hover {
    color: var(--text-secondary);
    background: var(--bg-surface-hover);
  }

  .usage-breakdown-menu {
    position: absolute;
    top: 100%;
    right: 0;
    margin-top: 4px;
    width: min(460px, calc(100vw - 24px));
    max-height: 260px;
    overflow: auto;
    padding: 6px;
    border: 1px solid var(--border-default);
    border-radius: 6px;
    background: var(--bg-primary);
    box-shadow: var(--shadow-lg);
    z-index: var(--z-popover);
  }

  .usage-breakdown-status {
    padding: 5px 6px;
    font-size: 11px;
    color: var(--text-muted);
  }

  .usage-breakdown-row {
    display: grid;
    grid-template-columns: minmax(62px, 0.85fr) minmax(90px, 1fr) max-content max-content;
    gap: 8px;
    align-items: center;
    padding: 5px 6px;
    border-radius: 4px;
    font-size: 11px;
    line-height: 1.25;
    color: var(--text-secondary);
  }

  .usage-breakdown-row:hover {
    background: var(--bg-surface-hover);
  }

  .usage-breakdown-label,
  .usage-breakdown-model {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .usage-breakdown-label {
    color: var(--text-primary);
    font-weight: 500;
  }

  .usage-breakdown-model {
    color: var(--text-muted);
  }

  .usage-breakdown-tokens,
  .usage-breakdown-cost {
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .usage-breakdown-cost {
    color: var(--text-muted);
  }

  .model-badge {
    display: inline-flex;
    align-items: center;
    min-width: 0;
    max-width: min(280px, 28vw);
    font-size: 10px;
    color: var(--text-muted);
    padding: 1px 5px;
    border-radius: 4px;
    background: var(--bg-tertiary);
    white-space: nowrap;
    overflow: hidden;
    flex-shrink: 1;
  }

  .model-badge__model {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .model-badge--with-effort {
    min-width: 39px;
  }

  .model-badge__effort {
    flex-shrink: 0;
    margin-left: 4px;
  }

  .actions-wrapper {
    position: relative;
    display: flex;
    align-items: center;
    gap: 2px;
  }

  .scroll-bottom-btn,
  .bulk-block-btn,
  .link-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 22px;
    height: 22px;
    border: none;
    border-radius: var(--radius-sm, 4px);
    background: transparent;
    color: var(--text-muted);
    cursor: pointer;
    transition: background 0.15s, color 0.15s;
    flex-shrink: 0;
  }

  .scroll-bottom-btn:hover,
  .bulk-block-btn:hover {
    background: var(--bg-surface-hover);
    color: var(--text-secondary);
  }

  .link-btn:hover {
    background: var(--bg-surface-hover);
    color: var(--accent-blue);
  }

  .link-btn--copied {
    color: var(--accent-green, #2ea043);
  }

  .minimap-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 22px;
    height: 22px;
    border: none;
    border-radius: var(--radius-sm, 4px);
    background: transparent;
    color: var(--text-muted);
    cursor: pointer;
    transition: background 0.15s, color 0.15s;
    flex-shrink: 0;
  }

  .minimap-btn:hover {
    background: var(--bg-surface-hover);
    color: var(--accent-blue);
  }

  .minimap-btn--active {
    color: var(--accent-blue);
    background: color-mix(
      in srgb,
      var(--accent-blue) 12%,
      transparent
    );
  }

  .find-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 22px;
    height: 22px;
    border: none;
    border-radius: var(--radius-sm, 4px);
    background: transparent;
    color: var(--text-muted);
    cursor: pointer;
    transition: background 0.15s, color 0.15s;
    flex-shrink: 0;
  }

  .find-btn:hover {
    background: var(--bg-surface-hover);
    color: var(--accent-blue);
  }

  .insight-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 22px;
    height: 22px;
    border: none;
    border-radius: var(--radius-sm, 4px);
    background: transparent;
    color: var(--text-muted);
    cursor: pointer;
    transition: background 0.15s, color 0.15s;
    flex-shrink: 0;
  }

  .insight-btn:hover {
    background: var(--bg-surface-hover);
    color: var(--accent-blue);
  }

  .find-btn--active {
    color: var(--accent-blue);
    background: color-mix(in srgb, var(--accent-blue) 12%, transparent);
  }

  .actions-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 22px;
    height: 22px;
    border: none;
    border-radius: var(--radius-sm, 4px);
    background: transparent;
    color: var(--text-muted);
    cursor: pointer;
    transition: background 0.15s, color 0.15s;
    flex-shrink: 0;
  }

  .actions-btn:hover {
    background: var(--bg-surface-hover);
    color: var(--text-secondary);
  }

  .actions-menu {
    position: absolute;
    top: 100%;
    right: 0;
    z-index: var(--z-popover);
    margin-top: 4px;
    background: var(--bg-surface);
    border: 1px solid var(--border-default);
    border-radius: 6px;
    box-shadow: var(--shadow-lg);
    padding: 4px 0;
    min-width: 120px;
  }

  .actions-menu-item {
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

  .actions-menu-item:hover {
    background: var(--bg-surface-hover);
  }

  .actions-menu-item--narrow {
    display: none;
  }

  .actions-menu-item.danger {
    color: var(--accent-red, #e55);
  }

  .actions-menu-item.danger:hover {
    background: color-mix(
      in srgb,
      var(--accent-red, #e55) 10%,
      transparent
    );
  }

  /* Tighter layouts for a header without room for everything, chosen by
     measuring it (header-density.ts). The steps add up: a tight header is also
     compact. */
  .session-breadcrumb:global([data-density~="compact"]) .breadcrumb-meta {
    gap: 2px;
  }

  .session-breadcrumb:global([data-density~="compact"]) .session-time,
  .session-breadcrumb:global([data-density~="compact"]) .token-badge--desktop,
  .session-breadcrumb:global([data-density~="compact"]) .session-id,
  .session-breadcrumb:global([data-density~="compact"]) .usage-breakdown,
  .session-breadcrumb:global([data-density~="compact"]) .scroll-bottom-btn,
  .session-breadcrumb:global([data-density~="compact"]) .bulk-block-btn {
    display: none;
  }

  .session-breadcrumb:global([data-density~="compact"]) .token-badge--mobile {
    display: inline-flex;
    font-size: 9px;
    padding: 1px 4px;
    max-width: 110px;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  /* The session actions menu offers the scroll and bulk block commands
     instead. */
  .session-breadcrumb:global([data-density~="compact"]) .actions-menu-item--narrow {
    display: block;
  }

  .session-breadcrumb:global([data-density~="tight"]) {
    gap: 4px;
    padding: 0 6px;
  }

  .session-breadcrumb:global([data-density~="tight"]) .breadcrumb-meta {
    gap: 1px;
  }

  .session-breadcrumb:global([data-density~="tight"]) .breadcrumb-meta > .agent-badge {
    display: none;
  }

  .session-breadcrumb:global([data-density~="tight"]) .actions-wrapper {
    gap: 0;
  }

  .session-breadcrumb:global([data-density~="no-usage"]) .token-badge,
  .session-breadcrumb:global([data-density~="no-usage"]) .cost-badge {
    display: none;
  }

  .session-breadcrumb:global([data-density~="actions-only"]) .breadcrumb-meta > :not(.actions-wrapper) {
    display: none;
  }
</style>

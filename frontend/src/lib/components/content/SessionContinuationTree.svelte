<script lang="ts">
  import { IconButton, showFlash } from "@kenn-io/kit-ui";
  import { fetchSessionContinuationChain } from "../../api/continuationChain.js";
  import type {
    DbSessionContinuationChain,
    DbSessionContinuationNode,
  } from "../../api/generated/index.js";
  import { m } from "../../i18n/index.js";
  import { CornerDownRightIcon, LinkIcon, PlusIcon, XIcon } from "../../icons.js";
  import { router } from "../../stores/router.svelte.js";
  import {
    buildCombinedLinkGraph,
    isSubagentHierarchy,
    sessionContinuations,
  } from "../../stores/sessionContinuations.svelte.js";
  import { sessions } from "../../stores/sessions.svelte.js";
  import type { SessionGroupInput } from "../../stores/sessionGroups.js";
  import { ui } from "../../stores/ui.svelte.js";
  import { agentColor, agentLabel } from "../../utils/agents.js";
  import { formatNumber, formatRelativeTime } from "../../utils/format.js";
  import { previewMessage } from "../../utils/messages.js";
  import SessionContinuationPicker from "../sidebar/SessionContinuationPicker.svelte";
  import type { ContinuationPickerMode } from "../sidebar/session-continuation-picker.js";

  interface Props {
    sessionId: string;
    session?: SessionGroupInput;
  }

  let { sessionId, session }: Props = $props();

  let chain = $state<DbSessionContinuationChain | null>(null);
  let requestSerial = 0;
  let picker = $state<{ x: number; y: number; mode: ContinuationPickerMode } | null>(null);
  let unlinking = $state(false);

  $effect(() => {
    const id = sessionId;
    // Track store mutations so linking/unlinking refreshes the panel.
    void sessionContinuations.revision;
    const hasLink = sessionContinuations.hasRelation(id);
    const serial = ++requestSerial;
    if (!hasLink) {
      chain = null;
      return;
    }

    const controller = new AbortController();
    fetchSessionContinuationChain(id, controller.signal)
      .then((next) => {
        if (serial === requestSerial) {
          chain = next;
        }
      })
      .catch((err) => {
        if (serial === requestSerial && !controller.signal.aborted) {
          chain = null;
          console.error("failed to load logical continuation chain", err);
        }
      });
    return () => controller.abort();
  });

  function flattenNodes(node: DbSessionContinuationNode): DbSessionContinuationNode[] {
    const out = [node];
    for (const child of node.children) {
      out.push(...flattenNodes(child));
    }
    return out;
  }

  let rows = $derived(chain?.root ? flattenNodes(chain.root) : []);
  let visible = $derived(rows.length > 1);

  let anchorSession = $derived.by((): SessionGroupInput | undefined => {
    if (session && session.id === sessionId) return session;
    return sessions.sessions.find((s) => s.id === sessionId);
  });

  let canSetPrevious = $derived(
    sessionContinuations.editable &&
      !!anchorSession &&
      !anchorSession.parent_session_id &&
      anchorSession.relationship_type !== "subagent",
  );

  let hasPrevious = $derived(sessionContinuations.previousBySession.has(sessionId));

  let canAddNext = $derived.by(() => {
    if (!sessionContinuations.editable || !anchorSession) return false;
    const { byId, parentById } = buildCombinedLinkGraph(
      sessions.sessions,
      sessionContinuations.previousBySession,
    );
    return !isSubagentHierarchy(anchorSession.id, byId, parentById);
  });

  function nodeTitle(node: DbSessionContinuationNode): string {
    const name = (node.display_name ?? "").trim();
    if (name) return name;
    const preview = previewMessage(node.first_message ?? "").text;
    if (preview) return preview;
    return node.id || m.continuation_picker_untitled();
  }

  function messageCountLabel(count: number): string {
    return m.session_tree_message_count({
      count,
      countLabel: formatNumber(count),
    });
  }

  function navigate(
    event: MouseEvent & { currentTarget: HTMLAnchorElement },
    id: string,
  ) {
    if (
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return;
    }
    event.preventDefault();
    router.navigateToSession(id);
  }

  function openPicker(event: MouseEvent, mode: ContinuationPickerMode) {
    const target = event.currentTarget as HTMLElement | null;
    const rect = target?.getBoundingClientRect();
    picker = {
      x: rect ? rect.left - 240 : event.clientX,
      y: rect ? rect.bottom + 4 : event.clientY,
      mode,
    };
  }

  async function unlinkCurrent() {
    if (unlinking) return;
    unlinking = true;
    try {
      await sessionContinuations.clearPrevious(sessionId);
      showFlash(m.continuation_unlinked_flash(), { tone: "success" });
    } catch {
      showFlash(m.continuation_unlink_failed(), { tone: "danger" });
    } finally {
      unlinking = false;
    }
  }
</script>

{#if visible}
  <section class="continuation-tree" aria-label={m.continuation_tree_title()}>
    <header class="tree-header">
      <span class="tree-heading">
        <CornerDownRightIcon size="11" strokeWidth="2.2" aria-hidden="true" />
        {m.continuation_tree_title()}
      </span>
      {#if chain?.truncated}
        <span class="tree-truncated">{m.continuation_tree_truncated()}</span>
      {/if}
      {#if sessionContinuations.editable && anchorSession}
        <span class="tree-actions">
          {#if canSetPrevious}
            <IconButton
              size="sm"
              ariaLabel={m.continuation_tree_action_set_previous()}
              ariaHaspopup="dialog"
              onclick={(e) => openPicker(e, "set-previous")}
            >
              <LinkIcon size={12} aria-hidden="true" />
            </IconButton>
          {/if}
          {#if canAddNext}
            <IconButton
              size="sm"
              ariaLabel={m.continuation_tree_action_add_next()}
              ariaHaspopup="dialog"
              onclick={(e) => openPicker(e, "add-next")}
            >
              <PlusIcon size={12} aria-hidden="true" />
            </IconButton>
          {/if}
          {#if hasPrevious}
            <IconButton
              size="sm"
              ariaLabel={m.continuation_tree_action_unlink()}
              disabled={unlinking}
              onclick={() => void unlinkCurrent()}
            >
              <XIcon size={12} aria-hidden="true" />
            </IconButton>
          {/if}
        </span>
      {/if}
    </header>

    <div class="tree-list">
      {#each rows as node (node.id)}
        {@const relTime = formatRelativeTime(node.ended_at ?? node.started_at, ui.alwaysShowYear)}
        <a
          class="tree-node"
          class:active={node.is_active}
          href={router.buildSessionHref(node.id)}
          aria-current={node.is_active ? "page" : undefined}
          title={nodeTitle(node)}
          style={`--tree-depth: ${Math.min(node.depth, 4)};`}
          onclick={(event) => navigate(event, node.id)}
        >
          <span class="tree-guide" aria-hidden="true"></span>
          <span class="tree-marker" aria-hidden="true"></span>
          <span class="tree-body">
            <span class="tree-row-main">
              <span class="tree-title">{nodeTitle(node)}</span>
              <span class="tree-rel">
                {node.depth === 0
                  ? m.continuation_tree_role_origin()
                  : m.continuation_tree_role_continuation()}
              </span>
            </span>
            <span class="tree-meta">
              <span style:color={agentColor(node.agent)}>
                {agentLabel(node.agent, node.agent_label)}
              </span>
              <span>{messageCountLabel(node.message_count)}</span>
              {#if relTime}
                <span>{relTime}</span>
              {/if}
              {#if node.deleted_at}
                <span class="tree-trashed">{m.continuation_banner_trashed()}</span>
              {/if}
            </span>
          </span>
        </a>
      {/each}
    </div>
  </section>
{/if}

{#if picker && anchorSession}
  <SessionContinuationPicker
    x={picker.x}
    y={picker.y}
    session={anchorSession}
    mode={picker.mode}
    onclose={() => (picker = null)}
  />
{/if}

<style>
  .continuation-tree {
    flex-shrink: 0;
    display: flex;
    flex-direction: column;
    max-height: 260px;
    border-bottom: 1px solid var(--border-default);
    background: var(--bg-surface);
  }

  .tree-header {
    flex-shrink: 0;
    min-height: 34px;
    padding: 9px 14px 7px;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    color: var(--text-muted);
    font-size: 9px;
    font-weight: 600;
    letter-spacing: 0.6px;
    text-transform: uppercase;
  }

  .tree-heading {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    margin-right: auto;
    color: var(--accent-teal-ink, var(--accent-teal));
  }

  .tree-actions {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    flex-shrink: 0;
    letter-spacing: 0;
    text-transform: none;
  }

  .tree-truncated {
    color: var(--warning-fg, var(--text-muted));
    font-family: var(--font-mono);
    font-size: 9px;
    font-weight: 500;
    letter-spacing: 0;
    text-transform: none;
    white-space: nowrap;
  }

  .tree-list {
    position: relative;
    min-height: 0;
    overflow-y: auto;
    padding: 0 8px 10px;
    display: grid;
    gap: 2px;
  }

  .tree-node {
    --depth-offset: calc(var(--tree-depth) * 14px);
    position: relative;
    min-height: 40px;
    padding: 6px 8px 6px calc(14px + var(--depth-offset));
    display: grid;
    grid-template-columns: 14px minmax(0, 1fr);
    gap: var(--space-3);
    align-items: start;
    border-radius: var(--radius-sm);
    color: inherit;
    text-decoration: none;
    outline: none;
  }

  .tree-node:hover {
    background: var(--bg-surface-hover);
  }

  .tree-node:focus-visible {
    box-shadow: 0 0 0 2px var(--accent-teal);
  }

  .tree-node.active {
    background: var(--selection-bg);
  }

  .tree-guide {
    position: absolute;
    left: calc(15px + var(--depth-offset));
    top: 0;
    bottom: 0;
    width: 1px;
    background: var(--border-muted);
  }

  .tree-marker {
    position: relative;
    z-index: 1;
    width: 8px;
    height: 8px;
    margin-top: 5px;
    border-radius: 2px;
    border: 1px solid var(--accent-teal);
    background: var(--bg-surface);
  }

  .tree-node.active .tree-marker {
    border-color: var(--accent-teal);
    background: var(--accent-teal);
  }

  .tree-body {
    min-width: 0;
    display: grid;
    gap: 2px;
  }

  .tree-row-main {
    display: flex;
    align-items: center;
    min-width: 0;
    gap: 6px;
  }

  .tree-title {
    min-width: 0;
    overflow: hidden;
    color: var(--text-primary);
    font-size: 11px;
    font-weight: 620;
    line-height: 1.25;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .tree-rel {
    flex-shrink: 0;
    padding: 1px 5px;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-xs, 4px);
    color: var(--text-muted);
    font-family: var(--font-mono);
    font-size: 8px;
    line-height: 1.35;
    text-transform: uppercase;
  }

  .tree-node.active .tree-rel {
    border-color: var(--accent-teal);
    color: var(--accent-teal-ink, var(--accent-teal));
  }

  .tree-meta {
    display: flex;
    min-width: 0;
    gap: var(--space-3);
    color: var(--text-muted);
    font-family: var(--font-mono);
    font-size: 9px;
    line-height: 1.25;
  }

  .tree-meta span {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .tree-trashed {
    color: var(--text-muted);
    font-style: italic;
  }
</style>

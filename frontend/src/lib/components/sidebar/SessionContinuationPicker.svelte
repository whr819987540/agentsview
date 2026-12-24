<script lang="ts">
  import { onMount, untrack } from "svelte";
  import {
    IconButton,
    SearchInput,
    SegmentedControl,
    showFlash,
    type SegmentedControlOption,
  } from "@kenn-io/kit-ui";
  import { SessionsService } from "../../api/generated/index.js";
  import type { Session } from "../../api/types.js";
  import { m } from "../../i18n/index.js";
  import { CheckIcon, CornerDownRightIcon, XIcon } from "../../icons.js";
  import { sessions } from "../../stores/sessions.svelte.js";
  import type { SessionGroupInput } from "../../stores/sessionGroups.js";
  import { sessionContinuations } from "../../stores/sessionContinuations.svelte.js";
  import { ui } from "../../stores/ui.svelte.js";
  import { agentColor, agentLabel } from "../../utils/agents.js";
  import { formatRelativeTime } from "../../utils/format.js";
  import { LatestRead } from "../../utils/latest-read.js";
  import { previewMessage } from "../../utils/messages.js";
  import { isComposingKey } from "../../search/find-input.js";
  import {
    filterContinuationCandidates,
    type ContinuationPickerMode,
    type ContinuationPickerScope,
  } from "./session-continuation-picker.js";

  interface Props {
    /** Viewport position of the popover's top-left corner. */
    x: number;
    y: number;
    session: SessionGroupInput;
    mode: ContinuationPickerMode;
    onclose: () => void;
    onlinked?: (parentId: string, childId: string) => void;
  }

  let { x, y, session, mode, onclose, onlinked }: Props = $props();

  const PAGE_SIZE = 500;
  /** Keep reading pages until the list offers this many sessions. */
  const WANTED_CANDIDATES = 50;

  let query = $state("");
  let scope = $state<ContinuationPickerScope>("project");
  let saving = $state(false);
  let error = $state("");
  let card: HTMLDivElement | undefined = $state(undefined);

  const scopeOptions = $derived<SegmentedControlOption[]>([
    { value: "project", label: m.continuation_picker_scope_project() },
    { value: "all", label: m.continuation_picker_scope_all() },
  ]);

  const heading = $derived(
    mode === "set-previous"
      ? m.continuation_picker_set_previous_heading()
      : m.continuation_picker_add_next_heading(),
  );

  function titleOf(s: SessionGroupInput): string {
    const view = sessions.view(s);
    const name = (view.display_name ?? "").trim();
    if (name) return name;
    const preview = previewMessage(view.first_message ?? "").text;
    if (preview) return preview;
    return s.id || m.continuation_picker_untitled();
  }

  // The sidebar holds only the sessions its filters and loaded pages allow, so
  // the picker reads its own scope from the server. Sidebar rows show at once.
  let fetched: Session[] = $state.raw([]);
  /** Cursor of the next page: "" before the first, null after the last. */
  let nextCursor: string | null = $state("");
  let loading = $state(false);
  let loadFailed = $state(false);
  const pageRead = new LatestRead();

  const selectable = $derived.by(() => {
    const byId = new Map<string, Session>(sessions.sessions.map((s) => [s.id, s]));
    for (const s of fetched) byId.set(s.id, s);
    return [...byId.values()];
  });

  async function loadPage() {
    const signal = pageRead.begin();
    const filters = sessions.filters;
    loading = true;
    try {
      const page = await SessionsService.getApiV1Sessions(
        {
          project: scope === "project" ? session.project || undefined : undefined,
          include_children: true,
          include_one_shot: filters.includeOneShot,
          include_automated:
            filters.includeAutomated || filters.automatedFilterSet
              ? filters.includeAutomated
              : undefined,
          limit: PAGE_SIZE,
          cursor: nextCursor || undefined,
        },
        { signal },
      );
      if (!pageRead.finish(signal)) return;
      fetched = [...fetched, ...(page.sessions as Session[])];
      nextCursor = page.next_cursor || null;
    } catch {
      if (!pageRead.finish(signal)) return;
      loadFailed = true;
      nextCursor = null;
    }
    loading = false;
  }

  function selectScope(next: ContinuationPickerScope) {
    if (next === scope) return;
    pageRead.cancel();
    scope = next;
    fetched = [];
    nextCursor = "";
    loading = false;
    loadFailed = false;
  }

  $effect(() => {
    if (loading || nextCursor === null) return;
    if (nextCursor !== "" && candidates.length >= WANTED_CANDIDATES) return;
    untrack(() => void loadPage());
  });

  const candidates = $derived.by(() =>
    filterContinuationCandidates({
      anchor: session,
      mode,
      sessions: selectable,
      previousBySession: sessionContinuations.previousBySession,
      scope,
      query,
      titleOf,
    }),
  );

  // Hydrate index-only top candidates so their first-message titles appear.
  $effect(() => {
    const version = sessions.sidebarIndexVersion;
    const ids: string[] = [];
    for (const item of candidates.slice(0, 30)) {
      const s = item.session;
      if (s.is_index_only && !s.display_name && !sessions.details.has(s.id)) {
        ids.push(s.id);
      }
    }
    if (ids.length > 0) {
      void sessions.hydrateVisibleSessions(ids, version);
    }
  });

  function mountOverlay(node: HTMLElement) {
    document.body.appendChild(node);
    return {
      destroy() {
        node.remove();
      },
    };
  }

  onMount(() => {
    function onPointerDown(e: PointerEvent) {
      if (card && e.target instanceof Node && !card.contains(e.target)) {
        onclose();
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      // An Escape that cancels a composition in the search field is not ours.
      if (e.key === "Escape" && !isComposingKey(e)) {
        // Claim Escape so the global shortcut does not deselect the session.
        e.preventDefault();
        onclose();
      }
    }
    document.addEventListener("pointerdown", onPointerDown, true);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      pageRead.cancel();
      document.removeEventListener("pointerdown", onPointerDown, true);
      document.removeEventListener("keydown", onKeyDown);
    };
  });

  async function selectCandidate(target: SessionGroupInput, isCurrent: boolean) {
    if (saving) return;
    if (mode === "set-previous" && isCurrent) {
      onclose();
      return;
    }
    saving = true;
    error = "";
    const parentId = mode === "set-previous" ? target.id : session.id;
    const childId = mode === "set-previous" ? session.id : target.id;
    try {
      await sessionContinuations.setPrevious(childId, parentId);
      onlinked?.(parentId, childId);
      onclose();
      showFlash(m.continuation_linked_flash(), { tone: "success" });
    } catch {
      error = m.continuation_link_failed();
      showFlash(m.continuation_link_failed(), { tone: "danger" });
    } finally {
      saving = false;
    }
  }
</script>

<div
  bind:this={card}
  class="continuation-picker kit-popover-card"
  use:mountOverlay
  role="dialog"
  aria-label={heading}
  style="left: {Math.max(8, Math.min(x, window.innerWidth - 332))}px; top: {Math.max(8, Math.min(y, window.innerHeight - 388))}px;"
>
  <div class="picker-header">
    <strong>{heading}</strong>
    <IconButton size="sm" ariaLabel={m.continuation_picker_close()} onclick={onclose}>
      <XIcon size="13" aria-hidden="true" />
    </IconButton>
  </div>

  <div class="picker-anchor" title={titleOf(session)}>
    <CornerDownRightIcon size="11" strokeWidth="2.2" aria-hidden="true" />
    <span>{titleOf(session)}</span>
  </div>

  <div class="picker-controls">
    <SearchInput
      bind:value={query}
      size="sm"
      block
      placeholder={m.continuation_picker_search_placeholder()}
      ariaLabel={m.continuation_picker_search_placeholder()}
      clearLabel={m.settings_search_clear()}
      oninput={() => (error = "")}
    />
    <div class="picker-scope">
      <SegmentedControl
        options={scopeOptions}
        value={scope}
        ariaLabel={m.continuation_picker_scope_label()}
        onchange={(next) => selectScope(next as ContinuationPickerScope)}
      />
    </div>
  </div>

  {#if error}
    <p class="picker-error" role="alert">{error}</p>
  {:else if loadFailed}
    <p class="picker-error" role="alert">{m.shared_failed_to_load()}</p>
  {/if}

  <div class="picker-list" role="list">
    {#if candidates.length === 0}
      {#if loading}
        <p class="picker-empty" role="status">{m.subagent_inline_loading()}</p>
      {:else if !loadFailed}
        <p class="picker-empty">{m.continuation_picker_empty()}</p>
      {/if}
    {:else}
      {#each candidates as item (item.session.id)}
        {@const cand = item.session}
        {@const relTime = formatRelativeTime(cand.ended_at ?? cand.started_at, ui.alwaysShowYear)}
        <button
          type="button"
          class="picker-option"
          class:current={item.isCurrent}
          aria-current={item.isCurrent ? "true" : undefined}
          disabled={saving}
          onclick={() => void selectCandidate(cand, item.isCurrent)}
        >
          <div class="picker-option-main">
            <span class="picker-option-title" title={item.title}>{item.title}</span>
            {#if item.isCurrent}
              <CheckIcon class="picker-check" size="12" strokeWidth="2.2" aria-hidden="true" />
            {/if}
          </div>
          <div class="picker-option-meta">
            <span class="picker-agent" style:color={agentColor(cand.agent)}>
              {agentLabel(cand.agent, cand.agent_label)}
            </span>
            {#if scope === "all" || cand.project !== session.project}
              <span class="picker-project" title={cand.project}>{cand.project}</span>
            {/if}
            {#if relTime}
              <span class="picker-time">{relTime}</span>
            {/if}
          </div>
        </button>
      {/each}
    {/if}
  </div>
</div>

<style>
  .continuation-picker {
    position: fixed;
    z-index: var(--z-popover);
    display: flex;
    width: 320px;
    max-height: 380px;
    flex-direction: column;
    gap: 8px;
    padding: 10px;
  }

  .picker-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }

  .picker-header strong {
    color: var(--text-primary);
    font-size: 12px;
  }

  .picker-anchor {
    display: flex;
    align-items: center;
    gap: var(--space-2);
    color: var(--accent-teal-ink, var(--accent-teal));
    font-size: 11px;
    min-width: 0;
  }

  .picker-anchor span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .picker-controls {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .picker-scope {
    display: flex;
    --kit-control-height: 22px;
    --kit-control-font-size: 11px;
  }

  .picker-list {
    display: flex;
    min-height: 0;
    max-height: 230px;
    flex-direction: column;
    overflow-y: auto;
    margin: 0 -4px;
    gap: 2px;
  }

  .picker-empty {
    margin: 12px 6px;
    color: var(--text-muted);
    font-size: 11px;
    text-align: center;
  }

  .picker-option {
    display: flex;
    flex-direction: column;
    gap: 2px;
    width: 100%;
    padding: 6px 8px;
    border-radius: var(--radius-sm);
    color: var(--text-primary);
    text-align: left;
    cursor: pointer;
  }

  .picker-option:hover:not(:disabled) {
    background: var(--bg-surface-hover);
  }

  .picker-option:disabled {
    cursor: default;
    opacity: var(--opacity-disabled);
  }

  .picker-option.current {
    background: color-mix(in srgb, var(--accent-teal) 10%, transparent);
  }

  .picker-option-main {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    min-width: 0;
  }

  .picker-option-title {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    font-size: 12px;
    font-weight: 500;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  :global(.picker-check) {
    flex-shrink: 0;
    color: var(--accent-teal-ink, var(--accent-teal));
  }

  .picker-option-meta {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    font-size: 10px;
    color: var(--text-muted);
  }

  .picker-agent {
    flex-shrink: 0;
    font-size: 9px;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.02em;
  }

  .picker-project {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .picker-time {
    margin-left: auto;
    flex-shrink: 0;
    font-family: var(--font-mono);
  }

  .picker-error {
    margin: 0;
    color: var(--accent-red);
    font-size: 10px;
  }
</style>

<script lang="ts">
  import { Notice, SearchInput } from "@kenn-io/kit-ui";
  import { PencilIcon } from "../../icons.js";
  import { m } from "../../i18n/index.js";
  import {
    RecentFileActivityService,
    SessionsService,
    type DbFileActivity,
    type DbFileToolCall,
  } from "../../api/generated/index";
  import { isAbortError } from "../../api/runtime.js";
  import { ui } from "../../stores/ui.svelte.js";
  import { router } from "../../stores/router.svelte.js";
  import { sessions } from "../../stores/sessions.svelte.js";
  import { formatRelativeTime } from "../../utils/format.js";
  import { findToolCallByIndex } from "../../utils/tool-call-index.js";
  import { toolCallFingerprint } from "../../utils/tool-call-fingerprint.js";
  import { isAbsolutePath } from "../../utils/tool-params.js";
  import ProjectTypeahead from "../layout/ProjectTypeahead.svelte";
  import LoadError from "../shared/LoadError.svelte";
  import { failureMessage } from "../../utils/failure.js";
  import { LatestRead } from "../../utils/latest-read.js";

  const PAGE = 50;
  let files = $state<DbFileActivity[]>([]);
  let hasMore = $state(false);
  let loadError: string | null = $state(null);
  let loading = $state(true);
  let expanded = $state<Set<string>>(new Set());
  let lastProject = $state<string | null>(null);
  let search = $state("");
  // Monotonic request id: only the latest in-flight load() applies its
  // response. Plain (non-reactive) — it gates control flow, not rendering.
  let requestSeq = 0;
  // Debounce timer for the file-path search box; plain, gates control flow.
  let searchTimer: ReturnType<typeof setTimeout> | undefined;
  const pageRead = new LatestRead();
  // The edit whose call no longer matches the saved list, and the check that
  // reads the transcript's current call before jumping.
  const jumpRead = new LatestRead();
  let changed = $state.raw<DbFileToolCall | null>(null);

  function key(f: DbFileActivity) {
    return JSON.stringify([f.project, f.file_path]);
  }

  function shortPath(p: string) {
    const sep = isAbsolutePath(p) && !p.startsWith("/") ? /([\\/])/ : /(\/)/;
    return p.split(sep).slice(-3).join("");
  }

  async function load(reset = false) {
    const seq = ++requestSeq;
    const signal = pageRead.begin();
    if (reset) dropJump();
    const project = sessions.filters.project || undefined;
    const searchTerm = search.trim() || undefined;
    // Derive the page offset from what is already loaded so a failed page
    // never advances past unfetched groups; each page returns exactly PAGE
    // groups while has_more holds.
    const requestOffset = reset ? 0 : files.length;
    loading = true;
    loadError = null;
    if (reset) {
      files = [];
    }
    try {
      const res = (await RecentFileActivityService.getApiV1RecentEdits({
          limit: PAGE,
          offset: requestOffset,
          project,
          search: searchTerm,
        }, { signal }));
      // A newer project change, refresh, or load-more supersedes this one.
      if (seq !== requestSeq || !pageRead.isCurrent(signal)) return;
      files = reset
        ? (res.files ?? [])
        : [...files, ...(res.files ?? [])];
      hasMore = res.has_more ?? false;
    } catch (e) {
      if (isAbortError(e) || !pageRead.isCurrent(signal)) return;
      // Rows from earlier pages stay; the error shows where the next page
      // would have gone, and Retry asks for that page again.
      loadError = failureMessage(e);
    } finally {
      if (pageRead.finish(signal)) loading = false;
    }
  }

  function toggle(f: DbFileActivity) {
    const k = key(f);
    const next = new Set(expanded);
    if (next.has(k)) {
      next.delete(k);
    } else {
      next.add(k);
    }
    expanded = next;
  }

  // Forget a pending check and the notice it may have raised.
  function dropJump() {
    jumpRead.cancel();
    changed = null;
  }

  function open(e: DbFileToolCall) {
    // The transcript rejects the selection if the call changed while it loads.
    ui.scrollToOrdinal(e.ordinal, e.session_id, {
      index: e.call_index,
      toolUseId: e.tool_use_id ?? "",
      fingerprint: e.call_fingerprint,
    });
    router.navigateToSession(e.session_id);
  }

  // The list is a snapshot, so a rescan can move or replace the call. Read
  // the message now at the saved ordinal and open the session only when it
  // still holds the same call.
  async function jump(e: DbFileToolCall) {
    const signal = jumpRead.begin();
    changed = null;
    let holds: boolean;
    try {
      const res = await SessionsService.getApiV1SessionsByIdMessages(
        { id: e.session_id },
        { from: e.ordinal, limit: 1, direction: "asc" },
        { signal },
      );
      if (!jumpRead.isCurrent(signal)) return;
      // The read starts at the ordinal and returns the next message when
      // that one is gone.
      const msg = res.messages[0];
      const held =
        msg?.ordinal === e.ordinal ? findToolCallByIndex(msg.tool_calls, e.call_index) : undefined;
      holds =
        held !== undefined &&
        (held.tool_use_id ?? "") === (e.tool_use_id ?? "") &&
        toolCallFingerprint(held.tool_name, held.input_json ?? "") === e.call_fingerprint;
    } catch (err) {
      if (isAbortError(err) || !jumpRead.isCurrent(signal)) return;
      // No answer; the transcript still rejects a changed call.
      holds = true;
    }
    jumpRead.finish(signal);
    if (holds) open(e);
    else changed = e;
  }

  function loadMore() {
    load(false);
  }

  function refresh() {
    dropJump();
    load(true);
  }

  // Debounce the file-path search box: collapse rapid keystrokes into one
  // reset load so paging restarts from the top of the filtered results.
  function scheduleSearch() {
    clearTimeout(searchTimer);
    dropJump();
    searchTimer = setTimeout(() => load(true), 250);
  }

  // Drop a pending debounced search if the page unmounts mid-typing.
  $effect(() => () => {
    clearTimeout(searchTimer);
    pageRead.cancel();
    jumpRead.cancel();
  });

  // Initial load, and reload when the header's project filter changes.
  // No SSE subscription: feed only reloads on open, explicit refresh,
  // project change, or load-more.
  $effect(() => {
    const proj = sessions.filters.project;
    if (proj !== lastProject) {
      lastProject = proj;
      dropJump();
      load(true);
    }
  });
</script>

<div class="recent-edits-page">
  <div class="re-header">
    <PencilIcon size="18" strokeWidth="2" aria-hidden="true" />
    <h2>{m.recent_edits_title()}</h2>
    <button
      class="re-refresh"
      onclick={refresh}
      disabled={loading}
      title={m.recent_edits_refresh()}
    >
      {m.recent_edits_refresh()}
    </button>
  </div>

  <div class="re-toolbar">
    <ProjectTypeahead
      projects={sessions.projects}
      value={sessions.filters.project}
      onselect={(v) => sessions.setProjectFilter(v)}
    />
    <SearchInput
      class="re-search"
      bind:value={search}
      oninput={scheduleSearch}
      placeholder={m.recent_edits_search_placeholder()}
      ariaLabel={m.recent_edits_search_placeholder()}
      clearLabel={m.recent_edits_clear_search()}
      block
    />
  </div>

  {#if loadError && files.length === 0}
    <LoadError message={loadError} onRetry={refresh} />
  {:else if loading && files.length === 0}
    <div class="re-loading">{m.recent_edits_loading()}</div>
  {:else if files.length === 0}
    <div class="re-empty">{m.recent_edits_empty()}</div>
  {:else}
    <div class="re-list">
      {#each files as f (key(f))}
        <div class="re-file">
          <button class="re-file-row" onclick={() => toggle(f)}>
            <span class="re-project">{f.project}</span>
            <span class="re-path" title={f.file_path}
              >{shortPath(f.file_path)}</span
            >
            <span class="re-count"
              >{m.recent_edits_count({ count: f.call_count })}</span
            >
            {#if f.last_activity_at}
              <span class="re-time"
                >{formatRelativeTime(f.last_activity_at)}</span
              >
            {/if}
          </button>
          {#if expanded.has(key(f))}
            <div class="re-edits">
              {#each f.calls as e}
                <button class="re-edit" onclick={() => jump(e)}>
                  <span class="re-edit-tool">{e.tool_name}</span>
                  <span class="re-edit-session">{e.session_id}</span>
                  {#if e.timestamp}
                    <span class="re-edit-time"
                      >{formatRelativeTime(e.timestamp)}</span
                    >
                  {/if}
                </button>
                {#if changed === e}
                  <div class="re-changed">
                    <Notice
                      tone="warning"
                      toneLabel={m.recent_edits_changed()}
                      actionLabel={m.recent_edits_refresh()}
                      onaction={refresh}
                    />
                  </div>
                {/if}
              {/each}
              {#if f.calls_truncated}
                <div class="re-truncated">
                  {m.recent_edits_truncated({
                    shown: f.calls.length,
                    total: f.call_count,
                  })}
                </div>
              {/if}
            </div>
          {/if}
        </div>
      {/each}
    </div>
    {#if loadError}
      <LoadError class="re-page-error" message={loadError} onRetry={loadMore} />
    {:else if hasMore}
      <button class="re-load-more" onclick={loadMore} disabled={loading}>
        {m.recent_edits_load_more()}
      </button>
    {/if}
  {/if}
</div>

<style>
  .recent-edits-page {
    max-width: 900px;
    margin: 0 auto;
    padding: 40px 24px;
  }

  .re-header {
    display: flex;
    align-items: center;
    gap: var(--space-4);
    margin-bottom: 24px;
    color: var(--text-muted);
  }

  .re-header h2 {
    font-size: 20px;
    font-weight: 600;
    color: var(--text-primary);
    margin: 0;
    flex: 1;
  }

  .re-refresh {
    font-size: 11px;
    font-weight: 500;
    color: var(--text-muted);
    background: none;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-sm);
    padding: 4px 12px;
    cursor: pointer;
    transition: background 0.12s, color 0.12s;
  }

  .re-refresh:hover:not(:disabled) {
    background: var(--bg-surface-hover);
    color: var(--text-primary);
  }

  .re-refresh:disabled {
    opacity: var(--opacity-disabled);
    cursor: default;
  }

  .re-toolbar {
    display: flex;
    align-items: center;
    gap: var(--space-5);
    margin-bottom: 20px;
  }

  .re-toolbar :global(.re-search) {
    flex: 1;
    min-width: 0;
  }

  .re-loading {
    text-align: center;
    color: var(--text-muted);
    padding: 40px 0;
    font-size: 13px;
  }

  .re-empty {
    text-align: center;
    color: var(--text-muted);
    padding: 60px 20px;
    font-size: 14px;
  }

  .re-list {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .re-file {
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-md);
    overflow: hidden;
    transition: border-color 0.15s;
  }

  .re-file:hover {
    border-color: var(--border-default);
  }

  .re-file-row {
    display: flex;
    align-items: center;
    gap: var(--space-4);
    width: 100%;
    padding: 10px 14px;
    text-align: left;
    background: var(--bg-surface);
    border: none;
    cursor: pointer;
    transition: background 0.12s;
  }

  .re-file-row:hover {
    background: var(--bg-surface-hover);
  }

  .re-project {
    font-size: 10px;
    font-weight: 600;
    text-transform: uppercase;
    color: var(--accent-blue);
    letter-spacing: 0.03em;
    flex-shrink: 0;
  }

  .re-path {
    flex: 1;
    font-size: 13px;
    font-weight: 500;
    color: var(--text-primary);
    font-family: var(--font-mono);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .re-count {
    font-size: 11px;
    color: var(--text-muted);
    flex-shrink: 0;
    background: var(--bg-inset);
    padding: 2px 8px;
    border-radius: 10px;
  }

  .re-time {
    font-size: 11px;
    color: var(--text-muted);
    flex-shrink: 0;
    white-space: nowrap;
  }

  .re-edits {
    border-top: 1px solid var(--border-muted);
    background: var(--bg-inset);
    display: flex;
    flex-direction: column;
  }

  .re-edit {
    display: flex;
    align-items: center;
    gap: var(--space-4);
    width: 100%;
    padding: 8px 14px 8px 24px;
    text-align: left;
    background: none;
    border: none;
    border-top: 1px solid var(--border-muted);
    cursor: pointer;
    transition: background 0.12s;
  }

  .re-edit:first-child {
    border-top: none;
  }

  .re-edit:hover {
    background: var(--bg-surface-hover);
  }

  .re-edit-tool {
    font-size: 10px;
    font-weight: 600;
    color: var(--accent-amber);
    text-transform: uppercase;
    letter-spacing: 0.03em;
    flex-shrink: 0;
  }

  .re-edit-session {
    flex: 1;
    font-size: 11px;
    color: var(--text-secondary);
    font-family: var(--font-mono);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .re-edit-time {
    font-size: 11px;
    color: var(--text-muted);
    flex-shrink: 0;
    white-space: nowrap;
  }

  /* Same inset as the edit buttons, so the notice lines up under its edit. */
  .re-changed {
    padding: 8px 14px 8px 24px;
  }

  .re-truncated {
    padding: 6px 14px 6px 24px;
    font-size: 10px;
    font-style: italic;
    color: var(--text-muted);
    border-top: 1px solid var(--border-muted);
  }

  .recent-edits-page :global(.re-page-error) {
    margin-top: 20px;
  }

  .re-load-more {
    display: block;
    margin: 20px auto 0;
    padding: 8px 24px;
    font-size: 12px;
    font-weight: 500;
    color: var(--accent-blue);
    background: none;
    border: 1px solid var(--accent-blue);
    border-radius: var(--radius-sm);
    cursor: pointer;
    transition: background 0.12s;
  }

  .re-load-more:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent-blue) 8%, transparent);
  }

  .re-load-more:disabled {
    opacity: var(--opacity-disabled);
    cursor: default;
  }
</style>

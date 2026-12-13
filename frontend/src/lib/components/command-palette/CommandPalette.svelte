<script lang="ts">
  import { m } from "../../i18n/index.js";
  import {
    Button,
    IconButton,
    KbdBadge,
    overlayScrollbars,
    SegmentedControl,
    Toggle,
    trapFocus,
    type SegmentedControlOption,
  } from "@kenn-io/kit-ui";
  import { EraserIcon, SearchIcon } from "../../icons.js";
  import { tick, onDestroy, untrack } from "svelte";
  import { ui } from "../../stores/ui.svelte.js";
  import { sessions } from "../../stores/sessions.svelte.js";
  import { searchStore } from "../../stores/search.svelte.js";
  import { router } from "../../stores/router.svelte.js";
  import {
    formatRelativeTime,
    truncate,
    sanitizeSnippet, highlightTerms,
  } from "../../utils/format.js";
  import { agentInk, agentLabel } from "../../utils/agents.js";
  import { copyToClipboard } from "../../utils/clipboard.js";
  import { stripIdPrefix } from "../../utils/resume.js";
  import { normalizeMessagePreview } from "../../utils/messages.js";
  import { EmbeddingsService, type VectorBuildStatus } from "../../api/generated/index.js";
  import SearchByMeaningControl from "../shared/SearchByMeaningControl.svelte";
  import SemanticSetupHelp from "./SemanticSetupHelp.svelte";
  import ProjectTypeahead from "../layout/ProjectTypeahead.svelte";
  import RangePicker from "../shared/RangePicker.svelte";
  import type { Session } from "../../api/types.js";
  import type { DbSession } from "../../api/generated/index.js";
  import type {
    PaletteSearchResult,
    RetainedSearch,
    SearchMode,
  } from "../../stores/search.svelte.js";

  let paletteEl = $state<HTMLDivElement>();
  let hintStatus = $state<VectorBuildStatus | null>(null);
  $effect(() => {
    if (searchStore.mode !== "fulltext") return;
    hintStatus = null;
    const controller = new AbortController();
    void EmbeddingsService.getApiV1EmbeddingsStatus({}, { signal: controller.signal })
      .then((status) => {
        if (!controller.signal.aborted) hintStatus = status;
      })
      .catch(() => {});
    return () => controller.abort();
  });
  let inputRef: HTMLInputElement | undefined = $state(undefined);
  // Title and snippet widths (percent) of the placeholder rows shown while
  // a search runs; varied so they read as text, not as a striped block.
  const SKELETON_ROWS = [
    { title: 62, snippet: 88 },
    { title: 48, snippet: 80 },
    { title: 70, snippet: 92 },
    { title: 54, snippet: 76 },
    { title: 66, snippet: 84 },
  ];
  // An open after a picked result reopens that search, with the picked
  // result selected. Any other open searches across all projects by default.
  const restored = searchStore.restore();
  let project = $state(restored?.project ?? "");
  let selectedIndex: number = $state(restored?.selectedIndex ?? 0);
  // 0: the result itself; 1: its copy-session-ID cell.
  let selectedColumn = $state<0 | 1>(0);
  const uid = $props.id();
  const gridId = `${uid}-results`;
  let inputValue: string = $state(restored?.query ?? "");
  // Set when the palette closes on a picked result.
  let retainOnClose: RetainedSearch | null = null;
  let searchModeOptions = $derived<SegmentedControlOption[]>([
    { value: "fulltext", label: m.command_palette_mode_fulltext() },
    { value: "semantic", label: m.command_palette_mode_semantic() },
    { value: "hybrid", label: m.command_palette_mode_hybrid() },
  ]);

  // Closing on a picked result keeps the search for the next open. Every
  // other close path (Escape key, overlay click, command-palette toggle, or any
  // other mechanism) clears state and resets sort, range, and the subagent
  // toggle on unmount, so stale results and in-flight requests are cancelled
  // even when the caller bypasses close().
  onDestroy(() => {
    searchStore.endSession();
    if (retainOnClose) {
      searchStore.retain(retainOnClose);
      return;
    }
    searchStore.clear();
    searchStore.resetSort();
    searchStore.resetRange();
    searchStore.resetIncludeSubagents();
    searchStore.resetIncludeTrashed();
  });

  // Most Chinese, Japanese, and Korean words are one or two characters long,
  // so the three-character minimum that suits Latin text would keep common
  // CJK queries such as "消融" from ever reaching the server.
  const CJK_TEXT = /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u;

  function isServerSearchQuery(query: string): boolean {
    if (CJK_TEXT.test(query)) return Array.from(query).length >= 2;
    return query.length >= 3;
  }

  // Filtered recent sessions (client-side filter)
  let recentSessions = $derived.by(() => {
    if (inputValue.length > 0 && !isServerSearchQuery(inputValue)) {
      const q = inputValue.toLowerCase();
      return sessions.sessions
        .filter(
          (s) =>
            s.project.toLowerCase().includes(q) ||
            (s.display_name?.toLowerCase().includes(q) ?? false) ||
            (sessions.view(s).first_message?.toLowerCase().includes(q) ?? false),
        )
        .slice(0, 10);
    }
    if (!inputValue) {
      return sessions.sessions.slice(0, 10);
    }
    return [];
  });

  // Combined results: server search results once the query is long enough,
  // else recent sessions
  let showSearchResults = $derived(isServerSearchQuery(inputValue));

  // Sessions whose ID contains the query come first. A text result for the
  // same session is dropped so it does not appear twice. The ID lookup
  // answers on its own, so its rows stay listed while the text search runs.
  // Key handling reads these fresh through the functions, like
  // areResultsListed().
  function currentIdMatches(): DbSession[] {
    return showSearchResults ? searchStore.idMatches : [];
  }
  function currentTextResults(): PaletteSearchResult[] {
    const ids = new Set(currentIdMatches().map((session) => session.id));
    return searchStore.results.filter((result) => !ids.has(result.session_id));
  }
  // While a search runs or after it fails, the store's previous text results
  // are not shown, so they are not rows either.
  function currentListedTextResults(): PaletteSearchResult[] {
    return searchStore.isSearching || searchStore.error ? [] : currentTextResults();
  }
  function itemCount(): number {
    return showSearchResults
      ? currentIdMatches().length + currentListedTextResults().length
      : recentSessions.length;
  }
  let idMatches = $derived(currentIdMatches());
  let textResults = $derived(currentTextResults());
  let listedTextResults = $derived(currentListedTextResults());

  let totalItems = $derived(itemCount());

  // Whether the results grid is on screen; the input names it only then.
  // Key handling reads it fresh through areResultsListed().
  function areResultsListed(): boolean {
    return showSearchResults
      ? currentIdMatches().length > 0 || currentListedTextResults().length > 0
      : recentSessions.length > 0;
  }
  let resultsListed = $derived(areResultsListed());

  // Only search results have a copy cell.
  let activeColumn = $derived<0 | 1>(
    selectedColumn === 1 &&
      showSearchResults &&
      resultsListed &&
      selectedIndex >= 0 &&
      selectedIndex < totalItems
      ? 1
      : 0,
  );

  // A shorter result list can leave the selection past its end; keep it on
  // a row that exists so the input's active cell and Enter still work.
  $effect.pre(() => {
    const last = Math.max(totalItems - 1, 0);
    if (selectedIndex > last) selectedIndex = last;
  });

  function cellId(row: number, column: 0 | 1): string {
    return `${uid}-cell-${row}-${column}`;
  }

  function handleInput(e: Event) {
    const target = e.target as HTMLInputElement;
    inputValue = target.value;
    selectedIndex = 0;
    selectedColumn = 0;

    if (isServerSearchQuery(inputValue)) {
      searchStore.search(inputValue, project);
    } else {
      searchStore.clear();
    }
  }

  // Starts over, as a fresh open would: no query, all projects, the
  // default sort and date range, subagents left out, and trash included.
  function clearSearch() {
    inputValue = "";
    project = "";
    selectedIndex = 0;
    selectedColumn = 0;
    searchStore.clear();
    searchStore.resetSort();
    searchStore.resetRange();
    searchStore.resetIncludeSubagents();
    searchStore.resetIncludeTrashed();
    inputRef?.focus();
  }

  // Result rows form a grid the input controls (the ARIA combobox pattern):
  // focus stays in the input, and arrows move the active cell. Column 0
  // opens the result; column 1, on search results, copies its session ID.
  function handleKeydown(e: KeyboardEvent) {
    // While a search runs, the store still holds the previous results, which
    // are not shown; arrows and Enter must not act on those hidden rows.
    const listed = areResultsListed();
    if ((e.key === "ArrowDown" || e.key === "ArrowUp" || e.key === "Enter") && !listed) {
      e.preventDefault();
    } else if (e.key === "ArrowDown") {
      e.preventDefault();
      selectedIndex = Math.max(0, Math.min(selectedIndex + 1, itemCount() - 1));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      selectedIndex = Math.max(selectedIndex - 1, 0);
    } else if (e.key === "ArrowRight" && activeColumn === 0 && showSearchResults && listed) {
      // Only past the end of the text, so the caret still moves within it.
      const input = e.currentTarget as HTMLInputElement;
      const end = input.value.length;
      if (input.selectionStart === end && input.selectionEnd === end) {
        e.preventDefault();
        selectedColumn = 1;
      }
    } else if (e.key === "ArrowLeft" && activeColumn === 1) {
      e.preventDefault();
      selectedColumn = 0;
    } else if (e.key === "Enter") {
      e.preventDefault();
      if (activeColumn === 1) {
        const id = rowSessionId(selectedIndex);
        if (id) copySessionId(id);
      } else {
        selectCurrent();
      }
    }
  }

  // The session behind a search row: an ID match, then a text result.
  function rowSessionId(index: number): string | undefined {
    const matches = currentIdMatches();
    return matches[index]?.id ?? currentListedTextResults()[index - matches.length]?.session_id;
  }

  function copySessionId(id: string) {
    copyToClipboard(id);
  }

  // The range picker claims Escape at document level. Handle the outer
  // palette at window level so one keypress dismisses only the top layer.
  function handleEscape(e: KeyboardEvent) {
    if (e.key === "Escape" && !e.defaultPrevented) {
      e.preventDefault();
      e.stopPropagation();
      close();
    }
  }

  function selectCurrent() {
    if (showSearchResults) {
      const matches = currentIdMatches();
      const idMatch = matches[selectedIndex];
      if (idMatch) {
        selectIdMatch(idMatch);
        return;
      }
      const result = currentListedTextResults()[selectedIndex - matches.length];
      if (result) {
        selectSearchResult(result);
      }
    } else {
      const session = recentSessions[selectedIndex];
      if (session) {
        selectSession(session);
      }
    }
  }

  // Route-first: commit the URL and let App's deep-link effect own
  // selection and hydration, exactly as a direct deep link does.
  // Selecting through the sessions store before the route commits
  // starts hydration under the old route, where it can be cancelled
  // or lost (#1190).
  function selectSession(s: Session) {
    retainSelection(recentSessions.indexOf(s));
    router.navigateToSession(s.id);
    close();
  }

  function selectIdMatch(s: DbSession) {
    retainSelection(currentIdMatches().indexOf(s));
    router.navigateToSession(s.id);
    // Like a name-only match, an ID match opens the session without a
    // message target, so clear any stale highlighted ordinal.
    ui.clearScrollState();
    close();
  }

  function selectSearchResult(r: PaletteSearchResult) {
    retainSelection(currentIdMatches().length + currentTextResults().indexOf(r));
    router.navigateToSession(r.session_id);
    if (r.ordinal !== -1) {
      ui.scrollToOrdinal(r.ordinal, r.session_id);
    } else {
      // Name-only match: clear any stale selection/scroll state so the
      // previously highlighted ordinal is not left active.
      ui.clearScrollState();
    }
    close();
  }

  function retainSelection(index: number) {
    retainOnClose = { query: inputValue, project, selectedIndex: Math.max(index, 0) };
  }

  function close() {
    inputValue = "";
    ui.activeModal = null;
  }

  // A click event targets the common ancestor of its mousedown and mouseup, so a
  // drag crossing the palette edge (selecting the query text, say) targets the
  // overlay. Dismiss only when press and release both land on the overlay.
  let pressedOverlay = false;

  function isOverlay(e: MouseEvent) {
    return (e.target as HTMLElement).classList.contains("palette-overlay");
  }

  function handleOverlayMousedown(e: MouseEvent) {
    pressedOverlay = isOverlay(e);
  }

  function handleOverlayMouseup(e: MouseEvent) {
    const pressed = pressedOverlay;
    pressedOverlay = false;
    if (pressed && isOverlay(e)) {
      close();
    }
  }

  $effect(() => {
    if (inputRef) {
      inputRef.focus();
      if (untrack(() => inputValue)) {
        inputRef.select();
      }
    }
  });

  $effect(() => {
    const _idx = selectedIndex;
    tick().then(() => {
      const el = document.querySelector(
        ".palette-results .palette-item.selected",
      );
      if (el) el.scrollIntoView({ block: "nearest" });
    });
  });
</script>

<svelte:window onkeydown={handleEscape} />

<!-- The backdrop: a press that starts and ends on it closes the palette;
     keyboard users close it with Escape (handled on the window). -->
<div
  class="palette-overlay"
  role="presentation"
  onmousedown={handleOverlayMousedown}
  onmouseup={handleOverlayMouseup}
>
  <!-- trapFocus keeps Tab inside the modal and restores focus on close. -->
  <div
    class="palette"
    bind:this={paletteEl}
    role="dialog"
    aria-modal="true"
    aria-label={m.command_palette_dialog_label()}
    tabindex="-1"
    {@attach trapFocus}
  >
    <div class="palette-input-wrap">
      <SearchIcon class="search-icon" size="14" strokeWidth="2" aria-hidden="true" />
      <input
        bind:this={inputRef}
        type="text"
        class="palette-input"
        role="combobox" /* kit-ui-check-ignore: the ARIA combobox pattern for a search launcher; kit-ui dropdowns pick a value instead. */
        aria-label={m.command_palette_input_label()}
        aria-autocomplete="list"
        aria-haspopup="grid"
        aria-expanded={resultsListed}
        aria-controls={resultsListed ? gridId : undefined}
        aria-activedescendant={resultsListed && selectedIndex >= 0
          ? cellId(selectedIndex, activeColumn)
          : undefined}
        placeholder={m.command_palette_placeholder()}
        value={inputValue}
        oninput={handleInput}
        onkeydown={handleKeydown}
      />
      {#if inputValue}
        <IconButton
          size="sm"
          ariaLabel={m.command_palette_clear_search()}
          onclick={clearSearch}
        >
          <EraserIcon size="14" aria-hidden="true" />
        </IconButton>
      {/if}
      <KbdBadge keys={["Esc"]} joiner="compact" ariaLabel="Escape" />
    </div>

    <div class="palette-controls">
      <SegmentedControl
        options={searchModeOptions}
        value={searchStore.mode}
        onchange={(value) => {
          searchStore.setMode(value as SearchMode);
          selectedIndex = 0;
          selectedColumn = 0;
        }}
        ariaLabel={m.command_palette_search_mode_label()}
      />
      {#if showSearchResults}
        <ProjectTypeahead
          projects={sessions.projects}
          value={project}
          onselect={(value) => {
            project = value;
            searchStore.search(inputValue, project);
            selectedIndex = 0;
            selectedColumn = 0;
          }}
        />
        <RangePicker
          selection={searchStore.range}
          onSelect={(selection) => {
            searchStore.setRange(selection);
            selectedIndex = 0;
            selectedColumn = 0;
          }}
          align="right"
        />
        <!-- Subagent sessions stay out of results unless this is on. -->
        <Toggle
          class="palette-subagents"
          checked={searchStore.includeSubagents}
          label={m.command_palette_include_subagents()}
          onchange={(checked) => {
            searchStore.setIncludeSubagents(checked);
            selectedIndex = 0;
            selectedColumn = 0;
          }}
        />
        <!-- Trashed sessions stay searchable by default unless turned off. -->
        <Toggle
          class="palette-trashed"
          checked={searchStore.includeTrashed}
          label={m.command_palette_include_trashed()}
          onchange={(checked) => {
            searchStore.setIncludeTrashed(checked);
            selectedIndex = 0;
            selectedColumn = 0;
          }}
        />
      {/if}
      {#if showSearchResults && searchStore.mode === "fulltext"}
        <div class="palette-sort">
          <button
            type="button"
            class="sort-btn"
            class:active={searchStore.sort === "relevance"}
            aria-pressed={searchStore.sort === "relevance"}
            onmousedown={(e: MouseEvent) => e.preventDefault()}
            onclick={() => { searchStore.setSort("relevance"); selectedIndex = 0; selectedColumn = 0; }}
          >{m.command_palette_relevance()}</button>
          <button
            type="button"
            class="sort-btn"
            class:active={searchStore.sort === "recency"}
            aria-pressed={searchStore.sort === "recency"}
            onmousedown={(e: MouseEvent) => e.preventDefault()}
            onclick={() => { searchStore.setSort("recency"); selectedIndex = 0; selectedColumn = 0; }}
          >{m.command_palette_recency()}</button>
        </div>
      {/if}
      {#if searchStore.mode !== "fulltext" && !searchStore.error}
        <a class="palette-server-settings" href="https://agentsview.io/docs/semantic-search/#named-embeddings-servers" target="_blank" rel="noreferrer">{m.command_palette_semantic_setup_local_link()}</a>
      {/if}
    </div>

    <!-- Always mounted and outside the busy results, so screen readers
         announce "Searching..." when the text appears. -->
    <div class="kit-sr-only palette-search-status" role="status">
      {showSearchResults && searchStore.isSearching ? m.command_palette_searching() : ""}
    </div>

    <div
      class="palette-results"
      aria-busy={showSearchResults && searchStore.isSearching}
      {@attach overlayScrollbars({ axis: "y", host: paletteEl })}
    >
      {#if showSearchResults}
        {#snippet copyCell(row: number, sessionId: string, agent: string)}
          {@const shortId = stripIdPrefix(sessionId, agent).slice(0, 8)}
          <button
            type="button"
            role="gridcell"
            id={cellId(row, 1)}
            tabindex="-1"
            class="item-id"
            class:active={row === selectedIndex && activeColumn === 1}
            aria-selected={row === selectedIndex && activeColumn === 1}
            aria-label={m.command_palette_copy_session_id_value({ id: shortId })}
            title={m.command_palette_copy_session_id()}
            onmousedown={(e) => e.preventDefault()}
            onclick={() => copySessionId(sessionId)}
            onmouseenter={() => (selectedIndex = row)}
          >{shortId}</button>
        {/snippet}
        {#snippet idMatchRows()}
          {#each idMatches as session, i (session.id)}
            {@const preview = session.display_name ?? normalizeMessagePreview(session.first_message)}
            {@const timestamp = session.ended_at ?? session.started_at}
            <div class="palette-row" role="row">
              <button
                type="button"
                role="gridcell"
                id={cellId(i, 0)}
                tabindex="-1"
                class="palette-item has-copy"
                class:selected={i === selectedIndex}
                aria-selected={i === selectedIndex && activeColumn === 0}
                onmousedown={(e) => e.preventDefault()}
                onclick={() => selectIdMatch(session)}
                onmouseenter={() => {
                  selectedIndex = i;
                  selectedColumn = 0;
                }}
              >
                <span class="item-body">
                  <span class="item-name">{preview
                    ? truncate(preview, 60)
                    : session.project}</span>
                </span>
                {#if session.deleted_at}
                  <span class="item-trashed">{m.command_palette_trashed_badge()}</span>
                {/if}
                <span class="item-agent" style:--agent-ink={agentInk(session.agent)}>{agentLabel(session.agent, session.agent_label)}</span>
                <span class="item-meta search-meta">
                  <span class="item-project">{truncate(session.project, 20)}</span>
                  {#if timestamp}<span class="item-date">{' · '}{formatRelativeTime(timestamp, ui.alwaysShowYear)}</span>{/if}
                </span>
              </button>
              {@render copyCell(i, session.id, session.agent)}
            </div>
          {/each}
        {/snippet}
        {#snippet textResultRows()}
          {#each listedTextResults as result, i}
            {@const row = idMatches.length + i}
            <div class="palette-row" role="row">
              <button
                type="button"
                role="gridcell"
                id={cellId(row, 0)}
                tabindex="-1"
                class="palette-item has-copy"
                class:selected={row === selectedIndex}
                aria-selected={row === selectedIndex && activeColumn === 0}
                onmousedown={(e) => e.preventDefault()}
                onclick={() => selectSearchResult(result)}
                onmouseenter={() => {
                  selectedIndex = row;
                  selectedColumn = 0;
                }}
              >
                <span class="item-body">
                  {#if result.name}
                    <span class="item-name">{truncate(result.name, 60)}</span>
                  {/if}
                  {#if result.snippet && result.snippet.replace(/<\/?mark>/g, '') !== result.name}
                    <span class="item-snippet">
                      {#if result.snippetFormat !== "plain-text" && /<mark>/i.test(result.snippet)}
                        {@html sanitizeSnippet(result.snippet)}
                      {:else}
                        <!-- Backends without match markers get the query words emphasized here. -->
                        {#each highlightTerms(result.snippet, inputValue) as segment}{#if segment.match}<mark>{segment.text}</mark>{:else}{segment.text}{/if}{/each}
                      {/if}
                    </span>
                  {/if}
                </span>
                {#if result.deleted_at}
                  <span class="item-trashed">{m.command_palette_trashed_badge()}</span>
                {/if}
                <span class="item-agent" style:--agent-ink={agentInk(result.agent)}>{agentLabel(result.agent)}</span>
                <span class="item-meta search-meta">
                  <span class="item-project">{truncate(result.project, 20)}</span>
                  {#if result.timestamp}<span class="item-date">{' · '}{formatRelativeTime(result.timestamp, ui.alwaysShowYear)}</span>{/if}
                </span>
              </button>
              {@render copyCell(row, result.session_id, result.agent)}
            </div>
          {/each}
        {/snippet}
        {#if resultsListed}
          <!-- Cells are virtual-focus targets of the input (aria-activedescendant),
               so they stay out of the tab order and keep focus in the input
               when pressed. -->
          <div role="grid" id={gridId} aria-label={m.command_palette_search_results()}>
            {#if idMatches.length > 0}
              <!-- Session ID matches come first. The visible section labels are
                   hidden from the grid's accessibility tree; each row group
                   carries the same name. -->
              <div class="palette-section-label" aria-hidden="true">{m.command_palette_session_id_matches()}</div>
              <div role="rowgroup" aria-label={m.command_palette_session_id_matches()}>
                {@render idMatchRows()}
              </div>
              {#if listedTextResults.length > 0}
                <div class="palette-section-label" aria-hidden="true">{m.command_palette_content_matches()}</div>
                <div role="rowgroup" aria-label={m.command_palette_content_matches()}>
                  {@render textResultRows()}
                </div>
              {/if}
            {:else}
              {@render textResultRows()}
            {/if}
          </div>
        {/if}
        {#if searchStore.isSearching}
          <!-- Placeholder rows shaped like results keep the palette at a
               result-list size instead of a large empty box. -->
          <div class="palette-loading" aria-hidden="true">
            {#each SKELETON_ROWS as row, i (i)}
              <div class="skeleton-row" aria-hidden="true">
                <span class="skeleton-body">
                  <span class="skeleton-bar" style:width="{row.title}%"></span>
                  <span class="skeleton-bar skeleton-snippet" style:width="{row.snippet}%"></span>
                </span>
                <span class="skeleton-bar skeleton-meta"></span>
                <span class="skeleton-bar skeleton-id"></span>
              </div>
            {/each}
          </div>
        {:else if searchStore.error?.kind === "semantic-unavailable"}
          <SemanticSetupHelp
            onResolved={() => searchStore.retry()}
            searchDetail={searchStore.error.detail}
          />
        {:else if searchStore.error}
          <div class="palette-error" role="alert">
            {#if searchStore.error.kind === "timeout"}
              <strong>{m.command_palette_search_timeout_title()}</strong>
              <span>{m.command_palette_search_timeout_detail()}</span>
            {:else}
              <strong>{m.command_palette_search_error()}</strong>
              <span>{searchStore.error.detail ?? m.command_palette_search_failed()}</span>
            {/if}
            <div class="palette-error-action">
              <Button
                size="sm"
                tone="info"
                surface="soft"
                label={m.shared_retry()}
                onclick={() => {
                  inputRef?.focus();
                  selectedIndex = 0;
                  selectedColumn = 0;
                  searchStore.retry();
                }}
              />
            </div>
          </div>
        {:else if textResults.length === 0 && idMatches.length === 0}
          <div class="palette-empty">{m.command_palette_no_results()}</div>
        {/if}
      {:else}
        <div class="palette-section-label" id="{uid}-recent-label">{m.command_palette_recent_sessions()}</div>
        {#if recentSessions.length > 0}
          <div role="grid" id={gridId} aria-labelledby="{uid}-recent-label">
            {#each recentSessions as session, i}
              {@const preview = session.display_name ?? normalizeMessagePreview(sessions.view(session).first_message)}
              <div class="palette-row" role="row">
                <button
                  type="button"
                  role="gridcell"
                  id={cellId(i, 0)}
                  tabindex="-1"
                  class="palette-item"
                  class:selected={i === selectedIndex}
                  aria-selected={i === selectedIndex}
                  onmousedown={(e) => e.preventDefault()}
                  onclick={() => selectSession(session)}
                  onmouseenter={() => (selectedIndex = i)}
                >
                  <span class="item-body">
                    <span class="item-name">{preview
                      ? truncate(preview, 60)
                      : session.project}</span>
                  </span>
                  <span class="item-agent" style:--agent-ink={agentInk(session.agent)}>{agentLabel(session.agent, session.agent_label)}</span>
                  <span class="item-meta">
                    {formatRelativeTime(session.ended_at ?? session.started_at, ui.alwaysShowYear)}
                  </span>
                </button>
              </div>
            {/each}
          </div>
        {/if}
      {/if}
      {#if showSearchResults && !searchStore.isSearching && !searchStore.error && searchStore.mode === "fulltext"}
        <div class="meaning-hint"><SearchByMeaningControl status={hintStatus} hint onchange={() => { hintStatus = null; searchStore.setMode("semantic"); }} /></div>
      {/if}
    </div>
  </div>
</div>

<style>
  .meaning-hint { padding: 8px 16px; }

  /* The palette keeps upstream's look (V12), including kit-ui e5a51a6's
     token values, which app.css pins back to the fork's on every other
     screen. High contrast and named themes keep their own values. */
  :global(:root:not(.dark):not(.high-contrast):not([data-kit-theme])) .palette-overlay {
    --overlay-bg: rgba(0, 0, 0, 0.42); /* kit-ui-check-ignore: upstream token value scoped to the palette */
    --text-secondary: #474d5f; /* kit-ui-check-ignore: upstream token value scoped to the palette */
    --text-muted: #62687c; /* kit-ui-check-ignore: upstream token value scoped to the palette */
    --shadow-lg: 0 12px 32px rgba(16, 24, 40, 0.14), 0 2px 6px rgba(16, 24, 40, 0.08); /* kit-ui-check-ignore: upstream token value scoped to the palette */
    --selected-strong-bg: var(--bg-surface);
    --selected-strong-edge:
      0 0 0 1px color-mix(in srgb, var(--text-primary) 9%, transparent),
      0 1px 2px color-mix(in srgb, var(--text-primary) 14%, transparent);
  }

  /* kit-ui e5a51a6 draws icons with a fixed 1.2px line; app.css reverts
     that for the fork's screens, and the palette takes it back. */
  :global(:root:not([data-kit-theme])) .palette-overlay :global(svg.lucide:not([stroke-width="0"])) {
    stroke-width: 1.2px;
  }

  :global(:root:not([data-kit-theme])) .palette-overlay :global(svg.lucide:not([stroke-width="0"]) > *) {
    vector-effect: non-scaling-stroke;
  }

  :global(:root.dark:not([data-kit-theme])) .palette-overlay {
    --overlay-bg: rgba(0, 0, 0, 0.7); /* kit-ui-check-ignore: upstream token value scoped to the palette */
    --shadow-lg: 0 14px 36px rgba(0, 0, 0, 0.6), 0 0 0 1px rgba(0, 0, 0, 0.45); /* kit-ui-check-ignore: upstream token value scoped to the palette */
    --selected-strong-bg: color-mix(in srgb, var(--text-primary) 15%, var(--bg-surface));
    --selected-strong-edge:
      inset 0 0 0 1px color-mix(in srgb, var(--text-primary) 12%, transparent),
      0 1px 2px color-mix(in srgb, #000 35%, transparent);
  }

  .palette-overlay {
    position: fixed;
    /* kit-ui-check-ignore: top-aligned command-palette overlay with palette-owned focus handling; kit-ui Modal's centered dialog chrome does not apply — adopting kit-ui CommandPalette wholesale is tracked as a follow-up */
    inset: 0;
    background: var(--overlay-bg);
    display: flex;
    /* The palette sizes to its content (up to its max height) instead of
       stretching, so short states stay short. */
    align-items: flex-start;
    justify-content: center;
    padding-top: 14vh;
    z-index: var(--z-overlay);
  }

  .palette {
    width: min(720px, calc(100vw - 32px));
    max-height: min(560px, 72vh);
    background: var(--bg-surface);
    border: 1px solid var(--border-default);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-lg);
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  .palette-input-wrap {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 10px 14px;
    border-bottom: 1px solid var(--border-default);
  }

  :global(.search-icon) {
    flex-shrink: 0;
    color: var(--text-muted);
  }

  .palette-input {
    flex: 1;
    background: none;
    border: none;
    font-size: 14px;
    color: var(--text-primary);
    outline: none;
  }

  .palette-input::placeholder {
    color: var(--text-muted);
  }

  /* Rows vary in height, so the list cannot always end on a whole row.
     A short fade marks the cut row as "more below"; the matching bottom
     padding lets the real last row scroll fully clear of the fade, and
     scroll-padding keeps keyboard selection out of it. */
  .palette-results {
    --palette-fade: 28px;
    --palette-id-width: 72px;
    overflow-y: auto;
    flex: 1;
    padding: 4px 0 var(--palette-fade);
    scroll-padding-bottom: var(--palette-fade);
    mask-image: linear-gradient(
      to bottom,
      #000 calc(100% - var(--palette-fade)),
      transparent
    );
  }

  .palette-controls {
    --kit-control-font-size: 12px;
    --typeahead-min-width: 120px;
    --typeahead-max-width: 120px;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 6px 14px;
    border-bottom: 1px solid var(--border-default);
  }

  /* The project filter takes the date filter's field chrome (white
     surface, default edge, primary ink, same height), so the two filters
     read as the same kind of enabled control. kit-ui's grey raised
     trigger made the project filter look unavailable beside it. */
  .palette-controls {
    --typeahead-control-height: 28px;
    --typeahead-control-font-size: var(--font-size-sm);
  }

  .palette-controls :global(.kit-typeahead__trigger:not(:disabled)) {
    background: var(--bg-surface);
    border-radius: var(--radius-md);
    color: var(--text-primary);
  }

  .palette-controls :global(.kit-typeahead__trigger:not(:disabled):not(:focus)) {
    border-color: var(--border-default);
  }

  .palette-controls :global(.kit-typeahead__trigger:not(:disabled):hover) {
    background: var(--bg-surface-hover);
  }

  /* Toggle labels take the other filters' type size. */
  .palette-controls :global(.palette-subagents .kit-toggle__label),
  .palette-controls :global(.palette-trashed .kit-toggle__label) {
    font-size: var(--kit-control-font-size);
  }

  .palette-section-label {
    padding: 6px 14px 4px;
    font-size: 10px;
    font-weight: 600;
    color: var(--text-muted);
    text-transform: uppercase;
    letter-spacing: 0.05em;
  }

  /* The copy-ID cell is a sibling of the result cell, laid over the
     gutter the result reserves for it, so the row reads as one line. */
  .palette-row {
    position: relative;
  }

  /* Metadata sits on the title baseline instead of floating between the
     title and the snippet. */
  .palette-item {
    display: flex;
    align-items: flex-start;
    gap: var(--space-4);
    width: 100%;
    padding: 7px 14px;
    text-align: left;
    font-size: 13px;
    color: var(--text-primary);
    transition: background 0.05s;
  }

  .palette-item.has-copy {
    padding-right: calc(14px + var(--palette-id-width) + var(--space-4));
  }

:global(:root.dark) .item-snippet :global(mark) {
    background: color-mix(in srgb, var(--accent-amber) 35%, transparent);
    color: var(--text-primary);
  }

  :global(:root.dark) .palette-item.selected {
    --selected-result-tint: 16%;
  }

  /* Muted ink sits just under 4.5:1 on the stronger dark selection tint. */
  :global(:root.dark) .palette-item.selected .item-snippet,
  :global(:root.dark) .palette-row:has(.palette-item.selected) .item-id {
    color: var(--text-secondary);
  }

  .palette-row:hover .palette-item:not(.selected) {
    background: var(--bg-surface-hover);
  }

  .palette-item.selected {
    background: color-mix(in srgb, var(--accent-blue) var(--selected-result-tint, 9%), var(--bg-surface));
    box-shadow: inset 3px 0 0 var(--accent-blue);
    /* Square the stripe's edge so the bar stays straight. */
    border-start-start-radius: 0;
    border-end-start-radius: 0;
  }

  /* The agent is named in its color, as in the sidebar, instead of an
     unlabeled dot. A touch of the text color keeps it legible. */
  .item-trashed {
    flex-shrink: 0;
    margin-top: 2px;
    padding: 0 5px;
    border: 1px solid var(--border-default);
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-inset);
    color: var(--text-secondary);
    font-size: 11px;
    line-height: 1.5;
    white-space: nowrap;
  }

  .item-agent {
    flex-shrink: 0;
    padding-top: 2px;
    font-size: 12px;
    font-weight: 500;
    color: color-mix(in srgb, var(--agent-ink, var(--text-muted)) 82%, var(--text-primary));
    white-space: nowrap;
  }

  .item-body {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }

  .item-name {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    font-size: 13px;
    font-weight: 500;
    color: var(--text-primary);
  }

  .item-snippet {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    font-size: 12.5px;
    /* Muted so the result titles carry the list; matches stay highlighted. */
    color: var(--text-muted);
  }

  .item-meta {
    font-size: 12px;
    color: var(--text-secondary);
    white-space: nowrap;
    flex-shrink: 0;
    min-width: 108px;
    padding-top: 2px;
    text-align: right;
    font-variant-numeric: tabular-nums;
  }

  .search-meta {
    display: flex;
    justify-content: flex-end;
  }

  .item-project {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .item-date {
    flex-shrink: 0;
  }

  /* Laid out like .palette-item, so rows land about where results will.
     "Searching..." stays for screen readers only; the rows carry the
     state visually. */
  .skeleton-row {
    display: flex;
    align-items: flex-start;
    gap: var(--space-5);
    padding: 9px 14px;
  }

  .skeleton-body {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .skeleton-bar {
    display: block;
    height: 10px;
    border-radius: 4px;
    background: var(--bg-inset);
    animation: palette-skeleton-pulse 1.6s ease-in-out infinite alternate;
  }

  :global(:root.dark) .skeleton-bar {
    background: color-mix(in srgb, var(--text-primary) 8%, var(--bg-surface));
  }

  .skeleton-snippet {
    height: 8px;
  }

  .skeleton-meta {
    flex-shrink: 0;
    width: 108px;
  }

  .skeleton-id {
    flex-shrink: 0;
    width: 56px;
  }

  @keyframes palette-skeleton-pulse {
    from {
      opacity: 1;
    }
    to {
      opacity: 0.45;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .skeleton-bar {
      animation: none;
    }
  }

  .palette-empty {
    padding: 16px;
    text-align: center;
    color: var(--text-muted);
    font-size: 13px;
  }

  .palette-error {
    display: flex;
    flex-direction: column;
    gap: 4px;
    padding: 16px;
    text-align: center;
    color: var(--text-muted);
    font-size: 13px;
  }

  .palette-error strong {
    color: var(--text-primary);
  }

  .palette-error-action {
    display: flex;
    justify-content: center;
    margin-top: 8px;
  }

  .palette-server-settings {
    font-size: 11px;
    color: var(--text-secondary);
  }

  /* Matches the shared segmented-control look: an inset track with a
     raised selected option. */
  .palette-sort {
    display: flex;
    gap: 2px;
    margin-left: auto;
    padding: 2px;
    border-radius: var(--radius-md);
    background: var(--bg-inset);
  }

  .sort-btn {
    min-height: 24px;
    padding: 3px 10px;
    font-size: 12px;
    border: none;
    border-radius: var(--radius-sm);
    background: none;
    color: var(--text-muted);
    cursor: pointer;
    font-family: var(--font-sans);
    font-weight: 500;
  }

  .sort-btn:hover:not(.active) {
    color: var(--text-secondary);
  }

  .sort-btn.active {
    background: var(--selected-strong-bg);
    box-shadow: var(--selected-strong-edge);
    color: var(--text-primary);
    font-weight: var(--selected-strong-weight);
  }

  .item-snippet :global(mark) {
    padding: 0 1px;
    border-radius: 2px;
    background: color-mix(in srgb, var(--accent-amber) 26%, transparent);
    color: var(--text-primary);
  }

  .item-id {
    position: absolute;
    top: 8px;
    right: 14px;
    width: var(--palette-id-width);
    text-align: right;
    font-family: var(--font-mono);
    font-size: 12px;
    color: var(--text-muted);
    white-space: nowrap;
    flex-shrink: 0;
    cursor: pointer;
    padding: 1px 3px;
    border-radius: var(--radius-sm);
  }

  .item-id:hover,
  .item-id.active {
    background: var(--bg-inset);
    color: var(--text-primary);
  }

  /* Phones: the agent, metadata, and ID would leave the title and snippet
     no room, so each result wraps. The title and snippet take the first
     line; the agent and metadata shorten beside the ID on the second. */
  .palette-results {
    container-type: inline-size;
  }

  @container (max-width: 520px) {
    .skeleton-meta {
      width: 64px;
    }

    .skeleton-id {
      display: none;
    }

    .palette-item {
      flex-wrap: wrap;
      row-gap: 2px;
    }

    .item-body {
      flex: 1 0 100%;
    }

    .item-agent {
      flex: 0 1 auto;
      min-width: 0;
      max-width: 40%;
      overflow: hidden;
      text-overflow: ellipsis;
    }

    .item-meta {
      flex: 1 1 auto;
      min-width: 0;
      overflow: hidden;
      text-overflow: ellipsis;
      text-align: left;
    }

    /* The ID moves to the second line, beside the agent and metadata. */
    .palette-item.has-copy {
      padding-right: 14px;
    }

    .palette-item.has-copy .item-meta {
      margin-right: calc(var(--palette-id-width) + var(--space-4));
    }

    .item-id {
      top: auto;
      bottom: 7px;
    }

    .search-meta {
      justify-content: flex-start;
    }
  }
</style>

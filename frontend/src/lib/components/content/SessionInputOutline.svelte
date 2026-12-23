<script lang="ts">
  import type { SplitResizeEvent } from "@kenn-io/kit-ui";
  import PaneDivider from "../shared/PaneDivider.svelte";
  import { tick, untrack } from "svelte";
  import { fetchSessionInputOutline } from "../../api/inputOutline.js";
  import type { ServiceInputOutlineItem as InputOutlineItem } from "../../api/generated/index.js";
  import { m } from "../../i18n/index.js";
  import {
    ChevronDownIcon,
    ChevronRightIcon,
    MessageSquareTextIcon,
    SquareTerminalIcon,
  } from "../../icons.js";
  import { ui } from "../../stores/ui.svelte.js";
  import { isInheritedOrdinal } from "../../utils/inherited-context.js";
  import TreeGuides from "../shared/TreeGuides.svelte";
  import { TranscriptRead } from "./transcript-read.svelte.js";
  import {
    SESSION_INPUT_OUTLINE_HEIGHT_MIN,
    SESSION_INPUT_OUTLINE_HEIGHT_STORAGE_MAX,
    clampSessionInputOutlineHeightForLayout,
  } from "./session-input-outline-height.js";

  interface Props {
    sessionId: string;
    /** The session a fork was copied from, named above its inherited
     *  inputs. */
    parentSessionId?: string | null;
  }

  let { sessionId, parentSessionId = null }: Props = $props();

  const outline = new TranscriptRead(
    () => sessionId,
    (id, signal) =>
      fetchSessionInputOutline(id, { includeForkContext: true, signal }),
  );
  const items = $derived<InputOutlineItem[]>(outline.data?.items ?? []);
  const hasItems = $derived(items.length > 0);
  // A fork's outline starts with the parent inputs it inherited, which the
  // transcript shows above its fork boundary. They sit in their own group,
  // collapsed until the reader opens it or selects one of them, and do not
  // count as the session's inputs.
  const inheritedItems = $derived(
    items.filter((item) => isInheritedOrdinal(item.ordinal)),
  );
  const ownItems = $derived(
    items.filter((item) => !isInheritedOrdinal(item.ordinal)),
  );
  const parentLabel = $derived(parentSessionId?.slice(0, 8) ?? "");
  let inheritedOpen = $state(false);

  // Each session's inherited inputs start collapsed.
  $effect(() => {
    void sessionId;
    inheritedOpen = false;
  });

  // Selecting an inherited input, from the transcript or this list, opens
  // the group so the selection can scroll into view. Collapsing it again
  // holds until another inherited input is selected.
  $effect(() => {
    const selected = ui.selectedOrdinal;
    if (selected === null || !isInheritedOrdinal(selected)) return;
    if (inheritedItems.some((item) => item.ordinal === selected)) {
      untrack(() => {
        inheritedOpen = true;
      });
    }
  });

  // Sizes below are CSS pixels (clientHeight/offsetHeight), not
  // getBoundingClientRect, which includes interface zoom.
  let sectionElement = $state<HTMLElement | null>(null);
  let listElement = $state<HTMLElement | null>(null);
  // Height of the vitals panel the outline scrolls in, or null until it has
  // been laid out.
  let panelHeight = $state<number | null>(null);
  let resizeStartHeight = 0;

  const panelLimit = $derived(panelHeight ?? Number.POSITIVE_INFINITY);
  // The stored height is a limit: shorter outlines keep their natural height
  // and longer ones scroll inside it.
  const maxHeight = $derived(
    clampSessionInputOutlineHeightForLayout(
      ui.sessionInputOutlineHeight,
      panelLimit,
    ),
  );
  const layoutMaxHeight = $derived(
    clampSessionInputOutlineHeightForLayout(
      SESSION_INPUT_OUTLINE_HEIGHT_STORAGE_MAX,
      panelLimit,
    ),
  );

  function measurePanelHeight(): number | null {
    const height = sectionElement?.parentElement?.clientHeight ?? 0;
    panelHeight = height > 0 ? height : null;
    return panelHeight;
  }

  $effect(() => {
    const panel = sectionElement?.parentElement;
    if (!panel) return;
    measurePanelHeight();
    const observer = new ResizeObserver(() => {
      measurePanelHeight();
    });
    observer.observe(panel);
    return () => observer.disconnect();
  });

  // Keep the selected input visible when it changes or the outline loads,
  // since the list may be scrolled away from it. A re-read after new inputs
  // arrive leaves the scroll position alone.
  $effect(() => {
    const list = listElement;
    const selected = ui.selectedOrdinal;
    if (!list || selected === null || !hasItems) return;
    // Let the height limit settle against the measured panel first.
    void tick().then(() => {
      if (
        listElement === list &&
        ui.selectedOrdinal === selected &&
        hasItems
      ) {
        scrollActiveItemIntoView(list);
      }
    });
  });

  function scrollActiveItemIntoView(list: HTMLElement) {
    const item = list.querySelector<HTMLElement>(".outline-item.active");
    if (!item) return;
    // An inherited input sits in a row that positions its tree lines, so
    // that row, not the input, is measured from the list.
    const row = item.closest<HTMLElement>(".outline-branch") ?? item;
    // Scroll the list directly: scrollIntoView would also scroll the vitals
    // panel and the page layout around it.
    const top = row.offsetTop;
    const bottom = top + row.offsetHeight;
    const viewTop = list.scrollTop;
    const viewBottom = viewTop + list.clientHeight;
    if (top >= viewTop && bottom <= viewBottom) return;
    // Center the item so the inputs around it stay visible.
    list.scrollTop = top - (list.clientHeight - row.offsetHeight) / 2;
  }

  function handleResizeStart() {
    // Start from the rendered height so an outline shorter than its limit
    // follows the handle right away.
    const renderedHeight = sectionElement?.offsetHeight ?? 0;
    resizeStartHeight =
      renderedHeight > 0 ? Math.min(renderedHeight, maxHeight) : maxHeight;
  }

  function handleResize(event: SplitResizeEvent) {
    // The handle sits below the outline, so moving it down (positive delta)
    // makes the outline taller.
    const nextHeight = clampSessionInputOutlineHeightForLayout(
      resizeStartHeight + event.delta,
      measurePanelHeight() ?? Number.POSITIVE_INFINITY,
    );

    // Skip persisting when the clamp lands on the rendered limit so a taller
    // stored preference survives drags in a short window.
    if (nextHeight === maxHeight) return;
    ui.setSessionInputOutlineHeight(nextHeight);
  }

  function jumpTo(item: InputOutlineItem) {
    ui.scrollToOrdinal(item.ordinal);
  }
</script>

{#snippet outlineItem(item: InputOutlineItem, inherited: boolean)}
  <button
    type="button"
    class="outline-item"
    class:inherited
    class:active={ui.selectedOrdinal === item.ordinal}
    title={m.session_input_outline_jump_to({
      preview: item.preview,
    })}
    onclick={() => jumpTo(item)}
  >
    <span class="outline-icon" class:shell={item.is_shell}>
      {#if item.is_shell}
        <SquareTerminalIcon size="12" strokeWidth="2" aria-hidden="true" />
      {:else}
        <MessageSquareTextIcon size="12" strokeWidth="2" aria-hidden="true" />
      {/if}
    </span>
    <span class="outline-preview" class:shell={item.is_shell}>
      {item.preview}
    </span>
    <span class="outline-ordinal">#{item.ordinal}</span>
  </button>
{/snippet}

<section
  class="outline-section"
  bind:this={sectionElement}
  style:max-height={`${maxHeight}px`}
>
  <header class="outline-header">
    <span>{m.session_input_outline_title()}</span>
    {#if ownItems.length > 0}
      <span class="outline-count">{ownItems.length}</span>
    {/if}
  </header>

  {#if outline.loading}
    <div class="outline-state">{m.session_input_outline_loading()}</div>
  {:else if outline.failed}
    <div class="outline-state error">{m.session_input_outline_error()}</div>
  {:else if items.length === 0}
    <div class="outline-state">{m.session_input_outline_empty()}</div>
  {:else}
    <div class="outline-list" bind:this={listElement}>
      {#if inheritedItems.length > 0}
        <div class="outline-inherited">
          <button
            type="button"
            class="outline-group"
            aria-expanded={inheritedOpen}
            onclick={() => (inheritedOpen = !inheritedOpen)}
          >
            <span class="outline-icon">
              {#if inheritedOpen}
                <ChevronDownIcon size="12" strokeWidth="2" aria-hidden="true" />
              {:else}
                <ChevronRightIcon size="12" strokeWidth="2" aria-hidden="true" />
              {/if}
            </span>
            <span class="outline-preview">
              {parentLabel
                ? m.session_input_outline_inherited_from({ parent: parentLabel })
                : m.session_input_outline_inherited()}
            </span>
            <span class="outline-count">{inheritedItems.length}</span>
          </button>
          {#if inheritedOpen}
            {#each inheritedItems as item, i (item.ordinal)}
              <div class="outline-branch">
                <!-- The line runs down the middle of the group's chevron,
                     and each elbow stops at the input's icon. -->
                <TreeGuides
                  guides={[i < inheritedItems.length - 1]}
                  offset={-1}
                  reach={0}
                />
                {@render outlineItem(item, true)}
              </div>
            {/each}
          {/if}
        </div>
      {/if}
      {#each ownItems as item (item.ordinal)}
        {@render outlineItem(item, false)}
      {/each}
      {#if ownItems.length === 0}
        <div class="outline-state">{m.session_input_outline_empty()}</div>
      {/if}
    </div>
  {/if}
</section>
{#if items.length > 0}
  <div class="outline-resize">
    <PaneDivider
      orientation="vertical"
      ariaLabel={m.session_input_outline_resize()}
      ariaValueMin={SESSION_INPUT_OUTLINE_HEIGHT_MIN}
      ariaValueMax={layoutMaxHeight}
      ariaValueNow={maxHeight}
      onResizeStart={handleResizeStart}
      onResize={handleResize}
      onResizeEnd={handleResize}
    />
  </div>
{/if}

<style>
  .outline-section {
    display: flex;
    flex-direction: column;
    padding: 10px 14px 12px;
    border-bottom: 1px solid var(--border-muted);
  }

  /* The vitals panel is block layout; a flex column stretches the handle
     across it. */
  .outline-resize {
    display: flex;
    flex-direction: column;
  }

  .outline-header {
    flex-shrink: 0;
    color: var(--text-muted);
    font-size: 9px;
    text-transform: uppercase;
    letter-spacing: 0.6px;
    margin-bottom: 8px;
    font-weight: 500;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .outline-count {
    color: var(--text-muted);
    font-family: var(--font-mono);
    font-size: 9px;
    text-transform: none;
    letter-spacing: 0;
  }

  .outline-state {
    color: var(--text-muted);
    font-size: 11px;
    line-height: 1.35;
    padding: 2px 0;
  }

  .outline-state.error {
    color: var(--slow-fg);
  }

  .outline-list {
    /* Offset parent for the items, so their offsetTop is in scroll space. */
    position: relative;
    min-height: 0;
    overflow-y: auto;
    /* Room for the focus ring, which the scrolling list would clip. */
    margin: -4px;
    padding: 4px;
    display: grid;
    gap: 4px;
  }

  .outline-item {
    width: 100%;
    min-height: 28px;
    display: grid;
    grid-template-columns: 16px minmax(0, 1fr) auto;
    align-items: center;
    gap: 6px;
    padding: 4px 6px;
    border-radius: var(--radius-sm);
    border: 1px solid transparent;
    background: transparent;
    color: var(--text-secondary);
    text-align: left;
    cursor: pointer;
    transition: background 0.12s, border-color 0.12s, color 0.12s;
  }

  .outline-item:hover {
    background: var(--bg-surface-hover);
    color: var(--text-primary);
  }

  .outline-item.active {
    color: var(--text-primary);
    background: color-mix(in srgb, var(--accent-blue) 12%, transparent);
    border-color: color-mix(in srgb, var(--accent-blue) 32%, transparent);
  }

  .outline-item:focus-visible {
    outline: 2px solid var(--accent-blue);
    outline-offset: 2px;
  }

  /* Inputs a fork inherited from its parent read as background. */
  .outline-item.inherited:not(.active) {
    color: var(--text-muted);
  }

  /* The group and its inputs touch, with no list gap between them, so each
     input's tree line meets the one above it. */
  .outline-inherited {
    min-width: 0;
    display: grid;
  }

  /* An inherited input sits one 16 px level in, like a sidebar child row.
     Its padding keeps the list's 4 px spacing inside the row, where the
     tree line still covers it. */
  .outline-branch {
    position: relative;
    min-width: 0;
    padding: 2px 0 2px 16px;
  }

  .outline-group {
    width: 100%;
    min-height: 24px;
    display: grid;
    grid-template-columns: 16px minmax(0, 1fr) auto;
    align-items: center;
    gap: 6px;
    padding: 2px 6px;
    border-radius: var(--radius-sm);
    border: 1px solid transparent;
    background: transparent;
    color: var(--text-muted);
    text-align: left;
    cursor: pointer;
    transition: background 0.12s, color 0.12s;
  }

  .outline-group:hover {
    background: var(--bg-surface-hover);
    color: var(--text-secondary);
  }

  .outline-group:focus-visible {
    outline: 2px solid var(--accent-blue);
    outline-offset: 2px;
  }

  .outline-icon {
    width: 16px;
    height: 16px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    color: var(--text-muted);
  }

  .outline-icon.shell {
    color: var(--accent-green);
  }

  .outline-preview {
    min-width: 0;
    overflow: hidden;
    white-space: nowrap;
    text-overflow: ellipsis;
    font-size: 11px;
    line-height: 1.35;
  }

  .outline-preview.shell {
    font-family: var(--font-mono);
    font-size: 10px;
  }

  .outline-ordinal {
    color: var(--text-muted);
    font-family: var(--font-mono);
    font-size: 9px;
  }
</style>

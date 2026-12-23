<script lang="ts">
  import { usage } from "../../stores/usage.svelte.js";
  import type { AttributionView, GroupBy } from "../../stores/usagePreferences.js";
  import { overlayScrollbars } from "@kenn-io/kit-ui";
  import { seriesSwatchBackground, type SeriesStyle } from "@kenn-io/kit-ui/utils/palette";
  import {
    branchFilterToken,
    branchLabel,
  } from "../../branchFilters.js";
  import Treemap from "./Treemap.svelte";
  import { m } from "../../i18n/index.js";
  import { formatMoney, moneyFromMicrodollars } from "../../money.js";
  import { formatTokenCount } from "../../utils/format.js";
  import { sumSelectedTokens } from "../../stores/usageTokenTypes.js";

  // The fork keeps click-to-hide: clicking a tile or row hides that item
  // through the page's exclusion filters. Upstream's selection (also of a
  // branch, #1017), its Clear selection and Open buttons, the project
  // drill-down, and the tile scale toggle (upstream #2151, #3349) are not
  // part of this screen.

  interface Props {
    styleMap: ReadonlyMap<string, SeriesStyle>;
    /** Most rows Branch grouping shows, counting the Other row. */
    branchRowLimit?: number;
  }

  let { styleMap, branchRowLimit = 200 }: Props = $props();

  const MUTED_STYLE: SeriesStyle = {
    color: "var(--text-muted)",
    fill: "solid",
    dash: "solid",
    marker: "circle",
  };

  function fmtPct(v: number, total: number): string {
    if (total <= 0) return "";
    return `${((v / total) * 100).toFixed(1)}%`;
  }

  const groupBy = $derived(usage.toggles.attribution.groupBy);
  const view = $derived(usage.toggles.attribution.view);
  const isTokenMode = $derived(usage.mode === "token");
  const noBranchLabel = $derived(m.shared_no_branch());
  const UNATTRIBUTED_ID = "__unattributed__";
  const OTHER_ID = "__attribution_other__";

  interface Row {
    id: string;
    label: string;
    value: number;
    style: SeriesStyle;
    swatch: string;
    pct: number;
    // Billed only as plan usage: no tokens or cost to show.
    planOnly: boolean;
  }

  const rowItems = $derived.by(() => {
    const s = usage.summary;
    if (!s) return [];

    let items: RowItem[] = [];

    if (groupBy === "project") {
      items = s.projectTotals.map((p) => ({
        id: p.project_key,
        // Sessions with no resolved project still need a visible label.
        label: p.project || m.insights_page_unassigned_project(),
        value: isTokenMode
          ? sumSelectedTokens(p, usage.selectedTokenTypes)
          : p.cost.microdollars,
      }));
    } else if (groupBy === "model") {
      items = s.modelTotals.map((m) => ({
        id: m.model,
        label: m.model,
        value: isTokenMode
          ? sumSelectedTokens(m, usage.selectedTokenTypes)
          : m.cost.microdollars,
        // In cost mode a tokenless row with a reported cost keeps its cost:
        // another agent can report only a dollar total under the same model
        // name. Token mode has no tokens to show for that row either way.
        planOnly:
          (m.planOnlySessions ?? 0) > 0 &&
          m.inputTokens + m.outputTokens + m.cacheCreationTokens + m.cacheReadTokens === 0 &&
          (isTokenMode || m.cost.microdollars === 0),
      }));
    } else if (groupBy === "branch") {
      items = s.branchTotals.map((b) => ({
        id: branchFilterToken(b.project_key, b.branch),
        // Sessions with no resolved project still need a visible project.
        label: branchLabel(
          b.project || m.insights_page_unassigned_project(),
          b.branch,
          noBranchLabel,
        ),
        value: isTokenMode
          ? sumSelectedTokens(b, usage.selectedTokenTypes)
          : b.cost.microdollars,
      }));
      const attributed = items.reduce((sum, item) => sum + item.value, 0);
      const total = isTokenMode
        ? sumSelectedTokens(s.totals, usage.selectedTokenTypes)
        : s.totals.totalCost.microdollars;
      const unattributed = Math.max(0, total - attributed);
      if (unattributed > 0) {
        items.push({
          id: UNATTRIBUTED_ID,
          label: m.usage_unattributed(),
          value: unattributed,
        });
      }
    } else {
      items = s.agentTotals.map((a) => ({
        id: a.agent,
        label: a.agent,
        value: isTokenMode
          ? sumSelectedTokens(a, usage.selectedTokenTypes)
          : a.cost.microdollars,
      }));
    }

    items.sort((a, b) => b.value - a.value);
    return groupBy === "branch" ? foldBranchItems(items) : items;
  });

  // An archive can hold thousands of (project, branch) pairs, and branch
  // cost has a long tail: on one 90-day archive of 1,900 pairs the largest
  // 39 held half the cost and the largest 200 three quarters. By default the
  // rail and list name the largest 199 and sum the rest into one row, so the
  // totals still add up without rendering every pair. The branch filter
  // reaches any branch the panel does not name.
  // One SVG group is drawn per tile, and tiles past the largest few dozen
  // are too small to read, so the treemap folds sooner than the rows do.
  const TREEMAP_MAX_TILES = 40;

  // Rows past the tile cap join the Other tile, or start one, so the treemap
  // still covers the whole total. Unattributed keeps its own tile.
  function foldTreemapRows(all: Row[]): Row[] {
    const aggregates = all.filter((row) => row.id === OTHER_ID || row.id === UNATTRIBUTED_ID);
    const named = all.filter((row) => row.id !== OTHER_ID && row.id !== UNATTRIBUTED_ID);
    const cap = TREEMAP_MAX_TILES - 1 - aggregates.filter((row) => row.id === UNATTRIBUTED_ID).length;
    if (named.length + aggregates.length <= TREEMAP_MAX_TILES) return all;
    const omitted = named.slice(cap);
    const other = aggregates.find((row) => row.id === OTHER_ID);
    const value = omitted.reduce((sum, row) => sum + row.value, other?.value ?? 0);
    const total = all.reduce((sum, row) => sum + row.value, 0);
    return [
      ...named.slice(0, cap),
      {
        id: OTHER_ID,
        label: m.shared_other(),
        value,
        ...styleFields(undefined),
        pct: total > 0 ? value / total : 0,
        planOnly: false,
      },
      ...aggregates.filter((row) => row.id === UNATTRIBUTED_ID),
    ];
  }

  interface RowItem {
    id: string;
    label: string;
    value: number;
    planOnly?: boolean;
  }

  function foldBranchItems(sorted: RowItem[]): RowItem[] {
    const named = sorted.filter((item) => item.id !== UNATTRIBUTED_ID);
    const unattributed = sorted.filter((item) => item.id === UNATTRIBUTED_ID);
    if (named.length <= branchRowLimit) return [...named, ...unattributed];
    const omitted = named.slice(branchRowLimit - 1);
    return [
      ...named.slice(0, branchRowLimit - 1),
      {
        id: OTHER_ID,
        label: m.shared_other(),
        value: omitted.reduce((sum, item) => sum + item.value, 0),
      },
      ...unattributed,
    ];
  }

  function styleFields(style: SeriesStyle | undefined): Pick<Row, "style" | "swatch"> {
    const resolved = style ?? MUTED_STYLE;
    return { style: resolved, swatch: seriesSwatchBackground(resolved) };
  }

  const rows = $derived.by((): Row[] => {
    const items = rowItems;
    const total = items.reduce((sum, item) => sum + item.value, 0);

    return items.map((d) => ({
      id: d.id,
      label: d.label,
      value: d.value,
      ...styleFields(styleMap.get(d.id)),
      pct: total > 0 ? d.value / total : 0,
      planOnly: d.planOnly ?? false,
    }));
  });

  // Clicking hides an item through the page's exclusion filters. Branches have
  // no such filter, so their rows and tiles only show their share; the page's
  // branch picker narrows to a branch.
  const canHide = $derived(groupBy !== "branch");

  const treemapItems = $derived.by(() => {
    const total = rows.reduce((sum, item) => sum + item.value, 0);
    const tiles = groupBy === "branch" ? foldTreemapRows(rows) : rows;
    return tiles.map((r) => ({
      id: r.id,
      label: r.label,
      value: r.value,
      style: r.style,
      // The fork's tooltip and name for a tile that a click hides.
      title: canHide ? m.usage_click_to_hide({ label: r.label }) : undefined,
      hint: canHide ? m.usage_hide_from_chart({ label: r.label }) : undefined,
      meta: fmtPct(r.value, total),
    }));
  });

  function handleSelect(id: string) {
    if (groupBy === "project") {
      usage.toggleProjectKey(id, { preserveTimeRange: true });
    } else if (groupBy === "agent") {
      usage.toggleAgent(id, { preserveTimeRange: true });
    } else {
      // A shown model is never excluded, so the toggle hides it (and its
      // alias group).
      usage.toggleModel(id, { preserveTimeRange: true });
    }
  }

  function handleKey(event: KeyboardEvent, id: string) {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      handleSelect(id);
    }
  }

  function handleGroupByChange(g: GroupBy) {
    usage.setAttributionGroupBy(g);
  }

  function handleViewChange(v: AttributionView) {
    usage.setAttributionView(v);
  }
</script>

{#snippet rowValue(row: Row)}
  {row.planOnly
    ? m.plan_usage_title()
    : isTokenMode
      ? formatTokenCount(row.value)
      : formatMoney(moneyFromMicrodollars(row.value))}
{/snippet}

{#snippet railRowBody(row: Row, i: number)}
  <span class="rail-rank">{i + 1}</span>
  <span
    class="rail-dot"
    class:patterned={row.style.fill !== "solid"}
    style="background: {row.swatch}"
  ></span>
  <span class="rail-label">{row.label}</span>
  <span class="rail-cost">{@render rowValue(row)}</span>
{/snippet}

{#snippet listRowBody(row: Row, i: number)}
  <span class="list-rank">{i + 1}</span>
  <span
    class="list-dot"
    class:patterned={row.style.fill !== "solid"}
    style="background: {row.swatch}"
  ></span>
  <div class="list-info">
    <span class="list-label">{row.label}</span>
    <div class="list-bar-track">
      <div
        class="list-bar-fill"
        style="width: {row.planOnly ? 0 : Math.max(row.pct * 100, 1)}%;
               background: {row.swatch};"
      ></div>
    </div>
  </div>
  <span class="list-pct">
    {row.planOnly ? "" : `${(row.pct * 100).toFixed(1)}%`}
  </span>
  <span class="list-cost">{@render rowValue(row)}</span>
{/snippet}

<section class="attribution-panel" aria-label={isTokenMode ? m.usage_tokens_attribution_title() : m.usage_cost_attribution_title()}>
  <div class="panel-header">
    <h3 class="chart-title">
      {isTokenMode
        ? m.usage_tokens_attribution_title()
        : m.usage_cost_attribution_title()}
    </h3>
    <div class="toggles">
      <div class="segment-toggle">
        <button
          class="toggle-btn"
          class:active={groupBy === "project"}
          onclick={() => handleGroupByChange("project")}
        >
          {m.analytics_col_project()}
        </button>
        <button
          class="toggle-btn"
          class:active={groupBy === "model"}
          onclick={() => handleGroupByChange("model")}
        >
          {m.usage_model()}
        </button>
        <button
          class="toggle-btn"
          class:active={groupBy === "agent"}
          onclick={() => handleGroupByChange("agent")}
        >
          {m.analytics_col_agent()}
        </button>
        <button
          class="toggle-btn"
          class:active={groupBy === "branch"}
          onclick={() => handleGroupByChange("branch")}
        >
          {m.usage_branch()}
        </button>
      </div>
      <div class="segment-toggle">
        <button
          class="toggle-btn"
          class:active={view === "treemap"}
          onclick={() => handleViewChange("treemap")}
        >
          {m.usage_attribution_treemap()}
        </button>
        <button
          class="toggle-btn"
          class:active={view === "list"}
          onclick={() => handleViewChange("list")}
        >
          {m.usage_attribution_list()}
        </button>
      </div>
    </div>
  </div>

  {#if rows.length === 0}
    <!-- Without a current summary, the summary error or refresh status says why. -->
    {#if usage.summary !== null && !usage.errors.summary && !usage.catchingUp}
      <div class="empty">{m.shared_no_data_for_period()}</div>
    {/if}
  {:else}
    {#if canHide}
      <div class="hint">{m.usage_click_to_hide_hint()}</div>
    {/if}
    {#if view === "treemap"}
      <div class="treemap-layout">
        <div class="treemap-main">
          <Treemap
            items={treemapItems}
            height={260}
            onSelect={canHide ? handleSelect : undefined}
            formatValue={isTokenMode ? formatTokenCount : undefined}
          />
        </div>
        <div class="side-rail" {@attach overlayScrollbars({ axis: "y" })}>
          {#each rows as row, i (row.id)}
            {#if canHide}
              <div
                class="rail-row"
                role="button"
                tabindex="0"
                title={m.usage_click_to_hide({ label: row.label })}
                onclick={() => handleSelect(row.id)}
                onkeydown={(event) => handleKey(event, row.id)}
              >
                {@render railRowBody(row, i)}
              </div>
            {:else}
              <div class="rail-row static" title={row.label}>
                {@render railRowBody(row, i)}
              </div>
            {/if}
          {/each}
        </div>
      </div>
    {:else}
      <div class="list-view">
        {#each rows as row, i (row.id)}
          {#if canHide}
            <div
              class="list-row"
              role="button"
              tabindex="0"
              title={m.usage_click_to_hide({ label: row.label })}
              onclick={() => handleSelect(row.id)}
              onkeydown={(event) => handleKey(event, row.id)}
            >
              {@render listRowBody(row, i)}
            </div>
          {:else}
            <div class="list-row static" title={row.label}>
              {@render listRowBody(row, i)}
            </div>
          {/if}
        {/each}
      </div>
    {/if}
  {/if}
</section>

<style>
  .attribution-panel {
    display: flex;
    flex-direction: column;
  }

  .panel-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    margin-bottom: 12px;
    flex-wrap: wrap;
    gap: 8px;
  }

  .chart-title {
    font-size: 12px;
    font-weight: 600;
    color: var(--text-primary);
  }

  .toggles {
    display: flex;
    gap: 8px;
  }

  .segment-toggle {
    display: flex;
    gap: 2px;
    background: var(--bg-inset);
    border-radius: var(--radius-sm);
    padding: 1px;
  }

  .toggle-btn {
    padding: 2px 8px;
    font-size: 10px;
    border-radius: var(--radius-sm);
    color: var(--text-muted);
    cursor: pointer;
    transition: background 0.1s, color 0.1s;
  }

  .toggle-btn.active {
    background: var(--bg-surface);
    color: var(--text-primary);
    font-weight: 500;
  }

  .toggle-btn:hover:not(.active) {
    color: var(--text-secondary);
  }

  /* Treemap layout: main + side rail */
  .treemap-layout {
    display: grid;
    grid-template-columns: 2.4fr 1fr;
    gap: 12px;
    min-height: 260px;
  }

  .treemap-main {
    overflow: hidden;
    border-radius: var(--radius-md);
  }

  .side-rail {
    display: flex;
    flex-direction: column;
    gap: 2px;
    overflow-y: auto;
    max-height: 280px;
  }

  .rail-row {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 3px 4px;
    border-radius: var(--radius-sm);
    cursor: pointer;
    transition: background 0.1s;
    box-sizing: border-box;
  }

  .rail-row.static,
  .list-row.static {
    cursor: default;
  }

  .rail-row:not(.static):hover {
    background: var(--bg-surface-hover);
  }

  .rail-rank {
    width: 14px;
    text-align: right;
    font-size: 9px;
    font-weight: 600;
    color: var(--text-muted);
    font-family: var(--font-mono);
  }

  .rail-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    flex-shrink: 0;
  }

  /* Patterned swatches need room to show at least one full pattern tile.
     Negative margins keep their footprint at the plain dot's width, so
     labels stay aligned. */
  .rail-dot.patterned {
    width: 10px;
    height: 10px;
    margin-inline: -2px;
    border-radius: 2px;
  }

  .list-dot.patterned {
    width: 12px;
    height: 12px;
    margin-inline: -2px;
    border-radius: 2px;
  }

  .rail-label {
    flex: 1;
    font-size: 10px;
    color: var(--text-secondary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .rail-cost {
    font-size: 10px;
    font-weight: 500;
    font-family: var(--font-mono);
    color: var(--text-primary);
  }

  /* List view */
  .list-view {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .list-row {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 4px 6px;
    border-radius: var(--radius-sm);
    cursor: pointer;
    transition: background 0.1s;
    box-sizing: border-box;
  }

  .list-row:not(.static):hover {
    background: var(--bg-surface-hover);
  }

  .list-rank {
    width: 18px;
    text-align: right;
    font-size: 10px;
    font-weight: 600;
    color: var(--text-muted);
    font-family: var(--font-mono);
  }

  .list-dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    flex-shrink: 0;
  }

  .list-info {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .list-label {
    font-size: 11px;
    color: var(--text-secondary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .list-bar-track {
    height: 4px;
    background: var(--bg-inset);
    border-radius: 2px;
    overflow: hidden;
  }

  .list-bar-fill {
    height: 100%;
    border-radius: 2px;
    transition: width 0.3s ease;
  }

  .list-pct {
    flex-shrink: 0;
    min-width: 36px;
    text-align: right;
    font-size: 10px;
    font-family: var(--font-mono);
    color: var(--text-muted);
  }

  .list-cost {
    flex-shrink: 0;
    min-width: 48px;
    text-align: right;
    font-size: 11px;
    font-weight: 500;
    font-family: var(--font-mono);
    color: var(--accent-blue);
  }

  .empty {
    color: var(--text-muted);
    font-size: 12px;
    padding: 24px;
    text-align: center;
  }

  .hint {
    font-size: 10px;
    color: var(--text-muted);
    margin-bottom: 6px;
    font-style: italic;
  }

  @media (max-width: 640px) {
    .treemap-layout {
      grid-template-columns: 1fr;
    }
  }
</style>

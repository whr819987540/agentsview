<script lang="ts">
  import { usage } from "../../stores/usage.svelte.js";
  import type { AttributionView, GroupBy } from "../../stores/usagePreferences.js";
  import { overlayScrollbars } from "@kenn-io/kit-ui";
  import { seriesSwatchBackground, type SeriesStyle } from "@kenn-io/kit-ui/utils/palette";
  import Treemap from "./Treemap.svelte";
  import { m } from "../../i18n/index.js";
  import { formatMoney, moneyFromMicrodollars } from "../../money.js";
  import { formatTokenCount } from "../../utils/format.js";
  import { sumSelectedTokens } from "../../stores/usageTokenTypes.js";

  // The fork keeps click-to-hide: clicking a tile or row hides that item
  // through the page's exclusion filters. Upstream's selection, its Clear
  // selection and Open buttons, the project drill-down, and the tile scale
  // toggle (upstream #2151, #3349) are not part of this screen.

  interface Props {
    styleMap: ReadonlyMap<string, SeriesStyle>;
  }

  let { styleMap }: Props = $props();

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

    let items: Array<{
      id: string;
      label: string;
      value: number;
      planOnly?: boolean;
    }> = [];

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
    return items;
  });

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

  const treemapItems = $derived(
    rows.map((r) => ({
      id: r.id,
      label: r.label,
      value: r.value,
      style: r.style,
      // The fork's tooltip and name for a tile that a click hides.
      title: m.usage_click_to_hide({ label: r.label }),
      hint: m.usage_hide_from_chart({ label: r.label }),
      meta: fmtPct(r.value, rows.reduce(
        (sum, item) => sum + item.value, 0,
      )),
    })),
  );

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
    {#if usage.summary !== null && !usage.errors.summary}
      <div class="empty">{m.shared_no_data_for_period()}</div>
    {/if}
  {:else}
    <div class="hint">{m.usage_click_to_hide_hint()}</div>
    {#if view === "treemap"}
      <div class="treemap-layout">
        <div class="treemap-main">
          <Treemap
            items={treemapItems}
            height={260}
            onSelect={handleSelect}
            formatValue={isTokenMode ? formatTokenCount : undefined}
          />
        </div>
        <div class="side-rail" {@attach overlayScrollbars({ axis: "y" })}>
          {#each rows as row, i (row.id)}
            <div
              class="rail-row"
              role="button"
              tabindex="0"
              title={m.usage_click_to_hide({ label: row.label })}
              onclick={() => handleSelect(row.id)}
              onkeydown={(event) => handleKey(event, row.id)}
            >
              <span class="rail-rank">{i + 1}</span>
              <span
                class="rail-dot"
                class:patterned={row.style.fill !== "solid"}
                style="background: {row.swatch}"
              ></span>
              <span class="rail-label">{row.label}</span>
              <span class="rail-cost">{@render rowValue(row)}</span>
            </div>
          {/each}
        </div>
      </div>
    {:else}
      <div class="list-view">
        {#each rows as row, i (row.id)}
          <div
            class="list-row"
            role="button"
            tabindex="0"
            title={m.usage_click_to_hide({ label: row.label })}
            onclick={() => handleSelect(row.id)}
            onkeydown={(event) => handleKey(event, row.id)}
          >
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
          </div>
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
  }

  .rail-row:hover {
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
  }

  .list-row:hover {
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

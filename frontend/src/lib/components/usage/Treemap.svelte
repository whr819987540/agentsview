<script lang="ts">
  import { Chart, Group, Layer, Rect, Text } from "layerchart";
  import { Treemap as LayerTreemap } from "layerchart/hierarchy";
  import { hierarchy } from "d3-hierarchy";
  import { getLocale, m } from "../../i18n/index.js";
  import type { SeriesStyle } from "@kenn-io/kit-ui/utils/palette";
  import { formatMoney, moneyFromMicrodollars } from "../../money.js";
  import { seriesPaint } from "../../utils/seriesPaint.js";
  import SeriesPatternDefs from "../shared/SeriesPatternDefs.svelte";
  import { treemapAreas, type TreemapScale } from "./treemapScale.js";

  interface TreemapItem {
    id: string;
    label: string;
    value: number;
    style: Pick<SeriesStyle, "color" | "fill">;
    meta?: string;
    // Hover text and name. Without it a tile is named by its label, value,
    // and share; the fork's Usage page passes its "Click to hide" text.
    title?: string;
    // Description of what clicking a selectable tile does.
    hint?: string;
    selected?: boolean;
    dimmed?: boolean;
    // Aggregate tiles (such as an "Other" remainder) are not selectable.
    selectable?: boolean;
  }

  interface Props {
    items: TreemapItem[];
    height?: number;
    onSelect?: (id: string) => void;
    onOpen?: (id: string) => void;
    formatValue?: (value: number) => string;
    scale?: TreemapScale;
  }

  const uid = $props.id();

  function formatCost(value: number): string {
    return formatMoney(moneyFromMicrodollars(value));
  }

  const {
    items,
    height = 260,
    onSelect,
    onOpen,
    formatValue = formatCost,
    scale = "linear",
  }: Props = $props();

  // The layout sizes tiles by their scaled area; labels and titles still
  // show each item's real value.
  type TreemapNode = TreemapItem & { area: number };

  const root = $derived.by(() => {
    const areas = treemapAreas(items.map((item) => item.value), scale);
    const children: TreemapNode[] = items.map((item, i) => ({ ...item, area: areas[i] ?? 0 }));
    return hierarchy<{ children?: TreemapNode[]; area?: number }>({ children })
      .sum((node) => node.area ?? 0)
      .sort((a, b) => (b.value ?? 0) - (a.value ?? 0));
  });

  let measuredWidth = $state(0);
  const chartWidth = $derived(measuredWidth > 0 ? measuredWidth : 600);

  // The name leads with the visible label, then the value and share the
  // tile draws when it has room.
  function tileName(tile: TreemapItem): string {
    const parts = [tile.label, formatValue(tile.value), tile.meta].filter((part): part is string => !!part);
    return new Intl.ListFormat(getLocale(), { type: "unit", style: "short" }).format(parts);
  }

  function handleKey(e: KeyboardEvent, id: string) {
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      onSelect?.(id);
    }
  }
</script>

{#snippet tileBody(tile: TreemapNode, node: { x0: number; y0: number }, tileWidth: number, tileHeight: number)}
  {@const large = tileWidth > 60 && tileHeight > 40}
  {@const medium = tileWidth > 40 && tileHeight > 20}
  <Group x={node.x0} y={node.y0}>
    <Rect
      width={tileWidth}
      height={tileHeight}
      rx={3}
      fill={seriesPaint(uid, tile.style)}
    />
    <!-- The fork's fixed label sizes; upstream sizes labels by tile share. -->
    {#if large}
      <Text value={tile.label} x={6} y={16} width={tileWidth - 12} truncate class="tile-label" />
      <Text value={formatValue(tile.value)} x={6} y={30} width={tileWidth - 12} truncate class="tile-value" />
      {#if tile.meta}
        <Text value={tile.meta} x={6} y={42} width={tileWidth - 12} truncate class="tile-meta" />
      {/if}
    {:else if medium}
      <Text value={tile.label} x={4} y={14} width={tileWidth - 8} truncate class="tile-label-sm" />
    {/if}
  </Group>
{/snippet}

<div class="treemap-container" bind:clientWidth={measuredWidth}>
  <Chart width={chartWidth} {height} padding={0}>
    <Layer class="treemap" title={m.usage_treemap()}>
      <SeriesPatternDefs scope={uid} styles={items.map((item) => item.style)} />
      <LayerTreemap hierarchy={root} padding={2}>
        {#snippet children({ nodes })}
          {#each nodes.filter((node) => node.depth === 1) as node, index ((node.data as TreemapNode).id)}
            {@const tile = node.data as TreemapNode}
            {@const tileWidth = node.x1 - node.x0}
            {@const tileHeight = node.y1 - node.y0}
            {@const clipId = `${uid}-tile-${index}`}
            {@const select = (tile.selectable ?? true) ? onSelect : undefined}
            {@const open = (tile.selectable ?? true) ? onOpen : undefined}
            <clipPath id={clipId}>
              <rect x={node.x0} y={node.y0} width={tileWidth} height={tileHeight} />
            </clipPath>
            {#if select}
              <!-- The name comes from <title>, not aria-label: it starts with
                   the visible label even when the tile truncates it or
                   draws it as separate text runs. -->
              <g
                class="tile selectable"
                class:dimmed={tile.dimmed}
                class:patterned={tile.style.fill !== "solid"}
                style:--tile-color={tile.style.color}
                clip-path={`url(#${clipId})`}
                tabindex="0"
                role="button"
                aria-pressed={tile.selected}
                onclick={(event) => { if (event.detail < 2 || !open) select(tile.id); }}
                ondblclick={open ? () => open(tile.id) : undefined}
                onkeydown={(event) => handleKey(event, tile.id)}
              >
                <title>{tile.title ?? tileName(tile)}</title>
                <desc>{tile.hint ?? m.usage_click_to_focus({ label: tile.label })}</desc>
                {@render tileBody(tile, node, tileWidth, tileHeight)}
              </g>
            {:else}
              <g
                class="tile"
                class:dimmed={tile.dimmed}
                class:patterned={tile.style.fill !== "solid"}
                style:--tile-color={tile.style.color}
                clip-path={`url(#${clipId})`}
              >
                <title>{tile.title ?? tileName(tile)}</title>
                {@render tileBody(tile, node, tileWidth, tileHeight)}
              </g>
            {/if}
          {/each}
        {/snippet}
      </LayerTreemap>
    </Layer>
  </Chart>
</div>

<style>
  /* The fork's tile look: exact series colors, no seams, fixed label sizes.
     Upstream's selection, dimming, and pattern fills stay. */
  .treemap-container {
    width: 100%;
    min-height: 0;
  }

  .treemap-container :global(.treemap) {
    display: block;
  }

  .treemap-container :global(.tile) {
    touch-action: manipulation;
  }

  /* On a patterned tile, a halo in the tile's color keeps labels clear of
     the pattern lines. */
  .treemap-container :global(.tile.patterned text) {
    paint-order: stroke;
    stroke: var(--tile-color);
    stroke-width: 3px;
    stroke-linejoin: round;
  }

  .treemap-container :global(.tile.dimmed) {
    opacity: 0.35;
  }

  .treemap-container :global(.tile.selectable) {
    cursor: pointer;
  }

  .treemap-container :global(.tile.selectable:hover rect) {
    opacity: 0.92;
  }

  .treemap-container :global(.tile:focus-visible) {
    outline: none;
  }

  .treemap-container :global(.tile:focus-visible rect),
  .treemap-container :global(.tile[aria-pressed="true"] rect) {
    stroke: white;
    stroke-width: 2;
  }

  .treemap-container :global(.tile-label) {
    fill: white;
    font-size: 11px;
    font-weight: 600;
    font-family: var(--font-sans);
    pointer-events: none;
  }

  .treemap-container :global(.tile-value) {
    /* White regardless of theme: drawn over saturated per-agent tile fills */
    fill: white;
    fill-opacity: 0.85;
    font-size: 11px;
    font-weight: 500;
    font-family: var(--font-mono);
    pointer-events: none;
  }

  .treemap-container :global(.tile-meta) {
    /* White regardless of theme: drawn over saturated per-agent tile fills */
    fill: white;
    fill-opacity: 0.7;
    font-size: 9px;
    font-family: var(--font-sans);
    pointer-events: none;
  }

  .treemap-container :global(.tile-label-sm) {
    fill: white;
    font-size: 9px;
    font-weight: 500;
    font-family: var(--font-sans);
    pointer-events: none;
  }
</style>

<script lang="ts">
  import { Axis, Grid } from "layerchart";
  import type { Snippet } from "svelte";

  type Ticks = number | Array<number | string>;
  type Formatter = (value: unknown) => string;

  interface Props {
    children: Snippet;
    xTicks?: Ticks;
    yTicks?: Ticks;
    formatX?: Formatter;
    formatY?: Formatter;
    /** Distance in px from the plot edge to the tick labels. Roomy charts
        raise it so the y "0" and the first x label do not meet. */
    labelGap?: number;
  }

  let {
    children,
    xTicks,
    yTicks,
    formatX,
    formatY,
    labelGap = 4,
  }: Props = $props();
</script>

<g class="large-chart-frame">
  <Grid x={false} y yTicks={yTicks} class="grid-line" />
  <Axis
    placement="left"
    ticks={yTicks}
    format={formatY}
    tickMarks={false}
    tickLength={labelGap}
    rule={false}
    classes={{ tickLabel: "y-label" }}
  />
  <Axis
    placement="bottom"
    ticks={xTicks}
    format={formatX}
    tickMarks={false}
    tickLength={labelGap}
    rule={false}
    classes={{ tickLabel: "x-label" }}
  />
  {@render children()}
</g>

<style>
  .large-chart-frame :global(.grid-line) {
    stroke: var(--border-muted);
    stroke-width: 0.5;
    stroke-dasharray: 2 2;
    stroke-opacity: 0.4;
  }

  /* layerchart 2.9 can let a later rule paint the grid lines in full text
     ink; pin them to layerchart's own faint rule color, as the fork's
     layerchart 2.4 drew them. */
  .large-chart-frame :global(.grid-line line) {
    stroke: color-mix(in oklab, var(--color-surface-content, currentColor) 10%, transparent);
  }

  .large-chart-frame :global(.y-label) {
    fill: var(--text-muted);
    font-family: var(--font-mono);
    font-size: 9px;
    font-variant-numeric: tabular-nums;
  }

  .large-chart-frame :global(.x-label) {
    fill: var(--text-muted);
    font-family: var(--font-sans);
    font-size: 9px;
  }
</style>

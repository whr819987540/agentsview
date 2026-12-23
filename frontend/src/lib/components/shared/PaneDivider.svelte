<!-- kit-ui's SplitResizeHandle, drawn as the fork's divider: a 4px bar that
     turns blue on hover, focus, and drag. kit-ui draws a 1px line and lets
     apps only place the handle, so the bar is a box around it. Layout math
     reads the bar's thickness from SPLIT_HANDLE_SIZE in
     layout/sidebar-width.ts. -->
<script lang="ts">
  import { SplitResizeHandle } from "@kenn-io/kit-ui";
  import type { ComponentProps } from "svelte";
  import { SPLIT_HANDLE_SIZE } from "../layout/sidebar-width.js";

  let { orientation = "horizontal", ...handle }: ComponentProps<typeof SplitResizeHandle> =
    $props();
</script>

<div
  class="pane-divider pane-divider--{orientation}"
  style:--pane-divider-size="{SPLIT_HANDLE_SIZE}px"
>
  <SplitResizeHandle {orientation} {...handle} />
</div>

<style>
  .pane-divider {
    position: relative;
    z-index: 1;
    display: flex;
    flex: none;
    justify-content: center;
    background: var(--border-muted);
  }

  .pane-divider--horizontal {
    width: var(--pane-divider-size);
  }

  .pane-divider--vertical {
    flex-direction: column;
    height: var(--pane-divider-size);
  }

  /* Covers kit-ui's own line, which has its own hover color. */
  .pane-divider::after {
    content: "";
    position: absolute;
    inset: 0;
    z-index: 2;
    background: inherit;
    pointer-events: none;
  }

  .pane-divider:hover,
  .pane-divider:has(:global(:focus-visible)),
  .pane-divider:has(:global(.kit-split-resize-handle--dragging)) {
    background: var(--accent-blue);
  }
</style>

<script lang="ts">
  import { showFlash } from "@kenn-io/kit-ui";
  import type { DbSessionContinuationNode } from "../../api/generated/index.js";
  import { m } from "../../i18n/index.js";
  import { CornerDownRightIcon } from "../../icons.js";
  import { router } from "../../stores/router.svelte.js";
  import { sessionContinuations } from "../../stores/sessionContinuations.svelte.js";
  import { agentColor, agentLabel } from "../../utils/agents.js";
  import { previewMessage } from "../../utils/messages.js";

  interface Props {
    position: "top" | "bottom";
    sessionId: string;
    previous?: DbSessionContinuationNode | null;
    /** The link to `previous` is stored but inactive: a sync gave this
     *  session its own parent or made it a subagent. */
    inactive?: boolean;
    next?: DbSessionContinuationNode[];
    editable?: boolean;
  }

  let {
    position,
    sessionId,
    previous = null,
    inactive = false,
    next = [],
    editable = false,
  }: Props = $props();

  let unlinking = $state(false);

  function nodeTitle(node: DbSessionContinuationNode): string {
    const name = (node.display_name ?? "").trim();
    if (name) return name;
    const preview = previewMessage(node.first_message ?? "").text;
    if (preview) return preview;
    return node.id || m.continuation_picker_untitled();
  }

  function openSession(
    event: MouseEvent & { currentTarget: HTMLAnchorElement },
    targetId: string,
  ) {
    event.stopPropagation();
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
    router.navigateToSession(targetId);
  }

  async function handleUnlink(event: MouseEvent) {
    event.stopPropagation();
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

{#if position === "top" && previous}
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <div
    class="logical-continuation-banner"
    class:inactive
    data-position="top"
    onclick={(e) => e.stopPropagation()}
  >
    <span class="banner-icon" aria-hidden="true">
      <CornerDownRightIcon size="12" strokeWidth="2.2" />
    </span>
    <span class="banner-label">
      {inactive
        ? m.continuation_banner_inactive({ title: nodeTitle(previous) })
        : m.continuation_banner_from({ title: nodeTitle(previous) })}
    </span>
    <span
      class="banner-agent"
      style:color={agentColor(previous.agent)}
      title={agentLabel(previous.agent, previous.agent_label)}
    >
      {agentLabel(previous.agent, previous.agent_label)}
    </span>
    {#if previous.deleted_at}
      <span class="banner-trashed">{m.continuation_banner_trashed()}</span>
    {/if}
    <a
      class="banner-link"
      href={router.buildSessionHref(previous.id)}
      onclick={(e) => openSession(e, previous.id)}
    >
      {m.continuation_banner_open()}
    </a>
    {#if editable}
      <button
        type="button"
        class="banner-unlink"
        disabled={unlinking}
        onclick={handleUnlink}
      >
        {m.continuation_banner_unlink()}
      </button>
    {/if}
  </div>
{:else if position === "bottom" && next.length > 0}
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <div
    class="logical-continuation-banner"
    data-position="bottom"
    onclick={(e) => e.stopPropagation()}
  >
    <span class="banner-icon" aria-hidden="true">
      <CornerDownRightIcon size="12" strokeWidth="2.2" />
    </span>
    <span class="banner-heading">{m.continuation_banner_next_label()}</span>
    <span class="banner-next-list">
      {#each next as child (child.id)}
        <a
          class="banner-next-item"
          href={router.buildSessionHref(child.id)}
          onclick={(e) => openSession(e, child.id)}
        >
          <span class="banner-next-title">{nodeTitle(child)}</span>
          <span
            class="banner-agent"
            style:color={agentColor(child.agent)}
            title={agentLabel(child.agent, child.agent_label)}
          >
            {agentLabel(child.agent, child.agent_label)}
          </span>
          {#if child.deleted_at}
            <span class="banner-trashed">{m.continuation_banner_trashed()}</span>
          {/if}
        </a>
      {/each}
    </span>
  </div>
{/if}

<style>
  .logical-continuation-banner {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 6px;
    margin: 6px 12px;
    padding: 6px 10px;
    border-left: 3px solid
      color-mix(in srgb, var(--accent-teal) 60%, transparent);
    border-start-start-radius: 0;
    border-end-start-radius: 0;
    background: color-mix(in srgb, var(--accent-teal) 7%, transparent);
    color: var(--text-secondary);
    font-size: 12px;
  }

  .logical-continuation-banner.inactive {
    border-left-color: var(--border-default);
    background: var(--bg-surface-hover);
  }

  .logical-continuation-banner.inactive .banner-icon,
  .logical-continuation-banner.inactive .banner-label {
    color: var(--text-muted);
  }

  .banner-icon {
    display: inline-flex;
    align-self: center;
    color: var(--accent-teal-ink, var(--accent-teal));
  }

  .banner-label {
    color: var(--text-primary);
    font-weight: 500;
  }

  .banner-heading {
    color: var(--text-secondary);
    font-weight: 500;
  }

  .banner-agent {
    font-size: 9px;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.02em;
  }

  .banner-trashed {
    padding: 0 4px;
    border-radius: var(--radius-xs, 4px);
    background: var(--bg-surface-hover);
    color: var(--text-muted);
    font-size: 10px;
  }

  .banner-link {
    color: var(--accent-teal-ink, var(--accent-teal));
    font-weight: 500;
    text-decoration: none;
  }

  .banner-link:hover {
    text-decoration: underline;
  }

  .banner-unlink {
    margin-left: auto;
    padding: 1px 6px;
    border-radius: var(--radius-xs, 4px);
    color: var(--text-muted);
    font-size: 11px;
    cursor: pointer;
  }

  .banner-unlink:hover:not(:disabled) {
    background: var(--bg-surface-hover);
    color: var(--text-primary);
  }

  .banner-unlink:disabled {
    opacity: var(--opacity-disabled);
    cursor: default;
  }

  .banner-next-list {
    display: inline-flex;
    flex-wrap: wrap;
    gap: 6px;
    align-items: center;
  }

  .banner-next-item {
    display: inline-flex;
    align-items: baseline;
    gap: var(--space-2);
    padding: 1px 6px;
    border: 1px solid color-mix(in srgb, var(--accent-teal) 28%, transparent);
    border-radius: var(--radius-sm);
    background: var(--bg-surface);
    color: var(--accent-teal-ink, var(--accent-teal));
    text-decoration: none;
    max-width: 280px;
  }

  .banner-next-item:hover {
    background: var(--bg-surface-hover);
    text-decoration: underline;
  }

  .banner-next-title {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-weight: 500;
  }
</style>

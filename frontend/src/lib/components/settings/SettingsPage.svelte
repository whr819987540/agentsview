<script lang="ts">
  import {
    Button,
    SearchInput,
    SettingsLayout,
    SettingsSection,
    type SettingsCategory,
  } from "@kenn-io/kit-ui";
  import { onMount } from "svelte";
  import { settings } from "../../stores/settings.svelte.js";
  import { sync } from "../../stores/sync.svelte.js";
  import { ui } from "../../stores/ui.svelte.js";
  import { router } from "../../stores/router.svelte.js";
  import AuthPrompt from "./AuthPrompt.svelte";
  import { isRemoteConnection } from "../../api/runtime.js";
  import { remoteChange } from "../../stores/remoteChange.svelte.js";
  import { m } from "../../i18n/index.js";
  import AppearanceSettings from "./AppearanceSettings.svelte";
  import AgentDirSettings from "./AgentDirSettings.svelte";
  import SyncSettings from "./SyncSettings.svelte";
  import DateRangeSettings from "./DateRangeSettings.svelte";
  import TerminalSettings from "./TerminalSettings.svelte";
  import CurationTransferSettings from "./CurationTransferSettings.svelte";
  import EmbeddingsSettings from "./EmbeddingsSettings.svelte";
  import RecallSettings from "./RecallSettings.svelte";
  import PrivacyStorageSettings from "./PrivacyStorageSettings.svelte";
  import GithubSettings from "./GithubSettings.svelte";
  import LanguageSettings from "./LanguageSettings.svelte";
  import RemoteSettings from "./RemoteSettings.svelte";
  import LoadError from "../shared/LoadError.svelte";
  import LoadingState from "../shared/LoadingState.svelte";
  import {
    movedSettingsPanels,
    settingsPanels,
    type SettingsPanelId,
  } from "./settingsPanels.js";

  // Panels that came from upstream lay their rows out on one label column;
  // the fork's own panels keep a label on the left and its control on the right.
  const GRID_PANELS: ReadonlySet<SettingsPanelId> = new Set([
    "sync",
    "tool-result-images",
    "recall",
  ]);

  let terminal: TerminalSettings | undefined = $state();
  let active = $derived(movedSettingsPanels.get(router.params.panel ?? "") ?? router.params.panel ?? "appearance");
  let searchQuery = $state("");
  let pageElement: HTMLElement;
  const panels = $derived(settingsPanels());

  function normalizeSearchText(value: string): string {
    return value
      .normalize("NFD")
      .replace(/[\u0300-\u036f]/g, "")
      .toLowerCase();
  }

  const categories: SettingsCategory[] = $derived.by(() => {
    const query = normalizeSearchText(searchQuery.trim());
    return panels
      .filter(
        (panel) =>
          query === "" ||
          normalizeSearchText(
            `${panel.label} ${panel.title} ${panel.group} ${panel.description} ${panel.keywords}`,
          ).includes(query),
      )
      .map((panel) => ({
        id: panel.id,
        label: panel.label,
        group: panel.group,
        summary: panel.description,
      }));
  });
  const layoutCategories: SettingsCategory[] = $derived.by(() => {
    if (categories.length > 0) return categories;
    const activePanel = panels.find((panel) => panel.id === active);
    return activePanel
      ? [{
          id: activePanel.id,
          label: activePanel.label,
          group: activePanel.group,
          summary: activePanel.description,
        }]
      : [];
  });
  const displayedActive = $derived(
    categories.some((category) => category.id === active)
      ? active
      : (categories[0]?.id ?? active),
  );
  const noSearchResults = $derived(
    searchQuery.trim() !== "" && categories.length === 0,
  );
  const searchStatus = $derived.by(() => {
    if (searchQuery.trim() === "") return "";
    if (noSearchResults) return m.settings_search_empty();
    const activePanel = panels.find((panel) => panel.id === displayedActive);
    return activePanel
      ? m.settings_search_result({ category: activePanel.label })
      : "";
  });

  $effect(() => {
    void displayedActive;
    const scroller = pageElement?.querySelector<HTMLElement>(
      ".kit-settings__scroll",
    );
    if (scroller) scroller.scrollTop = 0;
  });

  onMount(() => void settings.load());
</script>

<div
  class="settings-page"
  class:settings-no-results={noSearchResults}
  bind:this={pageElement}
>
  {#if settings.loading || !settings.loaded || settings.needsAuth || settings.error}
    <div class="settings-standalone">
      <div class="settings-header">
        <h2 class="settings-title">{m.settings_title()}</h2>
      </div>

      {#if settings.error}
        <div class="settings-error">
          <LoadError message={settings.error} onRetry={() => void settings.load()} />
          {#if isRemoteConnection()}
            <button
              class="auth-disconnect"
              disabled={remoteChange.pending}
              onclick={remoteChange.reset}
            >
              {m.app_auth_disconnect_reset()}
            </button>
          {/if}
        </div>
      {:else if settings.loading || !settings.loaded}
        <LoadingState label={m.settings_loading()} />
      {:else if settings.needsAuth}
        <div class="auth-prompt">
          <AuthPrompt />
        </div>
      {/if}
    </div>
  {:else}
    <SettingsLayout categories={layoutCategories} bind:active={() => active, (value) => router.replaceParams({ ...router.params, panel: value })} title={m.settings_title()}>
      {#snippet sidebarHeader()}
        <SearchInput
          bind:value={searchQuery}
          placeholder={m.settings_search_placeholder()}
          ariaLabel={m.settings_search_aria()}
          clearLabel={m.settings_search_clear()}
          size="sm"
          block
        />
        <p
          class="settings-search-status"
          class:settings-search-empty={noSearchResults}
          role="status"
          aria-live="polite"
          aria-atomic="true"
        >
          {searchStatus}
        </p>
      {/snippet}
      {#snippet panel(activeId)}
        {#each panels as meta (meta.id)}
          <div
            class="settings-panel"
            class:settings-grid={GRID_PANELS.has(meta.id)}
            hidden={meta.id !== activeId}
          >
            <SettingsSection title={meta.title} description={meta.description}>
              {#if meta.id === "appearance"}
                <AppearanceSettings />
              {:else if meta.id === "general"}
                <div class="panel-stack">
                  <LanguageSettings beforeChange={() => terminal?.handOffDraft()} />
                  <DateRangeSettings />
                  <TerminalSettings bind:this={terminal} />
                </div>
              {:else if meta.id === "agent-directories"}
                <AgentDirSettings />
              {:else if meta.id === "sync"}
                <SyncSettings />
              {:else if meta.id === "tool-result-images"}
                <PrivacyStorageSettings />
              {:else if meta.id === "worktree-mappings"}
                <Button
                  label={m.settings_worktree_moved_link()}
                  onclick={() => router.navigate("data", { view: "rules" })}
                />
              {:else if meta.id === "embeddings"}
                <EmbeddingsSettings />
              {:else if meta.id === "recall"}
                <RecallSettings />
              {:else if meta.id === "curation-transfer"}
                <CurationTransferSettings />
              {:else if meta.id === "github"}
                <GithubSettings />
              {:else if meta.id === "remote-access"}
                <RemoteSettings />
              {/if}
            </SettingsSection>
          </div>
        {/each}
      {/snippet}
      {#snippet footer()}
        {#if !sync.archiveOnly}
        <Button
          onclick={() => {
            if (!sync.readOnly) ui.activeModal = "resync";
          }}
          disabled={sync.readOnly}
          title={sync.readOnly
            ? m.settings_resync_title_unavailable()
            : m.resync_title()}
        >
          {m.resync_title()}
        </Button>
        <span class="settings-actions-hint">
          {sync.readOnly
            ? m.settings_resync_unavailable_hint()
            : m.settings_resync_hint()}
        </span>
        {/if}
      {/snippet}
    </SettingsLayout>
  {/if}
</div>

<style>
  .settings-page {
    display: flex;
    flex: 1 1 auto;
    min-height: 0;
    width: 100%;
  }

  .settings-standalone {
    width: 100%;
    max-width: 640px;
    max-height: 100%;
    min-height: 0;
    margin: 0 auto;
    padding: 24px 20px 48px;
    overflow-y: auto;
  }

  .settings-header {
    margin-bottom: 20px;
  }

  .settings-title {
    font-size: 18px;
    font-weight: 600;
    color: var(--text-primary);
    margin: 0;
  }

  .settings-panel[hidden] {
    display: none;
  }

  .panel-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-5);
  }

  /* The row grid of upstream's panels: a label column, then the control.
     The panels keep their own markup, and rows with a single child
     (checkboxes, notes) span both columns. */
  .settings-grid {
    --setting-label-width: 222px;
  }

  .settings-grid :global(.setting-row:not(.column)) {
    display: grid;
    grid-template-columns: var(--setting-label-width) minmax(0, 1fr);
    align-items: center;
    justify-items: start;
    gap: 12px;
  }

  .settings-grid :global(.setting-row:not(.column) > :only-child) {
    grid-column: 1 / -1;
  }

  /* Long translated labels wrap inside the label column instead of running
     under the control. */
  .settings-grid :global(.setting-row:not(.column) > .setting-label) {
    font-size: 12px;
    font-weight: 500;
    color: var(--text-secondary);
    white-space: normal;
    overflow-wrap: anywhere;
  }

  /* Phones: one column, label above control, and option rows let their
     segmented controls take the full width. */
  @media (max-width: 640px) {
    .settings-grid :global(.setting-row:not(.column)) {
      grid-template-columns: minmax(0, 1fr);
      gap: var(--space-2);
    }

    .settings-grid :global(.setting-row.option-row) {
      justify-items: stretch;
    }

    .settings-grid :global(.setting-row.option-row > .setting-label) {
      justify-self: start;
    }
  }

  /* Reserve the scrollbar's width up front so the centered panel does not
     shift when switching to a panel tall enough to scroll. */
  .settings-page :global(.kit-settings__scroll) {
    scrollbar-gutter: stable;
  }

  /* kit-ui e5a51a6 marks the current category with primary ink on a
     neutral fill. The fork's settings page keeps the blue current item it
     had with kit-ui ceff715. The extra classes outrank kit-ui's dark-theme
     rule for the same item. */
  .settings-page :global(.kit-settings .kit-settings__nav-item.kit-settings__nav-item--active),
  .settings-page :global(.kit-settings .kit-settings__nav-item.kit-settings__nav-item--active:hover) {
    background: var(--bg-inset);
    color: var(--accent-blue);
  }

  /* kit-ui e5a51a6 swaps the sidebar's and panel's native scrollbars for
     hover-only overlay tracks. The fork keeps the app's thin native
     scrollbars here. */
  .settings-page :global([data-kit-overlay-scroll-viewport]) {
    scrollbar-width: auto;
  }

  .settings-page :global([data-kit-overlay-scroll-viewport]::-webkit-scrollbar) {
    display: block;
    width: 6px;
    height: 6px;
  }

  .settings-page :global(.kit-scrollbar) {
    display: none;
  }

  .settings-page.settings-no-results :global(.kit-settings__nav),
  .settings-page.settings-no-results :global(.kit-settings__panel) {
    display: none;
  }

  .settings-search-status,
  .settings-search-empty {
    margin: 0;
    color: var(--text-muted);
    font-size: var(--font-size-sm);
  }

  .settings-error {
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: 8px;
  }

  .settings-error .auth-disconnect {
    align-self: flex-start;
  }

  .settings-actions-hint {
    font-size: 11px;
    color: var(--text-muted);
  }

  .auth-prompt {
    text-align: center;
    padding: 40px 20px;
  }

  .auth-prompt :global(h2) {
    font-size: 16px;
  }

  .auth-disconnect {
    margin-top: 12px;
    background: none;
    border: none;
    color: var(--text-muted);
    font-size: 12px;
    cursor: pointer;
    text-decoration: underline;
  }

  .auth-disconnect:disabled {
    opacity: var(--opacity-disabled);
    cursor: default;
  }

  .auth-disconnect:hover:not(:disabled) {
    color: var(--text-secondary);
  }
</style>

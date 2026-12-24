<script lang="ts">
  import { m } from "../../i18n/index.js";
  import {
    FitStages,
    KbdBadge,
    MEDIA,
    Spinner,
    TopBar,
    type TopBarTab,
  } from "@kenn-io/kit-ui";
  import { tick } from "svelte";
  import { MediaQuery } from "svelte/reactivity";
  import {
    AlignJustifyIcon,
    ArrowDownIcon,
    ArrowDownWideNarrowIcon,
    ArrowUpNarrowWideIcon,
    CheckIcon,
    CircleQuestionMarkIcon,
    CloudUploadIcon,
    CopyIcon,
    DatabaseBackupIcon,
    DownloadIcon,
    FunnelIcon,
    GlobeIcon,
    LinkIcon,
    ListCollapseIcon,
    LockIcon,
    LogsIcon,
    LayoutListIcon,
    MenuIcon,
    MoonIcon,
    MoreHorizontalIcon,
    SearchIcon,
    SettingsIcon,
    SunIcon,
    UploadIcon,
  } from "../../icons.js";
  import {
    ui,
    ALL_BLOCK_TYPES,
    type BlockType,
  } from "../../stores/ui.svelte.js";
  import { sessions } from "../../stores/sessions.svelte.js";
  import { sync } from "../../stores/sync.svelte.js";
  import { router, type Route } from "../../stores/router.svelte.js";
  import { getMarkdownExportUrl } from "../../api/client.js";
  import { exportActiveSession } from "../../utils/session-export.js";
  import { copyToClipboard } from "../../utils/clipboard.js";
  import { reportTelemetry } from "../../utils/telemetry.js";
  import ProjectTypeahead from "./ProjectTypeahead.svelte";
  import ImportModal from "../import/ImportModal.svelte";
  import { browserSync, browserSyncPlatforms } from "../../stores/browserSync.svelte.js";

  const isMac = navigator.platform.toUpperCase().includes("MAC");
  const modKey = isMac ? "⌘" : "Ctrl";

  const syncingLabel = $derived(
    m.header_actions_import_syncing({ service: browserSyncPlatforms[browserSync.provider].service }),
  );
  let showBlockFilter = $state(false);
  let showExportMenu = $state(false);
  let showPublishMenu = $state(false);
  let showOverflow = $state(false);
  let copiedMarkdownLink = $state<"all" | "visible" | null>(null);
  let copiedMarkdownLinkTimer:
    | ReturnType<typeof setTimeout>
    | undefined;
  let filterBtnRef: HTMLButtonElement | undefined =
    $state(undefined);
  let filterDropRef: HTMLDivElement | undefined =
    $state(undefined);
  let exportBtnRef: HTMLButtonElement | undefined =
    $state(undefined);
  let exportDropRef: HTMLDivElement | undefined =
    $state(undefined);
  let publishBtnRef: HTMLButtonElement | undefined =
    $state(undefined);
  let publishDropRef: HTMLDivElement | undefined =
    $state(undefined);
  let overflowBtnRef: HTMLButtonElement | undefined =
    $state(undefined);
  let overflowDropRef: HTMLDivElement | undefined =
    $state(undefined);

  /** True while TopBar has collapsed the nav tabs into its dropdown —
   * side-region snippets read it to drop their labels. */
  let navCollapsed = $state(false);

  /** On a phone, and on a touch screen that uses the mobile layout, the bar
   * keeps one row: menu button, nav dropdown, Search, Sync, and More
   * actions. Everything else moves into More actions. The style block's
   * phone query matches this one. */
  const phone = new MediaQuery(`${MEDIA.compact}, ${MEDIA.medium} and (pointer: coarse)`);

  /** The wide search field's FitStages stage. */
  let searchStage = $state(0);

  // The control that has the keyboard focus, or had it when CSS hid it. The
  // browser takes the focus from a hidden control, often before the phone
  // query reports the new width, and then the active element is the body.
  let lastFocused: HTMLElement | null = null;

  /** False for a control that left the DOM or that CSS hides. */
  function isShown(control: HTMLElement): boolean {
    return control.getClientRects().length > 0;
  }

  function trackFocus(event: FocusEvent) {
    if (!(event.target instanceof HTMLElement)) return;
    if (event.type === "focusin") lastFocused = event.target;
    // The reader left a control that is still there.
    else if (event.relatedTarget === null && isShown(event.target)) lastFocused = null;
  }

  // Crossing the phone width, or the wide field changing stage, replaces or
  // hides header controls. Hand keyboard focus to the control that stands in
  // for the one that had it.
  $effect.pre(() => {
    void phone.current;
    void searchStage;
    const active = document.activeElement;
    const focused = active === document.body ? lastFocused : active;
    // A control that already left the DOM lost the focus before this change,
    // for example a menu row whose menu closed.
    if (!(focused instanceof HTMLElement) || !focused.isConnected) return;
    let standIn: string;
    if (focused.matches(".search-hint")) standIn = "header .search-hint";
    else if (focused.matches(".header-home, .header-btn, .import-btn, .pill, .overflow-item")) {
      standIn = ".overflow-btn";
    } else return;
    void tick().then(() => {
      if (isShown(focused)) return;
      // With an open session the wide bar keeps More actions, hidden by CSS.
      for (const selector of [standIn, ".header-home"]) {
        const next = document.querySelector<HTMLElement>(selector);
        if (next && isShown(next)) return next.focus();
      }
    });
  });

  const moreActionsLabel = $derived(
    phone.current && browserSync.running
      ? m.header_actions_more_actions_status({ status: syncingLabel })
      : m.header_actions_more_actions(),
  );

  const NAV_ROUTES = [
    "sessions",
    "usage",
    "activity",
    "trends",
    "recall",
    "pinned",
    "quality",
    "trash",
    "recent-edits",
    "data",
  ] as const;

  const tabs: TopBarTab[] = $derived([
    { id: "sessions", label: m.nav_sessions() },
    { id: "usage", label: m.nav_usage() },
    { id: "activity", label: m.nav_activity() },
    { id: "trends", label: m.nav_trends() },
    { id: "recall", label: m.nav_recall() },
    { id: "pinned", label: m.nav_pinned() },
    { id: "quality", label: m.nav_quality() },
    { id: "trash", label: m.nav_trash() },
    { id: "recent-edits", label: m.nav_recent_edits() },
    { id: "data", label: m.nav_data() },
  ]);

  const activeTab = $derived(
    (NAV_ROUTES as readonly string[]).includes(router.route)
      ? router.route
      : "",
  );

  const BLOCK_LABELS: Record<BlockType, () => string> = {
    user: m.header_transcript_blocks_user,
    assistant: m.header_transcript_blocks_assistant,
    thinking: m.header_transcript_blocks_thinking,
    tool: m.header_transcript_blocks_tool,
    code: m.header_transcript_blocks_code,
    system: m.header_transcript_blocks_system,
    hook: m.header_transcript_blocks_hook,
  };

  const BLOCK_COLORS: Record<BlockType, string> = {
    user: "var(--accent-blue)",
    assistant: "var(--accent-purple)",
    thinking: "var(--accent-purple)",
    tool: "var(--accent-amber)",
    code: "var(--text-muted)",
    system: "var(--text-muted)",
    hook: "var(--text-muted)",
  };

  async function copyMarkdownLink(visible = false) {
    if (!sessions.activeSessionId) return;
    // A host app sets this only for a daemon running on this computer.
    const hostOrigin = (window as Window & { __EMBED_HOST_LOCAL_ORIGIN__?: unknown })
      .__EMBED_HOST_LOCAL_ORIGIN__;
    const url = new URL(
      visible
        ? getMarkdownExportUrl(sessions.activeSessionId, undefined, ui.hiddenBlocks, true)
        : getMarkdownExportUrl(sessions.activeSessionId),
      typeof hostOrigin === "string" && hostOrigin ? hostOrigin : window.location.origin,
    ).toString();
    const ok = await copyToClipboard(url);
    if (!ok) return;
    reportTelemetry("export_run", { format: "markdown_link" });
    copiedMarkdownLink = visible ? "visible" : "all";
    clearTimeout(copiedMarkdownLinkTimer);
    copiedMarkdownLinkTimer = setTimeout(() => {
      copiedMarkdownLink = null;
    }, 1500);
    showExportMenu = false;
    showOverflow = false;
  }

  async function handleCopySourceFilePath() {
    const filePath = sessions.activeSession?.file_path;
    if (!filePath) return;
    const ok = await copyToClipboard(filePath);
    if (!ok) return;
    showExportMenu = false;
    showOverflow = false;
  }

  function openPublish(secret: boolean) {
    const id = sessions.activeSessionId;
    if (!id) return;
    ui.publishSecret = secret;
    ui.setPublishTarget({ kind: "session", id });
    ui.activeModal = "publish";
    showPublishMenu = false;
    showOverflow = false;
  }

  function openCommandPalette() {
    ui.activeModal = "commandPalette";
  }

  const hasActiveSession = $derived(
    sessions.activeSessionId !== null,
  );
  // HTML export, the Markdown link, and publishing read the session through
  // endpoints that skip trashed sessions, so a trashed one offers none.
  const activeSessionTrashed = $derived(sessions.activeSessionTrashed === true);
  const activeSessionFilePath = $derived(
    sessions.activeSession?.file_path ?? "",
  );

  // main.ts marks <html> when a host app embeds the page.
  const hosted = document.documentElement.hasAttribute("data-kit-host");

  // Close block filter dropdown on outside click
  $effect(() => {
    if (!showBlockFilter) return;
    function onClickOutside(e: MouseEvent) {
      const target = e.target as Node;
      if (
        filterBtnRef?.contains(target) ||
        filterDropRef?.contains(target)
      )
        return;
      showBlockFilter = false;
    }
    document.addEventListener("click", onClickOutside, true);
    return () =>
      document.removeEventListener(
        "click",
        onClickOutside,
        true,
      );
  });

  // Close export menu on outside click
  $effect(() => {
    if (!showExportMenu) return;
    function onClickOutside(e: MouseEvent) {
      const target = e.target as Node;
      if (
        exportBtnRef?.contains(target) ||
        exportDropRef?.contains(target)
      )
        return;
      showExportMenu = false;
    }
    document.addEventListener("click", onClickOutside, true);
    return () =>
      document.removeEventListener(
        "click",
        onClickOutside,
        true,
      );
  });

  // Close publish menu on outside click
  $effect(() => {
    if (!showPublishMenu) return;
    function onClickOutside(e: MouseEvent) {
      const target = e.target as Node;
      if (
        publishBtnRef?.contains(target) ||
        publishDropRef?.contains(target)
      )
        return;
      showPublishMenu = false;
    }
    document.addEventListener("click", onClickOutside, true);
    return () =>
      document.removeEventListener(
        "click",
        onClickOutside,
        true,
      );
  });

  // Close overflow dropdown on outside click
  $effect(() => {
    if (!showOverflow) return;
    function onClickOutside(e: MouseEvent) {
      const target = e.target as Node;
      if (
        overflowBtnRef?.contains(target) ||
        overflowDropRef?.contains(target)
      )
        return;
      showOverflow = false;
    }
    document.addEventListener("click", onClickOutside, true);
    return () =>
      document.removeEventListener(
        "click",
        onClickOutside,
        true,
      );
  });
</script>

{#snippet logo(size: number)}
  <svg class="header-logo" width={size} height={size} viewBox="0 0 32 32" aria-hidden="true">
    <rect width="32" height="32" rx="6" fill="var(--accent-blue, #3b82f6)"/>
    <rect x="13" y="10" width="6" height="16" rx="2" fill="var(--bg-surface, #fff)"/>
    <rect x="11" y="5" width="10" height="7" rx="2" fill="var(--bg-surface, #fff)"/>
    <circle cx="18" cy="8.5" r="2" fill="var(--accent-blue, #3b82f6)"/>
    <circle cx="18" cy="8.5" r="1" fill="#1d4ed8"/>
  </svg>
{/snippet}

{#snippet messageLayoutIcon(size: string)}
  {#if ui.messageLayout === "default"}
    <LayoutListIcon {size} strokeWidth="2" aria-hidden="true" />
  {:else if ui.messageLayout === "compact"}
    <ListCollapseIcon {size} strokeWidth="2" aria-hidden="true" />
  {:else if ui.messageLayout === "stream"}
    <LogsIcon {size} strokeWidth="2" aria-hidden="true" />
  {:else}
    <AlignJustifyIcon {size} strokeWidth="2" aria-hidden="true" />
  {/if}
{/snippet}

{#snippet searchField()}
  <button
    class="search-hint"
    onclick={openCommandPalette}
    title={m.nav_search_sessions_shortcut({ shortcut: `${modKey} K` })}
  >
    <SearchIcon size="12" strokeWidth="2" aria-hidden="true" />
    <span class="search-hint-text">{m.nav_search_sessions()}</span>
    <KbdBadge keys={[modKey, "K"]} joiner="compact" />
  </button>
{/snippet}

{#snippet searchIconOnly()}
  <button
    class="search-hint search-hint--icon"
    onclick={openCommandPalette}
    title={m.nav_search_sessions_shortcut({ shortcut: `${modKey} K` })}
    aria-label={m.nav_search_sessions()}
  >
    <SearchIcon size="12" strokeWidth="2" aria-hidden="true" />
  </button>
{/snippet}

{#snippet searchRegion()}
  <FitStages
    class="search-fit"
    stages={[searchField, searchIconOnly]}
    bind:stage={searchStage}
  />
{/snippet}

{#snippet blockFilterMenu()}
  <div class="block-filter-dropdown kit-popover-card" bind:this={filterDropRef}>
    <div class="block-filter-title">{m.header_transcript_visibility()}</div>
    {#each ALL_BLOCK_TYPES as bt}
      {@const visible = ui.isBlockVisible(bt)}
      <button
        class="block-filter-item"
        class:active={visible}
        onclick={() => ui.toggleBlock(bt)}
      >
        <span
          class="block-filter-dot"
          style:background={visible ? BLOCK_COLORS[bt] : "var(--border-muted)"}
        ></span>
        <span class="block-filter-label">{BLOCK_LABELS[bt]()}</span>
        <span class="block-filter-check" class:on={visible}>
          {#if visible}
            <CheckIcon size="10" strokeWidth="2.4" aria-hidden="true" />
          {/if}
        </span>
      </button>
    {/each}
    {#if ui.hasBlockFilters}
      <button
        class="block-filter-reset"
        onclick={() => ui.showAllBlocks()}
      >
        {m.header_transcript_show_all()}
      </button>
    {/if}
  </div>
{/snippet}

{#snippet markdownLinkItems()}
  {#each [
    { visible: false, copied: copiedMarkdownLink === "all", label: m.header_actions_copy_markdown_link() },
    { visible: true, copied: copiedMarkdownLink === "visible", label: m.header_actions_copy_markdown_link_visible() },
  ] as link (link.visible)}
    <button
      class="overflow-item"
      onclick={() => copyMarkdownLink(link.visible)}
    >
      {#if link.copied}
        <CheckIcon size="13" strokeWidth="2.4" aria-hidden="true" />
      {:else}
        <LinkIcon size="13" strokeWidth="2" aria-hidden="true" />
      {/if}
      <span>{link.copied ? m.header_actions_copied_markdown_link() : link.label}</span>
    </button>
  {/each}
{/snippet}

<!-- The transcript strip, Follow latest, and the sort order, as menu rows. -->
{#snippet transcriptItems()}
  {#each [
    { mode: "normal" as const, label: m.header_transcript_normal_label() },
    { mode: "focused" as const, label: m.header_transcript_focused_label() },
  ] as item (item.mode)}
    <button
      class="overflow-item"
      aria-pressed={ui.transcriptMode === item.mode}
      onclick={() => { ui.setTranscriptMode(item.mode); showOverflow = false; }}
    >
      <span class="overflow-check">
        {#if ui.transcriptMode === item.mode}
          <CheckIcon size="13" strokeWidth="2.4" aria-hidden="true" />
        {/if}
      </span>
      <span>{item.label}</span>
    </button>
  {/each}
  <button
    class="overflow-item"
    onclick={() => { showOverflow = false; showBlockFilter = true; }}
  >
    <FunnelIcon size="13" strokeWidth="2" aria-hidden="true" />
    <span>{m.header_transcript_filter_label()}</span>
    {#if ui.hasBlockFilters}
      <span class="overflow-count">{ui.hiddenBlockCount}</span>
    {/if}
  </button>
  <button
    class="overflow-item"
    aria-pressed={ui.followLatest}
    onclick={() => { ui.toggleFollowLatest(); showOverflow = false; }}
  >
    {#if ui.followLatest}
      <CheckIcon size="13" strokeWidth="2.4" aria-hidden="true" />
    {:else}
      <ArrowDownIcon size="13" strokeWidth="2" aria-hidden="true" />
    {/if}
    <span>{m.header_actions_follow_latest()}</span>
  </button>
  <button
    class="overflow-item"
    onclick={() => { ui.toggleSort(); showOverflow = false; }}
  >
    {#if ui.sortNewestFirst}
      <ArrowDownWideNarrowIcon size="13" strokeWidth="2" aria-hidden="true" />
    {:else}
      <ArrowUpNarrowWideIcon size="13" strokeWidth="2" aria-hidden="true" />
    {/if}
    <span>{m.header_actions_toggle_sort()}</span>
  </button>
{/snippet}

<!-- The bar's Import, Home, Theme, Settings, and shortcuts, as menu rows. -->
{#snippet appItems()}
  {#if hasActiveSession}
    <div class="overflow-separator" role="separator"></div>
  {/if}
  <button
    class="overflow-item"
    disabled={sync.readOnly || sync.archiveOnly}
    onclick={() => { showOverflow = false; ui.openImport(); }}
  >
    <DownloadIcon size="13" strokeWidth="2" aria-hidden="true" />
    <span>{sync.archiveOnly
      ? m.header_actions_import_archive_only()
      : sync.readOnly
      ? m.header_actions_import_unavailable()
      : m.header_actions_import_conversations()}</span>
  </button>
  <button
    class="overflow-item"
    onclick={() => { showOverflow = false; router.navigate("sessions"); }}
  >
    {@render logo(13)}
    <span>{m.nav_home()}</span>
  </button>
  <button
    class="overflow-item"
    onclick={() => { showOverflow = false; ui.toggleTheme(); }}
  >
    {#if ui.theme === "light"}
      <MoonIcon size="13" strokeWidth="2" aria-hidden="true" />
    {:else}
      <SunIcon size="13" strokeWidth="2" aria-hidden="true" />
    {/if}
    <span>{m.header_actions_toggle_theme()}</span>
  </button>
  <button
    class="overflow-item"
    onclick={() => { showOverflow = false; router.navigate("settings"); }}
  >
    <SettingsIcon size="13" strokeWidth="2" aria-hidden="true" />
    <span>{m.header_actions_settings()}</span>
  </button>
  <button
    class="overflow-item"
    onclick={() => { showOverflow = false; ui.activeModal = "shortcuts"; }}
  >
    <CircleQuestionMarkIcon size="13" strokeWidth="2" aria-hidden="true" />
    <span>{m.header_actions_keyboard_shortcuts()}</span>
  </button>
{/snippet}

<!-- More actions. The desktop bar shows it only beside an open session's
     controls at narrow widths; on a phone it is always there and also holds
     what the one-row bar has no room for. -->
{#snippet moreActions()}
  <div class="overflow-wrap">
    <button
      class="header-btn overflow-btn"
      bind:this={overflowBtnRef}
      onclick={() => {
        showOverflow = !showOverflow;
        showBlockFilter = false;
      }}
      title={moreActionsLabel}
      aria-label={moreActionsLabel}
      aria-expanded={showOverflow}
    >
      {#if phone.current && browserSync.running}
        <span class="overflow-progress" aria-hidden="true">
          <span class="sync-spinner"><Spinner size={24} /></span>
          <MoreHorizontalIcon size="14" strokeWidth="2.4" />
        </span>
      {:else}
        <MoreHorizontalIcon size="14" strokeWidth="2.4" aria-hidden="true" />
      {/if}
    </button>

    {#if showOverflow}
      <div class="overflow-dropdown kit-popover-card" bind:this={overflowDropRef}>
        {#if hasActiveSession}
          {#if phone.current}
            {@render transcriptItems()}
          {/if}
          <button
            class="overflow-item"
            onclick={() => { ui.cycleLayout(); showOverflow = false; }}
          >
            {@render messageLayoutIcon("13")}
            <span>{m.header_actions_layout({ layout: ui.messageLayout })}</span>
          </button>
          {#if !activeSessionTrashed}
            <button
              class="overflow-item"
              onclick={() => { void exportActiveSession(); showOverflow = false; }}
            >
              <CloudUploadIcon size="13" strokeWidth="2" aria-hidden="true" />
              <span>{m.header_actions_download_html()}</span>
            </button>
            {@render markdownLinkItems()}
          {/if}
          {#if activeSessionFilePath}
            <button
              class="overflow-item"
              title={activeSessionFilePath}
              onclick={handleCopySourceFilePath}
            >
              <CopyIcon size="13" strokeWidth="2" aria-hidden="true" />
              <span>{m.header_actions_copy_source_path()}</span>
            </button>
          {/if}
          {#if !activeSessionTrashed}
            <button
              class="overflow-item"
              onclick={() => openPublish(false)}
            >
              <UploadIcon size="13" strokeWidth="2" aria-hidden="true" />
              <span>{m.header_actions_publish_public()}</span>
            </button>
            <button
              class="overflow-item"
              onclick={() => openPublish(true)}
            >
              <LockIcon size="13" strokeWidth="2" aria-hidden="true" />
              <span>{m.header_actions_publish_secret()}</span>
            </button>
          {/if}
        {/if}
        {#if phone.current}
          {@render appItems()}
        {/if}
      </div>
    {/if}
    {#if phone.current && showBlockFilter}{@render blockFilterMenu()}{/if}
  </div>
{/snippet}

{#snippet syncButton()}
  {#if !sync.archiveOnly}
  <button
    class="header-btn sync-btn"
    class:syncing={sync.syncing}
    onclick={() => sync.triggerSync()}
    disabled={sync.syncing}
    title={sync.readOnly ? m.header_actions_refresh_data_shortcut() : m.header_actions_sync_sessions_shortcut()}
    aria-label={sync.readOnly ? m.header_actions_refresh_data() : m.header_actions_sync_sessions()}
  >
    {#if sync.syncing}
      <span class="sync-spinner" aria-hidden="true"><Spinner size={13} /></span>
    {:else}
      <DatabaseBackupIcon size="14" strokeWidth="2" aria-hidden="true" />
    {/if}
    <span class="sync-label" class:collapsed={navCollapsed}>{sync.readOnly ? m.header_actions_refresh() : m.header_actions_sync()}</span>
  </button>
  {/if}
{/snippet}

<svelte:document onfocusin={trackFocus} onfocusout={trackFocus} />

<TopBar
  {tabs}
  active={activeTab}
  onchange={(id) => router.navigate(id as Route)}
  bind:collapsed={navCollapsed}
  search={phone.current ? undefined : searchRegion}
  searchMinWidth={navCollapsed ? 48 : 220}
  ariaLabel={m.nav_primary()}
>
  {#snippet left()}
    {#if ui.isMobileViewport}
      <button
        class="hamburger"
        onclick={() => {
          if (router.route !== "sessions") {
            router.navigate("sessions");
            ui.sidebarOpen = true;
          } else {
            ui.toggleSidebar();
          }
        }}
        title={m.nav_toggle_sidebar_shortcut()}
        aria-label={m.nav_toggle_sidebar()}
        aria-expanded={ui.sidebarOpen}
        aria-controls="session-sidebar"
        data-sidebar-focus-target="mobile"
      >
        <MenuIcon size="16" strokeWidth="2" aria-hidden="true" />
      </button>
    {/if}
    <!-- A host's tab already names the app. -->
    {#if !hosted}
      <button
        class="header-home"
        onclick={() => router.navigate("sessions")}
        title={m.nav_home()}
      >
        {@render logo(18)}
        <span class="header-title">AgentsView</span>
      </button>
    {/if}

    <span class="project-picker">
      <ProjectTypeahead
        projects={sessions.projects}
        value={sessions.filters.project}
        onselect={(v) => sessions.setProjectFilter(v)}
      />
    </span>
  {/snippet}

  {#snippet right()}
    {#if phone.current}
      {@render searchIconOnly()}
      {@render syncButton()}
      {@render moreActions()}
    {:else}
      {#if hasActiveSession}
        <!-- Transcript controls: mode pills + filter, grouped visually -->
        <div class="transcript-strip">
          <button
            class="pill"
            class:active={ui.transcriptMode === "normal"}
            onclick={() => ui.setTranscriptMode("normal")}
            title={m.header_transcript_normal_title()}
            aria-label={m.header_transcript_normal_label()}
          >
            <span class="pill-label">{m.header_transcript_normal()}</span>
          </button>
          <button
            class="pill"
            class:active={ui.transcriptMode === "focused"}
            onclick={() => ui.setTranscriptMode("focused")}
            title={m.header_transcript_focused_title()}
            aria-label={m.header_transcript_focused_label()}
          >
            <span class="pill-label">{m.header_transcript_focused()}</span>
          </button>

          <span class="strip-divider"></span>

          <div class="filter-wrap">
            <button
              class="pill pill-icon"
              class:filter-active={ui.hasBlockFilters}
              bind:this={filterBtnRef}
              onclick={() => (showBlockFilter = !showBlockFilter)}
              title={m.header_transcript_filter_title()}
              aria-label={m.header_transcript_filter_label()}
            >
              <FunnelIcon size="12" strokeWidth="2" aria-hidden="true" />
              {#if ui.hasBlockFilters}
                <span class="filter-badge">{ui.hiddenBlockCount}</span>
              {/if}
            </button>

            {#if showBlockFilter}{@render blockFilterMenu()}{/if}
          </div>
        </div>

        <button
          class="header-btn"
          class:active={ui.followLatest}
          onclick={() => ui.toggleFollowLatest()}
          title={m.header_actions_follow_latest()}
          aria-label={m.header_actions_follow_latest()}
          aria-pressed={ui.followLatest}
        >
          <ArrowDownIcon size="14" strokeWidth="2" aria-hidden="true" />
        </button>

        <button
          class="header-btn"
          onclick={() => ui.toggleSort()}
          title={m.header_actions_toggle_sort()}
          aria-label={m.header_actions_toggle_sort()}
        >
          {#if ui.sortNewestFirst}
            <ArrowDownWideNarrowIcon size="14" strokeWidth="2" aria-hidden="true" />
          {:else}
            <ArrowUpNarrowWideIcon size="14" strokeWidth="2" aria-hidden="true" />
          {/if}
        </button>

        <!-- Layout, export, publish: collapse into overflow at narrow widths -->
        <button
          class="header-btn collapsible"
          onclick={() => ui.cycleLayout()}
          title={m.header_actions_cycle_layout({ layout: ui.messageLayout })}
          aria-label={m.header_actions_cycle_layout_label()}
        >
          {@render messageLayoutIcon("14")}
        </button>

        <div class="export-wrap collapsible">
          <button
            class="header-btn"
            bind:this={exportBtnRef}
            onclick={() => {
              showExportMenu = !showExportMenu;
              showOverflow = false;
            }}
            disabled={!sessions.activeSessionId ||
              (activeSessionTrashed && !activeSessionFilePath)}
            title={m.header_actions_export_options()}
            aria-label={m.header_actions_export_session()}
            aria-expanded={showExportMenu}
          >
            <CloudUploadIcon size="14" strokeWidth="2" aria-hidden="true" />
          </button>

          {#if showExportMenu}
            <div class="export-dropdown kit-popover-card" bind:this={exportDropRef}>
              {#if !activeSessionTrashed}
                <button
                  class="overflow-item"
                  onclick={() => {
                    void exportActiveSession();
                    showExportMenu = false;
                  }}
                >
                  <CloudUploadIcon size="13" strokeWidth="2" aria-hidden="true" />
                  <span>{m.header_actions_download_html()}</span>
                </button>
                {@render markdownLinkItems()}
              {/if}
              {#if activeSessionFilePath}
                <button
                  class="overflow-item"
                  title={activeSessionFilePath}
                  onclick={handleCopySourceFilePath}
                >
                  <CopyIcon size="13" strokeWidth="2" aria-hidden="true" />
                  <span>{m.header_actions_copy_source_path()}</span>
                </button>
              {/if}
            </div>
          {/if}
        </div>

        <div class="export-wrap collapsible">
          <button
            class="header-btn"
            bind:this={publishBtnRef}
            onclick={() => {
              showPublishMenu = !showPublishMenu;
              showExportMenu = false;
              showOverflow = false;
            }}
            disabled={!sessions.activeSessionId || activeSessionTrashed}
            title={m.header_actions_publish_title()}
            aria-label={m.header_actions_publish_label()}
            aria-expanded={showPublishMenu}
          >
            <UploadIcon size="14" strokeWidth="2" aria-hidden="true" />
          </button>

          {#if showPublishMenu}
            <div class="export-dropdown kit-popover-card" bind:this={publishDropRef}>
              <button
                class="overflow-item"
                onclick={() => openPublish(false)}
              >
                <GlobeIcon size="13" strokeWidth="2" aria-hidden="true" />
                <span>{m.header_actions_publish_public()}</span>
              </button>
              <button
                class="overflow-item"
                onclick={() => openPublish(true)}
              >
                <LockIcon size="13" strokeWidth="2" aria-hidden="true" />
                <span>{m.header_actions_publish_secret()}</span>
              </button>
            </div>
          {/if}
        </div>

        <!-- Overflow menu (visible only at narrow widths) -->
        {@render moreActions()}
      {/if}

      {@render syncButton()}

      <button
        class="import-btn"
        onclick={() => {
          if (!sync.readOnly && !sync.archiveOnly) ui.openImport();
        }}
        disabled={sync.readOnly || sync.archiveOnly}
        title={sync.archiveOnly
          ? m.header_actions_import_archive_only()
          : sync.readOnly
          ? m.header_actions_import_unavailable()
          : browserSync.running
          ? syncingLabel
          : m.header_actions_import_conversations()}
        aria-label={browserSync.running ? syncingLabel : m.header_actions_import_conversations()}
      >
        {#if browserSync.running}
          <span class="sync-spinner" aria-hidden="true"><Spinner size={12} /></span>
        {:else}
          <DownloadIcon size="12" strokeWidth="2" aria-hidden="true" />
        {/if}
        <span class="import-label" class:collapsed={navCollapsed}>{m.header_actions_import()}</span>
      </button>

      <span class="header-divider"></span>

      <button
        class="header-btn"
        onclick={() => ui.toggleTheme()}
        title={m.header_actions_toggle_theme()}
        aria-label={m.header_actions_toggle_theme()}
      >
        {#if ui.theme === "light"}
          <MoonIcon size="14" strokeWidth="2" aria-hidden="true" />
        {:else}
          <SunIcon size="14" strokeWidth="2" aria-hidden="true" />
        {/if}
      </button>

      <button
        class="header-btn"
        class:active={router.route === "settings"}
        onclick={() => router.navigate("settings")}
        title={m.header_actions_settings()}
        aria-label={m.header_actions_settings()}
      >
        <SettingsIcon size="14" strokeWidth="2" aria-hidden="true" />
      </button>

      <button
        class="header-btn"
        onclick={() => (ui.activeModal = "shortcuts")}
        title={m.header_actions_keyboard_shortcuts_shortcut()}
        aria-label={m.header_actions_keyboard_shortcuts()}
      >
        ?
      </button>
    {/if}
  {/snippet}
</TopBar>

<ImportModal
  bind:open={ui.importOpen}
  bind:initialProvider={ui.importProvider}
  onclose={() => ui.importOpen = false}
  onimported={() => {
    sessions.invalidateFilterCaches();
    sessions.load();
  }}
/>

<style>
  .header-home {
    display: flex;
    align-items: center;
    gap: 6px;
    cursor: pointer;
    border-radius: var(--radius-sm);
    padding: 2px 6px 2px 2px;
    transition: background 0.1s;
  }

  .header-home:hover {
    background: var(--bg-surface-hover);
  }

  .header-logo {
    flex-shrink: 0;
  }

  .header-title {
    font-size: 12px;
    font-weight: 650;
    color: var(--text-primary);
    white-space: nowrap;
    letter-spacing: -0.01em;
  }

  .project-picker {
    display: flex;
    min-width: 0;
  }

  /* kit-ui e5a51a6 adds a 24px gap between the tabs and the search field;
     the fork's bar keeps the plain bar gap. Doubled classes outrank the
     scoped kit-ui rule. */
  :global(
      .kit-top-bar__nav.kit-top-bar__nav
        + .kit-top-bar__search--flexible.kit-top-bar__search--flexible
    ) {
    margin-inline-start: 0;
  }

  /* FitStages' sizing contract: the host is sized by the flexible search
   * region, never by its own content. */
  :global(.search-fit) {
    width: 100%;
    display: flex;
    justify-content: center;
  }

  .search-hint {
    height: 26px;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    padding: 0 10px;
    min-width: 220px;
    width: 100%;
    max-width: 340px;
    background: var(--bg-inset);
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-md);
    color: var(--text-muted);
    font-size: 11px;
    cursor: pointer;
    white-space: nowrap;
    transition: border-color 0.15s, box-shadow 0.15s;
  }

  .search-hint--icon {
    min-width: 0;
    width: auto;
    padding: 0 8px;
  }

  .search-hint:hover {
    border-color: var(--border-default);
    box-shadow: var(--shadow-sm);
  }

  .search-hint-text {
    color: var(--text-muted);
  }

  /* ── Transcript strip: mode pills + filter ── */
  .transcript-strip {
    display: flex;
    align-items: stretch;
    height: 26px;
    border: 1px solid var(--border-default);
    border-radius: var(--radius-sm);
    margin-right: 4px;
    flex-shrink: 0;
  }

  .filter-wrap {
    position: relative;
    display: flex;
  }

  .pill {
    height: 100%;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 0 9px;
    font-size: 11px;
    font-weight: 500;
    color: var(--text-muted);
    background: transparent;
    transition: background 0.1s, color 0.1s;
    white-space: nowrap;
    cursor: pointer;
    border: none;
    border-radius: 0;
  }

  .pill:hover {
    background: var(--bg-surface-hover);
    color: var(--text-secondary);
  }

  .pill.active {
    background: color-mix(
      in srgb,
      var(--accent-blue) 12%,
      transparent
    );
    color: var(--accent-blue);
    font-weight: 600;
  }

  /* Match parent's border-radius on outer edges */
  .pill:first-child {
    border-radius: var(--radius-sm) 0 0 var(--radius-sm);
  }

  .pill-icon {
    padding: 0 7px;
    position: relative;
  }

  .filter-wrap:last-child .pill {
    border-radius: 0 var(--radius-sm) var(--radius-sm) 0;
  }

  .pill.filter-active {
    color: var(--accent-purple);
  }

  .strip-divider {
    width: 1px;
    height: 14px;
    background: var(--border-default);
    flex-shrink: 0;
    align-self: center;
  }

  .filter-badge {
    position: absolute;
    top: 0px;
    right: 0px;
    width: 11px;
    height: 11px;
    border-radius: 50%;
    background: var(--accent-amber);
    color: var(--accent-amber-foreground);
    font-size: 7px;
    font-weight: 700;
    display: flex;
    align-items: center;
    justify-content: center;
    line-height: 1;
    pointer-events: none;
  }

  /* ── Block filter dropdown ── */
  .block-filter-dropdown {
    position: absolute;
    top: 100%;
    right: 0;
    margin-top: 4px;
    width: 190px;
    /* card chrome comes from the shared kit-popover-card class */
    padding: 6px 0;
    z-index: var(--z-popover);
    animation: dropdown-in 0.12s ease-out;
    transform-origin: top right;
  }

  @keyframes dropdown-in {
    from {
      opacity: 0;
      transform: scale(0.95) translateY(-2px);
    }
    to {
      opacity: 1;
      transform: scale(1) translateY(0);
    }
  }

  .block-filter-title {
    padding: 4px 12px 6px;
    font-size: 9px;
    font-weight: 600;
    color: var(--text-muted);
    text-transform: uppercase;
    letter-spacing: 0.04em;
  }

  .block-filter-item {
    display: flex;
    align-items: center;
    gap: 8px;
    width: 100%;
    padding: 5px 12px;
    font-size: 12px;
    color: var(--text-secondary);
    text-align: left;
    transition: background 0.08s;
  }

  .block-filter-item:hover {
    background: var(--bg-surface-hover);
  }

  .block-filter-item:not(.active) {
    opacity: 0.5;
  }

  .block-filter-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    flex-shrink: 0;
    transition: background 0.1s;
  }

  .block-filter-label {
    flex: 1;
  }

  .block-filter-check {
    width: 14px;
    height: 14px;
    display: flex;
    align-items: center;
    justify-content: center;
    color: var(--accent-green);
    flex-shrink: 0;
  }

  .block-filter-reset {
    display: block;
    width: calc(100% - 16px);
    margin: 6px 8px 2px;
    padding: 4px 8px;
    font-size: 10px;
    color: var(--text-muted);
    text-align: center;
    border-top: 1px solid var(--border-muted);
    padding-top: 8px;
    transition: color 0.1s;
  }

  .block-filter-reset:hover {
    color: var(--text-primary);
  }

  /* ── Header icon buttons ── */
  .header-btn {
    width: 28px;
    height: 28px;
    display: flex;
    align-items: center;
    justify-content: center;
    border-radius: var(--radius-sm);
    color: var(--text-muted);
    font-size: 12px;
    font-weight: 600;
    transition: background 0.12s, color 0.12s;
    flex-shrink: 0;
  }

  .header-btn:hover:not(:disabled) {
    background: var(--bg-surface-hover);
    color: var(--text-secondary);
  }

  .header-btn:disabled {
    opacity: var(--opacity-disabled);
    cursor: default;
  }

  .header-btn.active {
    color: var(--accent-purple);
  }

  .header-btn.syncing {
    color: var(--text-secondary);
  }

  .sync-spinner {
    display: flex;
    align-items: center;
  }

  .sync-btn {
    width: auto;
    min-width: 56px;
    gap: var(--space-2);
    padding: 0 9px;
    font-size: 11px;
    font-weight: 500;
  }

  /* Labels drop while the nav tabs are collapsed, keeping the side
     regions lean at tight widths (TopBar's side regions never shrink). */
  .sync-label.collapsed,
  .import-label.collapsed {
    display: none;
  }

  /* ── Import button (icon + label) ── */
  .import-btn {
    height: 26px;
    display: flex;
    align-items: center;
    gap: var(--space-2);
    padding: 0 10px;
    border-radius: var(--radius-sm);
    font-size: 11px;
    font-weight: 500;
    color: var(--text-muted);
    white-space: nowrap;
    transition: background 0.12s, color 0.12s;
  }

  .import-btn:hover:not(:disabled) {
    background: var(--bg-surface-hover);
    color: var(--text-primary);
  }

  .import-btn:disabled {
    opacity: var(--opacity-disabled);
    cursor: default;
  }

  .header-divider {
    width: 1px;
    height: 14px;
    background: var(--border-muted);
    margin: 0 2px;
    flex-shrink: 0;
  }

  .export-wrap {
    position: relative;
    display: flex;
  }

  .export-dropdown {
    position: absolute;
    top: 100%;
    right: 0;
    margin-top: 4px;
    /* The block-filter link's label is wider than the menu used to be. */
    width: max-content;
    min-width: 220px;
    /* card chrome comes from the shared kit-popover-card class */
    padding: 4px 0;
    z-index: var(--z-popover);
    animation: dropdown-in 0.12s ease-out;
    transform-origin: top right;
  }

  .hamburger {
    display: flex;
    width: 28px;
    height: 28px;
    align-items: center;
    justify-content: center;
    border-radius: var(--radius-sm);
    color: var(--text-muted);
    transition: background 0.12s, color 0.12s;
  }

  .hamburger:hover {
    background: var(--bg-surface-hover);
    color: var(--text-primary);
  }

  /* ── Overflow menu (narrow viewports) ── */
  .overflow-wrap {
    position: relative;
    display: none;
  }

  .overflow-dropdown {
    position: absolute;
    top: 100%;
    right: 0;
    margin-top: 4px;
    width: max-content;
    min-width: 180px;
    /* card chrome comes from the shared kit-popover-card class */
    padding: 4px 0;
    z-index: var(--z-popover);
    animation: dropdown-in 0.12s ease-out;
    transform-origin: top right;
  }

  .overflow-item {
    display: flex;
    align-items: center;
    gap: 8px;
    width: 100%;
    padding: 6px 12px;
    font-size: 12px;
    color: var(--text-secondary);
    text-align: left;
    transition: background 0.08s;
    white-space: nowrap;
  }

  .overflow-item:hover {
    background: var(--bg-surface-hover);
    color: var(--text-primary);
  }

  .overflow-item:disabled {
    opacity: var(--opacity-disabled);
    cursor: default;
  }

  .overflow-item :global(svg) {
    flex-shrink: 0;
    color: var(--text-muted);
  }

  /* Holds the mode rows' check, so their labels line up either way. */
  .overflow-check {
    display: flex;
    flex-shrink: 0;
    width: 13px;
  }

  .overflow-count {
    margin-left: auto;
    color: var(--text-muted);
    font-size: 11px;
  }

  .overflow-separator {
    height: 1px;
    margin: 4px 0;
    background: var(--border-muted);
  }

  /* The spinner rings the dots, so the button still reads as a menu. */
  .overflow-progress {
    display: grid;
    place-items: center;
  }

  .overflow-progress > :global(*) {
    grid-area: 1 / 1;
  }

  /* ── Responsive ──
   * Nav tabs and the search field degrade by measurement (TopBar +
   * FitStages); only the app-owned side-region content still uses the
   * shared layout breakpoints. */

  /* 760px: hide the project picker; collapse layout/export/publish into
   * the overflow menu; shrink mode pills to single letters */
  @media (max-width: 760px) {
    .project-picker {
      display: none;
    }

    .collapsible {
      display: none;
    }

    .overflow-wrap {
      display: block;
    }

    .pill-label {
      font-size: 0;
    }

    /* Show first letter only via data attrs */
    .pill:nth-child(1) .pill-label::after {
      content: "N";
      font-size: 11px;
    }

    .pill:nth-child(2) .pill-label::after {
      content: "F";
      font-size: 11px;
    }

    .pill {
      padding: 0 7px;
    }
  }

  /* Touch targets for coarse pointers */
  @media (pointer: coarse) {
    .header-btn,
    .hamburger,
    .import-btn {
      min-width: 44px;
      min-height: 44px;
    }

    .transcript-strip {
      min-height: 44px;
    }

    .pill {
      min-height: 44px;
    }
  }

  /* One phone row. The menu button and the page menu sit on the left, then
   * 40px action squares on the right. The query matches the script's
   * `phone`, and follows the touch rules so its sizes win. */
  @media (max-width: 640px), (max-width: 760px) and (pointer: coarse) {
    /* :root outranks kit-ui's scoped padding and gaps. */
    :global(:root header.kit-top-bar) {
      gap: 0;
      padding: 0 4px;
    }

    :global(:root .kit-top-bar__right) {
      gap: 0;
    }

    .header-home {
      display: none;
    }

    .hamburger {
      width: min(44px, calc(44px * var(--agentsview-zoom-compensation, 1)));
      min-width: 0;
      height: 44px;
    }

    .search-hint--icon,
    .header-btn {
      width: min(40px, calc(40px * var(--agentsview-zoom-compensation, 1)));
      min-width: 0;
      height: 40px;
      min-height: 0;
      padding: 0;
    }

    /* A ghost button like the icons beside it. */
    .search-hint--icon {
      border-color: transparent;
      background: transparent;
    }

    /* Viewport units ignore the interface zoom, so take it back out. */
    .overflow-dropdown {
      width: min(260px, calc(100vw * var(--agentsview-zoom-compensation, 1) - 16px));
      max-height: calc(100vh * var(--agentsview-zoom-compensation, 1) - var(--header-height) - 16px);
      overflow-y: auto;
    }

    .overflow-item {
      min-height: 36px;
      white-space: normal;
    }
  }
</style>

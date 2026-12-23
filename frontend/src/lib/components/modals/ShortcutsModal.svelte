<script lang="ts">
  import { MEDIA, Modal, SearchInput } from "@kenn-io/kit-ui";
  import { MediaQuery } from "svelte/reactivity";
  import { m } from "../../i18n/index.js";
  import { ui } from "../../stores/ui.svelte.js";
  import { sync } from "../../stores/sync.svelte.js";

  const isMac = navigator.platform.toUpperCase().includes("MAC");
  const mod = isMac ? "⌘" : "Ctrl";
  const escapeKey = isMac ? "⎋" : "Esc";
  const deleteKey = isMac ? "⌫" : "Del";

  // The fork keeps one flat list in its own layout instead of upstream's
  // grouped two-column kit-ui ShortcutSheet; the search box is upstream's.
  const baseShortcuts = $derived([
    { key: `${mod} K`, action: m.shortcuts_open_command_palette() },
    { key: `${mod} F / /`, action: m.shortcuts_find_in_session() },
    { key: `${mod} G`, action: m.shortcuts_go_to_session() },
    { key: escapeKey, action: m.shortcuts_close_palette() },
    { key: "j / \u2193", action: m.shortcuts_next_message() },
    { key: "k / \u2191", action: m.shortcuts_prev_message() },
    { key: "Shift J", action: m.shortcuts_next_user_prompt() },
    { key: "Shift K", action: m.shortcuts_prev_user_prompt() },
    { key: "t", action: m.shortcuts_toggle_session_toc() },
    { key: "]", action: m.shortcuts_next_session() },
    { key: "[", action: m.shortcuts_prev_session() },
    { key: "o", action: m.shortcuts_toggle_sort() },
    { key: "l", action: m.shortcuts_cycle_layout() },
    { key: "r", action: m.shortcuts_trigger_sync() },
    { key: "s", action: m.shortcuts_star_session() },
    { key: "e", action: m.shortcuts_export_session() },
    { key: "p", action: m.shortcuts_publish_gist() },
    { key: "c", action: m.shortcuts_copy_resume() },
    { key: deleteKey, action: m.shortcuts_delete_session() },
    { key: "?", action: m.shortcuts_show_modal() },
  ]);

  const zoomShortcuts = $derived([
    { key: `${mod} +`, action: m.shortcuts_zoom_in() },
    { key: `${mod} -`, action: m.shortcuts_zoom_out() },
    { key: `${mod} 0`, action: m.shortcuts_reset_zoom() },
  ]);

  const shortcuts = $derived(sync.isDesktop
    ? [...baseShortcuts, ...zoomShortcuts]
    : baseShortcuts);

  // Names people type for a key that shows as a glyph or a short form.
  const KEY_NAMES: Record<string, string> = {
    "⌘": "cmd command",
    Ctrl: "control",
    "⎋": "esc escape",
    Esc: "escape",
    "⌫": "del delete backspace",
    Del: "delete",
    "\u2193": "down",
    "\u2191": "up",
  };

  function searchText(shortcut: { key: string; action: string }): string {
    const names = shortcut.key.split(" ").map((key) => KEY_NAMES[key] ?? "");
    return `${shortcut.action}\n${shortcut.key}\n${names.join(" ")}`.toLowerCase();
  }

  let query = $state("");
  const shown = $derived.by(() => {
    // "ctrl+k" finds the keys shown as "Ctrl K".
    const needle = query.trim().toLowerCase().replace(/(\S)\s*\+\s*(?=\S)/g, "$1 ");
    return needle ? shortcuts.filter((shortcut) => searchText(shortcut).includes(needle)) : shortcuts;
  });
  // On touch devices the on-screen keyboard would cover the shortcuts.
  const touch = new MediaQuery(MEDIA.touch);
</script>

<Modal
  title={m.shortcuts_title()}
  closeLabel={m.shortcuts_close()}
  width="360px"
  onclose={() => (ui.activeModal = null)}
>
  <div class="shortcuts-search">
    <SearchInput
      bind:value={query}
      block
      autofocus={!touch.current}
      placeholder={m.shortcuts_search()}
      ariaLabel={m.shortcuts_search()}
      clearLabel={m.settings_search_clear()}
    />
  </div>
  <!-- kit-ui-check-ignore: the fork keeps its flat one-column list; ShortcutSheet draws grouped two-column cards -->
  <div class="shortcuts-list">
    {#each shown as shortcut (shortcut.key)}
      <div class="shortcut-row">
        <!-- kit-ui-check-ignore: reference list enumerates compound alternatives ("j / ↓") and must stay visible on touch, where KbdBadge hides itself -->
        <kbd class="shortcut-key">{shortcut.key}</kbd>
        <span class="shortcut-action">{shortcut.action}</span>
      </div>
    {:else}
      <p class="shortcuts-empty" role="status">{m.shortcuts_no_match()}</p>
    {/each}
  </div>
</Modal>

<style>
  .shortcuts-search {
    margin-bottom: 8px;
  }

  .shortcuts-list {
    padding: 0;
  }

  .shortcuts-empty {
    padding: 5px 0;
    font-size: 12px;
    color: var(--text-muted);
  }

  .shortcut-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 5px 0;
  }

  .shortcut-key {
    font-family: var(--font-mono);
    font-size: 11px;
    padding: 1px 6px;
    border: 1px solid var(--border-default);
    border-radius: var(--radius-sm);
    background: var(--bg-inset);
    color: var(--text-secondary);
    min-width: 60px;
    text-align: center;
  }

  .shortcut-action {
    font-size: 12px;
    color: var(--text-secondary);
  }
</style>

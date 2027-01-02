<script lang="ts">
  import { Button, IconButton, TextInput, Toggle } from "@kenn-io/kit-ui";
  import { EyeIcon, EyeOffIcon, XIcon } from "../../icons.js";
  import { m } from "../../i18n/index.js";
  import { isComposingKey } from "../../search/find-input.js";
  import { sessions } from "../../stores/sessions.svelte.js";
  import { settings, type SessionProvider } from "../../stores/settings.svelte.js";

  const HOME_ENV_VARS: Record<string, string> = {
    "antigravity-cli": "ANTIGRAVITY_CLI_DIR",
    claude: "CLAUDE_CONFIG_DIR",
    codex: "CODEX_HOME",
    pi: "PI_CODING_AGENT_DIR",
  };

  let homeDrafts: Record<string, string> = $state({});
  let homesSaving: string | null = $state(null);
  let hiddenSaving: string | null = $state(null);

  // Unsaved text per scan-folder field, keyed by scanKey(); a field with
  // no entry shows its saved folder.
  let scanDrafts: Record<string, string> = $state({});
  let scanSaving: string | null = $state(null);
  // The field whose text was not saved and why: it names a folder the
  // list already has, or the server refused it.
  let fieldError: { key: string; message: string } | null = $state(null);
  // Bumped to remount a field when its draft is dropped: kit-ui's
  // TextInput keeps typed text when the value it is given returns to an
  // earlier one, so a cleared draft would otherwise stay on screen.
  let fieldRevision: Record<string, number> = $state({});

  let pendingDisabledAgents: string[] = $state([]);
  let providerSaving = $state(false);
  let saveError: string | null = $state(null);
  let changesApplied = $state(false);

  $effect(() => {
    if (!providerSaving) {
      pendingDisabledAgents = [...settings.disabledAgents];
    }
  });

  function providerEnabled(id: string): boolean {
    return !pendingDisabledAgents.includes(id);
  }

  async function setProviderEnabled(id: string, enabled: boolean) {
    if (providerSaving || settings.saving || settings.readOnly) return;

    const confirmed = [...settings.disabledAgents];
    const next = enabled
      ? confirmed.filter((agent) => agent !== id)
      : [...confirmed, id];
    pendingDisabledAgents = next;
    providerSaving = true;
    saveError = null;

    const saved = await settings.save({ disabled_agents: next });
    if (saved) {
      pendingDisabledAgents = [...settings.disabledAgents];
      changesApplied = true;
    } else {
      pendingDisabledAgents = confirmed;
      saveError = m.settings_session_providers_save_failed();
    }
    providerSaving = false;
  }

  // Hiding a directory only changes what the web UI lists, so a read-only
  // server still accepts it.
  function hiddenBusy(): boolean {
    return (
      providerSaving ||
      homesSaving !== null ||
      scanSaving !== null ||
      hiddenSaving !== null ||
      settings.saving
    );
  }

  function busy(): boolean {
    return hiddenBusy() || settings.readOnly;
  }

  /** The synced directory a scan folder stands for, or null when it can't be
   *  told. Prefer server-resolved paths so Windows ~/, trailing slashes, and
   *  symlinks match without client-side suffix guessing. */
  function scanRoot(provider: SessionProvider, dir: string, index: number): string | null {
    if (provider.resolved_scan_dirs !== undefined) {
      const resolved = provider.resolved_scan_dirs[index];
      return resolved && provider.dirs.includes(resolved) ? resolved : null;
    }
    if (provider.dirs.includes(dir)) return dir;
    if (!dir.startsWith("~/")) return null;
    const matches = provider.dirs.filter((root) => root.endsWith(dir.slice(1)));
    return matches.length === 1 ? matches[0]! : null;
  }

  /** Synced directories that no scan folder or session_sources row shows,
   *  such as the ones an alternate home adds. */
  function otherDirs(provider: SessionProvider): string[] {
    const shown = new Set([
      ...provider.scan_dirs.map((dir, index) => scanRoot(provider, dir, index)),
      ...(provider.session_sources ?? []).map((source) => source.dir),
    ]);
    return provider.dirs.filter((dir) => !shown.has(dir));
  }

  function dirHidden(provider: SessionProvider, dir: string): boolean {
    return (provider.hidden_dirs ?? []).includes(dir);
  }

  async function setDirHidden(provider: SessionProvider, dir: string, hidden: boolean) {
    if (hiddenBusy()) return;
    const current = provider.hidden_dirs ?? [];
    const next = hidden ? [...current, dir] : current.filter((entry) => entry !== dir);
    hiddenSaving = provider.id;
    saveError = null;
    const saved = await settings.save({ agent_hidden_dirs: { [provider.id]: next } });
    hiddenSaving = null;
    if (!saved) {
      saveError = m.settings_session_providers_save_failed();
      return;
    }
    sessions.invalidateProjectCache();
    void sessions.load();
  }

  async function saveHomes(id: string, next: string[]) {
    if (busy()) return false;
    homesSaving = id;
    saveError = null;
    const saved = await settings.save({ agent_homes: { [id]: next } });
    if (saved) {
      changesApplied = true;
    } else {
      saveError = m.settings_session_providers_save_failed();
    }
    homesSaving = null;
    return saved;
  }

  async function addHome(id: string, current: string[]) {
    const draft = (homeDrafts[id] ?? "").trim();
    if (!draft || current.includes(draft)) return;
    if (await saveHomes(id, [...current, draft])) {
      homeDrafts[id] = "";
    }
  }

  function removeHome(id: string, current: string[], home: string) {
    void saveHomes(
      id,
      current.filter((entry) => entry !== home),
    );
  }

  const NEW_FIELD = "\u0000new";

  function scanKey(id: string, dir: string): string {
    return `${id}\u0000${dir}`;
  }

  /** Saves one agent's whole scan-folder list, or with `null` returns it
   *  to the built-in folders. A refusal shows the server's reason beside
   *  `field` when given, else below the list. */
  async function saveScanDirs(
    id: string,
    next: string[] | null,
    field?: string,
  ): Promise<boolean> {
    if (busy()) return false;
    scanSaving = id;
    saveError = null;
    fieldError = null;
    const saved = await settings.save(
      next === null ? { reset_scan_dirs: [id] } : { scan_dirs: { [id]: next } },
    );
    if (saved) {
      changesApplied = true;
    } else {
      const message = settings.saveError ?? m.settings_session_providers_save_failed();
      if (field === undefined) saveError = message;
      else fieldError = { key: field, message };
    }
    scanSaving = null;
    return saved;
  }

  function setScanDraft(key: string, value: string) {
    scanDrafts[key] = value;
    if (fieldError?.key === key) fieldError = null;
  }

  function clearScanDraft(key: string) {
    delete scanDrafts[key];
    fieldRevision[key] = (fieldRevision[key] ?? 0) + 1;
    if (fieldError?.key === key) fieldError = null;
  }

  async function commitScanEdit(provider: SessionProvider, dir: string) {
    const key = scanKey(provider.id, dir);
    const draft = scanDrafts[key];
    if (draft === undefined || busy()) return;
    const next = draft.trim();
    // A cleared field goes back to its saved folder; removing is the X.
    if (next === "" || next === dir) {
      clearScanDraft(key);
      return;
    }
    if (provider.scan_dirs.includes(next)) {
      fieldError = { key, message: m.settings_scan_dirs_duplicate() };
      return;
    }
    const list = provider.scan_dirs.map((entry) => (entry === dir ? next : entry));
    if (await saveScanDirs(provider.id, list, key)) clearScanDraft(key);
  }

  async function addScanDir(provider: SessionProvider) {
    const key = scanKey(provider.id, NEW_FIELD);
    const next = (scanDrafts[key] ?? "").trim();
    if (!next || busy()) return;
    if (provider.scan_dirs.includes(next)) {
      fieldError = { key, message: m.settings_scan_dirs_duplicate() };
      return;
    }
    if (await saveScanDirs(provider.id, [...provider.scan_dirs, next], key)) {
      clearScanDraft(key);
    }
  }

  async function resetScanDirs(id: string) {
    if (!(await saveScanDirs(id, null))) return;
    const prefix = scanKey(id, "");
    for (const key of Object.keys(scanDrafts)) {
      if (key.startsWith(prefix)) clearScanDraft(key);
    }
  }

  function keepScanFocus(button: HTMLElement) {
    const preventFocus = (event: PointerEvent) => {
      if (event.button === 0) event.preventDefault();
    };
    button.addEventListener("pointerdown", preventFocus);
    return () => button.removeEventListener("pointerdown", preventFocus);
  }

  async function removeScanDir(provider: SessionProvider, dir: string) {
    const list = provider.scan_dirs.filter((entry) => entry !== dir);
    if (await saveScanDirs(provider.id, list)) clearScanDraft(scanKey(provider.id, dir));
  }
</script>

{#snippet hideControl(provider: SessionProvider, dir: string)}
  {@const hidden = dirHidden(provider, dir)}
  {#if hidden}
    <span class="provider-dir-hidden">
      {m.settings_session_providers_dir_hidden()}
    </span>
  {/if}
  <IconButton
    {@attach keepScanFocus}
    size="sm"
    disabled={hiddenBusy()}
    ariaPressed={hidden}
    ariaLabel={m.settings_session_providers_dir_hide_aria({
      provider: provider.display_name,
      dir,
    })}
    title={hidden
      ? m.settings_session_providers_dir_show_title()
      : m.settings_session_providers_dir_hide_title()}
    onclick={() => void setDirHidden(provider, dir, !hidden)}
  >
    {#if hidden}
      <EyeOffIcon size="12" strokeWidth="2" aria-hidden="true" />
    {:else}
      <EyeIcon size="12" strokeWidth="2" aria-hidden="true" />
    {/if}
  </IconButton>
{/snippet}

{#snippet pathRow(provider: SessionProvider, dir: string, root: string | null, machine = "")}
  <div class="provider-dir">
    <code
      class="provider-path"
      class:provider-path-hidden={root !== null && dirHidden(provider, root)}>{dir}</code
    >
    <span class="provider-dir-controls">
      {#if machine}<span class="provider-homes-hint">{machine}</span>{/if}
      {#if root !== null}{@render hideControl(provider, root)}{/if}
    </span>
  </div>
{/snippet}

<div class="provider-list">
  <p class="provider-hidden-hint">{m.settings_session_providers_hidden_hint()}</p>
  {#each settings.sessionProviders as provider (provider.id)}
    {@const others = otherDirs(provider)}
    <div class="provider-row">
      <div class="provider-details">
        <span class="provider-name">{provider.display_name}</span>
        <div class="provider-scan">
          <div class="provider-scan-header">
            <span class="provider-homes-title">{m.settings_scan_dirs_title()}</span>
            {#if provider.scan_dirs_state === "saved"}
              <span {@attach keepScanFocus}>
                <Button
                  size="sm"
                  surface="soft"
                  disabled={busy()}
                  onclick={() => void resetScanDirs(provider.id)}
                >
                  {m.settings_scan_dirs_use_defaults()}
                </Button>
              </span>
            {/if}
          </div>
          {#if provider.scan_dirs.length === 0}
            <span class="provider-not-configured">{m.settings_scan_dirs_empty()}</span>
          {/if}
          {#if provider.scan_dirs_state === "env"}
            {#each provider.scan_dirs as dir, index (dir)}
              {@render pathRow(provider, dir, scanRoot(provider, dir, index))}
            {/each}
            <p class="provider-scan-hint">{m.settings_scan_dirs_env_hint()}</p>
          {:else}
            {#each provider.scan_dirs as dir, index (dir)}
              {@const key = scanKey(provider.id, dir)}
              {@const root = scanRoot(provider, dir, index)}
              <div class="provider-dir provider-scan-row">
                {#key fieldRevision[key]}
                <TextInput
                  class={root !== null && dirHidden(provider, root) ? "provider-path-hidden" : undefined}
                  size="sm"
                  block
                  disabled={busy()}
                  invalid={fieldError?.key === key}
                  ariaLabel={m.settings_scan_dirs_input_aria({
                    provider: provider.display_name,
                    dir,
                  })}
                  value={scanDrafts[key] ?? dir}
                  oninput={(value) => setScanDraft(key, value)}
                  onblur={() => void commitScanEdit(provider, dir)}
                  onkeydown={(e) => {
                    if (e.key === "Enter" && !isComposingKey(e)) void commitScanEdit(provider, dir);
                  }}
                />
                {/key}
                <span class="provider-dir-controls">
                  {#if root !== null}{@render hideControl(provider, root)}{/if}
                  <IconButton
                    {@attach keepScanFocus}
                    size="sm"
                    disabled={busy()}
                    ariaLabel={m.settings_scan_dirs_remove_aria({
                      provider: provider.display_name,
                      dir,
                    })}
                    onclick={() => void removeScanDir(provider, dir)}
                  >
                    <XIcon size="12" strokeWidth="2" aria-hidden="true" />
                  </IconButton>
                </span>
              </div>
              {#if fieldError?.key === key}
                <p class="provider-field-error" role="alert">{fieldError.message}</p>
              {/if}
            {/each}
            {@const newKey = scanKey(provider.id, NEW_FIELD)}
            <div class="provider-home-add">
              <TextInput
                size="sm"
                block
                disabled={busy()}
                invalid={fieldError?.key === newKey}
                placeholder={m.settings_scan_dirs_placeholder()}
                ariaLabel={m.settings_scan_dirs_new_aria({
                  provider: provider.display_name,
                })}
                value={scanDrafts[newKey] ?? ""}
                oninput={(value) => setScanDraft(newKey, value)}
                onkeydown={(e) => {
                  if (e.key === "Enter" && !isComposingKey(e)) void addScanDir(provider);
                }}
              />
              <Button
                size="sm"
                disabled={busy() || !(scanDrafts[newKey] ?? "").trim()}
                onclick={() => void addScanDir(provider)}
              >
                {m.settings_scan_dirs_add()}
              </Button>
            </div>
            {#if fieldError?.key === newKey}
              <p class="provider-field-error" role="alert">{fieldError.message}</p>
            {/if}
            {#if provider.scan_dirs_state === "default"}
              <p class="provider-scan-hint">{m.settings_scan_dirs_default_hint()}</p>
            {/if}
          {/if}
          {#if provider.scan_dirs.some((dir) => dir.toLowerCase().startsWith("s3://"))}
            <p class="provider-scan-hint">{m.settings_scan_dirs_s3_hint()}</p>
          {/if}
        </div>
        {#if provider.session_sources?.length}
          <div class="provider-homes">
            <span class="provider-homes-title"><code>session_sources</code></span>
            {#each provider.session_sources as source}
              {@render pathRow(
                provider,
                source.dir,
                provider.dirs.includes(source.dir) ? source.dir : null,
                source.machine,
              )}
            {/each}
          </div>
        {/if}
        {#if provider.homes_supported}
          <div class="provider-homes">
            <span class="provider-homes-title">
              {m.settings_session_providers_homes_title()}
            </span>
            {#each provider.homes as home (home)}
              <div class="provider-home">
                <code class="provider-path">{home}</code>
                <IconButton
                  size="sm"
                  disabled={busy()}
                  ariaLabel={m.settings_session_providers_homes_remove_aria({
                    provider: provider.display_name,
                    home,
                  })}
                  onclick={() => removeHome(provider.id, provider.homes, home)}
                >
                  <XIcon size="12" strokeWidth="2" aria-hidden="true" />
                </IconButton>
              </div>
            {/each}
            <div class="provider-home-add">
              <TextInput
                size="sm"
                block
                disabled={busy()}
                placeholder={m.settings_session_providers_homes_placeholder({
                  agent: provider.id,
                })}
                ariaLabel={m.settings_session_providers_homes_input_aria({
                  provider: provider.display_name,
                })}
                value={homeDrafts[provider.id] ?? ""}
                oninput={(value) => {
                  homeDrafts[provider.id] = value;
                }}
                onkeydown={(e) => {
                  if (e.key === "Enter" && !isComposingKey(e)) {
                    void addHome(provider.id, provider.homes);
                  }
                }}
              />
              <Button
                size="sm"
                disabled={busy() || !(homeDrafts[provider.id] ?? "").trim()}
                onclick={() => void addHome(provider.id, provider.homes)}
              >
                {m.settings_session_providers_homes_add()}
              </Button>
            </div>
            <p class="provider-homes-hint">
              {m.settings_session_providers_homes_hint({
                envVar: HOME_ENV_VARS[provider.id] ?? "HOME",
              })}
            </p>
          </div>
        {/if}
        {#if others.length > 0}
          <div class="provider-homes">
            <span class="provider-homes-title">
              {m.settings_session_providers_other_dirs_title()}
            </span>
            {#each others as dir (dir)}
              {@render pathRow(provider, dir, dir)}
            {/each}
          </div>
        {/if}
      </div>
      <Toggle
        checked={providerEnabled(provider.id)}
        disabled={busy()}
        ariaLabel={m.settings_session_providers_enable_aria({
          provider: provider.display_name,
        })}
        onchange={(enabled) => setProviderEnabled(provider.id, enabled)}
      >
        {providerEnabled(provider.id)
          ? m.settings_session_providers_enabled()
          : m.settings_session_providers_disabled()}
      </Toggle>
    </div>
  {/each}

  {#if changesApplied}
    <p class="provider-status" role="status" aria-live="polite">
      {m.settings_session_providers_applied_notice()}
    </p>
  {/if}
  {#if saveError}
    <p class="provider-error" role="alert">{saveError}</p>
  {/if}
</div>

<style>
  .provider-list {
    display: flex;
    flex-direction: column;
  }

  .provider-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-5);
    min-height: 50px;
    padding: 8px 0;
    border-bottom: 1px solid var(--border-muted);
  }

  .provider-row:first-child {
    padding-top: 0;
  }

  .provider-details {
    display: flex;
    flex: 1 1 auto;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .provider-name {
    color: var(--text-primary);
    font-size: 12px;
    font-weight: 600;
  }

  .provider-scan {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .provider-scan-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .provider-field-error {
    margin: 0;
    color: var(--accent-red);
    font-size: 11px;
    line-height: 1.4;
  }

  .provider-path,
  .provider-not-configured {
    color: var(--text-muted);
    font-size: 11px;
    line-height: 1.35;
  }

  .provider-path {
    overflow-wrap: anywhere;
  }

  .provider-dir {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    min-width: 0;
  }

  /* The controls move under the field when it has too little room. */
  .provider-scan-row {
    flex-wrap: wrap;
  }

  .provider-scan-row > :global(.kit-text-input) {
    flex: 1 1 180px;
    min-width: 0;
    max-width: 420px;
  }

  .provider-path-hidden,
  .provider-scan-row > :global(.provider-path-hidden) {
    opacity: 0.6;
  }

  .provider-dir-controls {
    display: flex;
    flex-shrink: 0;
    align-items: center;
    gap: var(--space-1);
    margin-left: auto;
  }

  .provider-dir-hidden,
  .provider-hidden-hint {
    color: var(--text-muted);
    font-size: 11px;
    line-height: 1.4;
  }

  .provider-hidden-hint {
    margin: 0 0 var(--space-2);
  }

  .provider-not-configured {
    font-style: italic;
  }

  .provider-homes {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    margin-top: var(--space-2);
    min-width: 0;
  }

  .provider-homes-title {
    color: var(--text-secondary);
    font-size: 11px;
    font-weight: 600;
  }

  .provider-home {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    min-width: 0;
  }

  .provider-home-add {
    display: flex;
    align-items: center;
    gap: var(--space-2);
    max-width: 420px;
  }

  .provider-homes-hint,
  .provider-scan-hint {
    margin: 0;
    color: var(--text-muted);
    font-size: 11px;
    line-height: 1.4;
  }

  .provider-status,
  .provider-error {
    margin: 10px 0 0;
    font-size: 11px;
    line-height: 1.5;
  }

  .provider-status {
    color: var(--text-muted);
  }

  .provider-error {
    color: var(--accent-red);
  }

  @media (max-width: 640px) {
    .provider-row {
      align-items: flex-start;
    }
  }
</style>

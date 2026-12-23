<script lang="ts">
  import {
    Button,
    Checkbox,
    Chip,
    Modal,
    Table,
    TableHeaderCell,
    TableSort,
    TextInput,
    Typeahead,
  } from "@kenn-io/kit-ui";
  import { onDestroy } from "svelte";
  import {
    DataService,
    SettingsService,
    type DbProjectRule,
    type WorktreeMappingRequest,
  } from "../../api/generated/index";
  import { isAbortError } from "../../api/runtime.js";
  import { formatDateTime, m } from "../../i18n/index.js";
  import { LatestRead } from "../../utils/latest-read.js";
  import { sessions } from "../../stores/sessions.svelte.js";
  import LoadError from "../shared/LoadError.svelte";

  interface Props {
    readOnly?: boolean;
    machine?: string;
    /** Monotonic host signal that server-backed rules may have changed. */
    refreshVersion?: number;
    /**
     * When provided, machine selection is delegated to the host, which
     * remounts this component keyed on the machine; the remount resets local
     * state and performs the load. When omitted (standalone use), the
     * component switches machines locally.
     */
    onMachineChange?: (machine: string) => void;
    onSelectProject?: (label: string) => void;
    /** Called after each successful create/update/delete/apply mutation. */
    onMutated?: () => void;
  }

  type Confirmation =
    | { kind: "delete"; mapping: DbProjectRule }
    | { kind: "disable"; id: number; input: WorktreeMappingRequest };

  const explicitLayout = "explicit";
  const repoDotWorktreesLayout = "repo_dot_worktrees";
  const patternLayout = "pattern";
  const repoPlaceholder = "{repo}";

  let {
    readOnly = false,
    machine: initialMachine = "",
    refreshVersion = 0,
    onMachineChange = undefined,
    onSelectProject = undefined,
    onMutated = undefined,
  }: Props = $props();

  // Deep link from the URL (via DataPage): preselect the rule's machine on
  // first load only, so later machine switches stay local until saved back
  // through onMachineChange.
  // svelte-ignore state_referenced_locally
  const requestedMachine = initialMachine;

  let localMachine = $state("");
  let machine = $state("");
  let machines: string[] = $state([]);
  let mappings: DbProjectRule[] = $state([]);
  let loading = $state(true);
  let mappingsLoaded = $state(false);
  let saving = $state(false);
  let applying = $state(false);
  // A load error belongs to one machine, so changing machine resets it.
  let loadError = $derived.by(() => {
    void machine;
    return "";
  });
  let error = $state("");
  let applyMessage = $state("");
  let editingId: number | null = $state(null);
  let editingWasEnabled = $state(false);
  let pathPrefix = $state("");
  let layout = $state(explicitLayout);
  let project = $state("");
  let pattern = $state("");
  let enabled = $state(true);
  let confirmation: Confirmation | null = $state(null);
  // Upstream's column sorting (#2327) on the fork's table markup.
  const sort = new TableSort<DbProjectRule>({
    prefix: row => row.path_prefix,
    project: row => row.project || row.pattern || derivedLayoutLabel(row.layout),
    original: row => row.original_project || null,
    enabled: row => row.enabled ? m.worktree_on() : m.worktree_off(),
    updated: { value: row => new Date(row.updated_at), firstDirection: "desc" },
    governed: { value: row => row.governed_sessions, firstDirection: "desc" },
  });
  const mappingsRead = new LatestRead();
  let machineGeneration = 0;
  let disposed = false;
  let observedRefreshVersion = 0;
  let refreshVersionInitialized = false;

  const machineOptions = $derived(
    machines.map((name) => ({
      name,
      label: sessions.machineLabel(name),
      displayLabel: sessions.machineLabel(name),
      meta: sessions.machineLabel(name) !== name ? name : undefined,
    })),
  );
  const layoutOptions = $derived(
    [explicitLayout, repoDotWorktreesLayout, patternLayout].map((value) => ({
      value,
      label: derivedLayoutLabel(value),
    })),
  );
  const isDynamicLayout = $derived(layout !== explicitLayout);
  // Apply only does something when an enabled rule, stored or from
  // config.toml, is listed for the machine.
  const canApply = $derived(
    !readOnly &&
      mappingsLoaded &&
      machine !== "" &&
      !applying &&
      mappings.some((mapping) => mapping.enabled),
  );
  const canSave = $derived(
    pathPrefix.trim() !== "" &&
      (layout === explicitLayout
        ? project.trim() !== ""
        : layout !== patternLayout || pattern.trim() !== ""),
  );

  $effect(() => {
    void loadMappings(requestedMachine || undefined);
  });

  $effect(() => {
    if (!refreshVersionInitialized) {
      observedRefreshVersion = refreshVersion;
      refreshVersionInitialized = true;
      return;
    }
    if (refreshVersion === observedRefreshVersion) return;
    observedRefreshVersion = refreshVersion;
    void loadMappings(machine || requestedMachine || undefined);
  });

  async function loadMappings(requestedMachine?: string) {
    if (disposed) return;
    const signal = mappingsRead.begin();
    loading = true;
    mappingsLoaded = false;
    try {
      const res = await DataService.getApiV1DataProjectRules({
            machine: requestedMachine || undefined,
          }, { signal });
      if (!mappingsRead.isCurrent(signal)) return;
      localMachine = res.local_machine;
      machine = res.machine;
      machines = Array.from(new Set([res.machine, ...(res.machines ?? [])]))
        .filter(Boolean);
      mappings = res.rules ?? [];
      mappingsLoaded = true;
      loadError = "";
    } catch (err) {
      if (isAbortError(err) || !mappingsRead.isCurrent(signal)) return;
      loadError = err instanceof Error ? err.message : m.worktree_failed_load();
    } finally {
      if (mappingsRead.finish(signal)) loading = false;
    }
  }

  onDestroy(() => {
    disposed = true;
    mappingsRead.cancel();
  });

  function resetForm() {
    editingId = null;
    editingWasEnabled = false;
    pathPrefix = "";
    layout = explicitLayout;
    project = "";
    pattern = "";
    enabled = true;
    confirmation = null;
  }

  function selectMachine(value: string) {
    if (!value || value === machine) return;
    if (onMachineChange) {
      // The host remounts this component keyed on the machine; the remount
      // resets local state and performs the load, so doing either here would
      // duplicate the work.
      onMachineChange(value);
      return;
    }
    machineGeneration += 1;
    machine = value;
    mappings = [];
    saving = false;
    applying = false;
    applyMessage = "";
    error = "";
    resetForm();
    void loadMappings(value);
  }

  function isCurrentMachine(initiatingMachine: string, generation: number) {
    return !disposed && machine === initiatingMachine && machineGeneration === generation;
  }

  function editMapping(mapping: DbProjectRule) {
    editingId = mapping.id;
    editingWasEnabled = mapping.enabled;
    pathPrefix = mapping.path_prefix;
    layout = mapping.layout || explicitLayout;
    project = mapping.project;
    pattern = mapping.pattern ?? "";
    enabled = mapping.enabled;
    applyMessage = "";
    error = "";
  }

  function mappingInput(): WorktreeMappingRequest | null {
    const input = {
      machine,
      path_prefix: pathPrefix.trim(),
      layout,
      project: isDynamicLayout ? "" : project.trim(),
      pattern: layout === patternLayout ? pattern.trim() : "",
      enabled,
    } satisfies WorktreeMappingRequest;
    return canSave ? input : null;
  }

  async function requestSave() {
    const input = mappingInput();
    if (!input) return;
    if (editingId != null && editingWasEnabled && !input.enabled) {
      confirmation = { kind: "disable", id: editingId, input };
      return;
    }
    await saveMapping(input, editingId);
  }

  async function saveMapping(input: WorktreeMappingRequest, id: number | null) {
    const initiatingMachine = input.machine ?? machine;
    const generation = machineGeneration;
    saving = true;
    error = "";
    applyMessage = "";
    try {
      if (id == null) {
        await SettingsService.postApiV1SettingsWorktreeMappings(input);
      } else {
        await SettingsService.putApiV1SettingsWorktreeMappingsById({ id: String(id) }, input);
      }
      // The mutation committed even if the machine selection has since
      // changed, so the host's cached inventory is stale either way.
      onMutated?.();
      if (!isCurrentMachine(initiatingMachine, generation)) return;
      resetForm();
      await loadMappings(initiatingMachine);
    } catch (err) {
      if (!isCurrentMachine(initiatingMachine, generation)) return;
      error = err instanceof Error ? err.message : m.worktree_failed_save();
    } finally {
      if (isCurrentMachine(initiatingMachine, generation)) saving = false;
    }
  }

  function requestDelete(mapping: DbProjectRule) {
    confirmation = { kind: "delete", mapping };
  }

  async function removeMapping(mapping: DbProjectRule) {
    const initiatingMachine = machine;
    const generation = machineGeneration;
    saving = true;
    error = "";
    applyMessage = "";
    try {
      await SettingsService.deleteApiV1SettingsWorktreeMappingsById({
          id: String(mapping.id),
        });
      onMutated?.();
      if (!isCurrentMachine(initiatingMachine, generation)) return;
      if (editingId === mapping.id) resetForm();
      await loadMappings(initiatingMachine);
    } catch (err) {
      if (!isCurrentMachine(initiatingMachine, generation)) return;
      error = err instanceof Error ? err.message : m.worktree_failed_delete();
    } finally {
      if (isCurrentMachine(initiatingMachine, generation)) saving = false;
    }
  }

  async function confirmChange() {
    const pending = confirmation;
    confirmation = null;
    if (!pending) return;
    if (pending.kind === "delete") {
      await removeMapping(pending.mapping);
    } else {
      await saveMapping(pending.input, pending.id);
    }
  }

  async function applyMappings() {
    if (!canApply) return;
    const initiatingMachine = machine;
    const generation = machineGeneration;
    applying = true;
    error = "";
    applyMessage = "";
    try {
      const res = await SettingsService.postApiV1SettingsWorktreeMappingsApply({ machine: initiatingMachine });
      onMutated?.();
      if (!isCurrentMachine(initiatingMachine, generation)) return;
      applyMessage = m.worktree_apply_result({
        updated: res.updated_sessions,
        matched: res.matched_sessions,
      });
    } catch (err) {
      if (!isCurrentMachine(initiatingMachine, generation)) return;
      error = err instanceof Error ? err.message : m.worktree_failed_apply();
    } finally {
      if (isCurrentMachine(initiatingMachine, generation)) applying = false;
    }
  }

  function derivedLayoutLabel(value: string): string {
    switch (value) {
      case repoDotWorktreesLayout:
        return m.worktree_layout_repo_dot_worktrees({ repo: "repo", branch: "branch" });
      case patternLayout:
        return m.worktree_layout_pattern();
      default:
        return m.worktree_layout_explicit({});
    }
  }

  function fmtUpdated(ts: string): string {
    if (!ts) return "—";
    const d = new Date(ts);
    if (Number.isNaN(d.getTime())) return "—";
    return formatDateTime(d, { dateStyle: "medium" });
  }
</script>

{#snippet confirmationActions()}
  <Button
    label={m.worktree_cancel()}
    tone="neutral"
    surface="outline"
    disabled={saving}
    onclick={() => (confirmation = null)}
  />
  <Button
    label={confirmation?.kind === "delete"
      ? m.worktree_delete_confirm_action()
      : m.worktree_disable_confirm_action()}
    tone="danger"
    surface="solid"
    disabled={saving}
    onclick={confirmChange}
  />
{/snippet}

{#snippet loadFailure()}
  <LoadError
    message={loadError}
    onRetry={() => void loadMappings(machine || requestedMachine || undefined)}
  />
{/snippet}

<section class="rules-view">
  <div class="heading-row">
    <h3>{m.worktree_title()}</h3>
    <p class="description">{m.worktree_description()}</p>
  </div>

  {#if loadError && machine === ""}
    {@render loadFailure()}
  {:else if loading && machine === ""}
    <div class="muted">{m.worktree_loading()}</div>
  {:else}
    <div class="machine-row">
      <span class="label">{m.worktree_machine()}</span>
      <Typeahead
        options={machineOptions}
        value={machine}
        fallbackLabel={sessions.machineLabel(machine || localMachine)}
        placeholder={m.worktree_select_machine()}
        title={m.worktree_select_machine()}
        emptyLabel={m.worktree_no_machines()}
        onselect={selectMachine}
      />
    </div>

    {#if loadError}
      {@render loadFailure()}
    {/if}

    <div class="rules-list" aria-busy={loading}>
      {#if loading && mappings.length === 0 && !loadError}
        <div class="muted">{m.worktree_loading()}</div>
      {:else if mappings.length === 0}
        {#if !loadError}
          <div class="empty">{m.worktree_no_mappings()}</div>
        {/if}
      {:else}
        <div class="table-scroll">
          <!-- A bare kit-ui Table renders the fork's plain <table> without
               kit-ui's table styles. Its columns still sort; `unsorted` only
               lets the fork keep the visible, unsorted Actions header. -->
          <Table bare unsorted class="table">
            <thead>
              <tr>
                <TableHeaderCell label={m.data_rules_col_prefix()} {sort} column="prefix" />
                <TableHeaderCell label={m.data_rules_col_project()} {sort} column="project" />
                <TableHeaderCell label={m.data_rules_col_original()} {sort} column="original" />
                <TableHeaderCell label={m.data_rules_col_enabled()} {sort} column="enabled" />
                <TableHeaderCell label={m.data_rules_col_updated()} {sort} column="updated" />
                <TableHeaderCell label={m.data_rules_col_governed()} {sort} column="governed" numeric />
                {#if !readOnly}
                  <TableHeaderCell label={m.data_rules_col_actions()} />
                {/if}
              </tr>
            </thead>
            <tbody>
              <!-- Mirror-served rules all carry id 0, and two source archives
                   can each publish a rule for the same (machine, path_prefix)
                   pair (see internal/db.GovernedRuleKey and
                   internal/postgres.ListProjectRules), so the key uses the
                   documented replication identity (source_archive_id,
                   path_prefix) instead of id. That pair is unique on SQLite
                   too, since a single archive enforces UNIQUE(machine,
                   path_prefix). A config.toml rule can share a prefix with a
                   stored rule, so the key also names the rule's source. -->
              {#each sort.sort(mappings) as mapping (`${mapping.from_config ? "config" : mapping.source_archive_id}:${mapping.path_prefix}`)}
                <tr class="rule-row" class:disabled={!mapping.enabled}>
                  <td class="col-prefix" title={mapping.path_prefix}
                    >{mapping.path_prefix}{#if mapping.from_config}<Chip
                        size="xs"
                        tone="muted"
                        uppercase={false}
                        class="source-tag"
                        title={m.worktree_config_rule_hint()}>{m.worktree_config_rule()}</Chip
                      >{/if}</td
                  >
                  <td>
                    {#if mapping.project && onSelectProject}
                      <button
                        class="link-btn"
                        title={m.data_rules_view_project({ project: mapping.project })}
                        onclick={() => onSelectProject?.(mapping.project)}
                      >{mapping.project}</button>
                    {:else if mapping.project}
                      <span>{mapping.project}</span>
                    {:else if mapping.pattern}
                      <code class="derived-label">{mapping.pattern}</code>
                    {:else}
                      <span class="derived-label">{derivedLayoutLabel(mapping.layout)}</span>
                    {/if}
                  </td>
                  <td>{mapping.original_project || "—"}</td>
                  <td>{mapping.enabled ? m.worktree_on() : m.worktree_off()}</td>
                  <td>{fmtUpdated(mapping.updated_at)}</td>
                  <td class="col-num">{mapping.governed_sessions}</td>
                  {#if !readOnly && mapping.from_config}
                    <td></td>
                  {:else if !readOnly}
                    <td>
                      <div class="row-actions">
                        <Button
                          size="sm"
                          label={m.worktree_edit()}
                          disabled={loading}
                          onclick={() => editMapping(mapping)}
                        />
                        <Button
                          size="sm"
                          tone="danger"
                          label={m.worktree_delete()}
                          disabled={loading}
                          onclick={() => requestDelete(mapping)}
                        />
                      </div>
                    </td>
                  {/if}
                </tr>
              {/each}
            </tbody>
          </Table>
        </div>
      {/if}
    </div>

    {#if readOnly}
      <p class="warning" role="note">{m.data_rules_read_only()}</p>
    {:else}
      <div class="form-grid">
        <div class="field">
          <span>{m.worktree_layout()}</span>
          <div class="layout-options" role="group" aria-label={m.worktree_layout()}>
            {#each layoutOptions as option (option.value)}
              <Button
                label={option.label}
                tone={layout === option.value ? "info" : "neutral"}
                surface={layout === option.value ? "soft" : "outline"}
                onclick={() => (layout = option.value)}
              />
            {/each}
          </div>
        </div>
        <label class="field">
          <span>{isDynamicLayout ? m.worktree_parent_directory() : m.worktree_path_prefix()}</span>
          <TextInput
            bind:value={pathPrefix}
            block
            ariaLabel={isDynamicLayout ? m.worktree_parent_directory() : m.worktree_path_prefix()}
            placeholder={isDynamicLayout ? "/Users/me" : "/Users/me/project.worktrees"}
          />
          {#if layout === repoDotWorktreesLayout}
            <div class="hint">{m.worktree_parent_directory_hint()}</div>
          {/if}
        </label>
        {#if layout === patternLayout}
          <label class="field">
            <span>{m.worktree_pattern()}</span>
            <TextInput
              bind:value={pattern}
              block
              ariaLabel={m.worktree_pattern()}
              placeholder={`${repoPlaceholder}.*`}
            />
            <div class="hint">{m.worktree_pattern_hint({ placeholder: repoPlaceholder })}</div>
          </label>
        {:else}
          <label class="field">
            <span>{m.worktree_project()}</span>
            <TextInput
              bind:value={project}
              block
              ariaLabel={m.worktree_project()}
              placeholder="project-name"
              disabled={isDynamicLayout}
            />
            <div class="hint">
              {isDynamicLayout ? m.worktree_project_derived() : m.worktree_project_required()}
            </div>
          </label>
        {/if}
        <Checkbox bind:checked={enabled} label={m.worktree_enabled()} />
      </div>
    {/if}

    {#if error}
      <div class="error-text">{error}</div>
    {/if}
    {#if applyMessage}
      <div class="success-text">{applyMessage}</div>
    {/if}

    {#if !readOnly}
      <div class="button-row">
        <Button
          label={saving
            ? m.worktree_saving()
            : editingId == null
              ? m.worktree_add_mapping()
              : m.worktree_save_mapping()}
          tone="info"
          surface="solid"
          disabled={!canSave || saving}
          onclick={requestSave}
        />
        {#if editingId != null}
          <Button label={m.worktree_cancel()} disabled={saving} onclick={resetForm} />
        {/if}
        <Button
          label={applying ? m.worktree_applying() : m.worktree_apply_mappings()}
          disabled={!canApply}
          onclick={applyMappings}
        />
      </div>
    {/if}
  {/if}
</section>

{#if confirmation}
  <!-- `closable` keeps the fork's header close button; kit-ui now hides it
       when a footer is present. -->
  <Modal
    title={confirmation.kind === "delete"
      ? m.worktree_delete_confirm_title()
      : m.worktree_disable_confirm_title()}
    closeLabel={m.worktree_confirmation_close()}
    closable
    tone="danger"
    width="440px"
    onclose={() => (confirmation = null)}
    footer={confirmationActions}
  >
    <p class="confirmation-copy">{m.worktree_change_warning()}</p>
  </Modal>
{/if}

<style>
  .rules-view {
    display: flex;
    flex-direction: column;
    gap: 12px;
    min-width: 0;
  }

  .heading-row {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  h3 {
    margin: 0;
    font-size: 13px;
  }

  .description {
    margin: 0;
    color: var(--text-secondary);
    font-size: 12px;
  }

  .machine-row,
  .button-row,
  .row-actions {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .machine-row {
    justify-content: space-between;
    font-size: 12px;
  }

  .label,
  .field > span {
    color: var(--text-secondary);
    font-size: 12px;
    font-weight: 500;
  }

  .table-scroll {
    max-height: 480px;
    overflow-y: auto;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-sm);
  }

  /* The <table> element belongs to kit-ui's Table, so reach it globally. */
  .table-scroll :global(.table) {
    width: 100%;
    border-collapse: collapse;
    font-size: 11px;
  }

  /* The header cells come from kit-ui TableHeaderCell; the local table
     shell keeps them pinned while the body scrolls. */
  .table-scroll :global(thead th) {
    position: sticky;
    top: 0;
    z-index: 1;
  }

  /* Sorting is upstream's; an unsorted column reserves no arrow slot, so
     the headers keep the fork's widths until a column is sorted. */
  .table-scroll :global(.kit-th__indicator:not(.on)) {
    display: none;
  }

  tbody td {
    padding: 5px 8px;
    border-bottom: 1px solid var(--border-muted);
    color: var(--text-secondary);
    white-space: nowrap;
  }

  .rule-row:last-child td {
    border-bottom: none;
  }

  .rule-row.disabled {
    opacity: 0.65;
  }

  .col-prefix {
    max-width: 260px;
    overflow: hidden;
    text-overflow: ellipsis;
    font-family: var(--font-mono, monospace);
  }

  .col-prefix :global(.source-tag) {
    margin-left: 6px;
  }

  .col-num {
    text-align: right;
    font-family: var(--font-mono);
  }

  .derived-label,
  .hint,
  .muted,
  .empty {
    color: var(--text-muted);
    font-size: 11px;
  }

  .link-btn {
    padding: 0;
    border: none;
    background: none;
    color: var(--accent-blue);
    font: inherit;
    font-size: 11px;
    cursor: pointer;
  }

  .form-grid {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: var(--space-5);
  }

  .field {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    min-width: 0;
  }

  /* Stacked: the long repo_dot_worktrees label does not fit two-up inside a
     one-third-width form column. */
  .layout-options {
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: 4px;
  }

  .warning {
    margin: 0;
    color: var(--accent-orange);
    font-size: 12px;
  }

  .error-text,
  .success-text {
    font-size: 12px;
  }

  .error-text {
    color: var(--accent-red);
  }

  .success-text {
    color: var(--accent-green);
  }

  .confirmation-copy {
    margin: 0;
    color: var(--text-secondary);
    font-size: 13px;
    line-height: 1.5;
  }

  @media (max-width: 760px) {
    .form-grid {
      grid-template-columns: 1fr;
    }
  }
</style>

<script lang="ts">
  import { m } from "../../i18n/index.js";
  import { settings } from "../../stores/settings.svelte.js";
  import GithubTokenForm from "./GithubTokenForm.svelte";
</script>

<div class="github-settings">
  <div class="status-row">
    <span class="status-label">{m.settings_github_status()}</span>
    <span class="status-value" class:configured={settings.githubConfigured}>
      {settings.githubConfigured ? m.settings_github_configured() : m.settings_github_not_configured()}
    </span>
  </div>

  <GithubTokenForm />
</div>

<style>
  .github-settings {
    /* The token form is shared with the Outcomes panel. Here its button
       keeps the size of this page's other primary buttons. */
    --kit-control-height: 30px;
    --kit-control-font-size: 12px;
    display: flex;
    flex-direction: column;
    gap: var(--space-5);
  }

  .status-row {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .status-label {
    font-size: 12px;
    font-weight: 500;
    color: var(--text-secondary);
  }

  .status-value {
    font-size: 12px;
    color: var(--text-muted);
  }

  .status-value.configured {
    color: var(--accent-green);
  }
</style>

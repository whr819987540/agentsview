<script lang="ts">
  import { TextInput } from "@kenn-io/kit-ui";
  import { m } from "../../i18n/index.js";
  import { remoteChange } from "../../stores/remoteChange.svelte.js";
</script>

<h2>{m.app_auth_title()}</h2>
<p>{m.app_auth_description()}</p>
<form onsubmit={(event) => { event.preventDefault(); void remoteChange.authenticate(); }}>
  <TextInput
    class="auth-input"
    type="password"
    ariaLabel={m.app_auth_placeholder()}
    placeholder={m.app_auth_placeholder()}
    bind:value={remoteChange.token}
  />
  <button
    type="submit"
    class="auth-btn"
    disabled={remoteChange.pending || !remoteChange.token.trim()}
  >
    {m.app_auth_authenticate()}
  </button>
</form>
<button
  type="button"
  class="auth-disconnect"
  disabled={remoteChange.pending}
  onclick={remoteChange.reset}
>
  {m.app_auth_disconnect_reset()}
</button>

<!-- The fork keeps its own look for this prompt: a 34px mono field, a blue
     button, and a plain underlined reset link. -->
<style>
  h2 {
    font-size: 18px;
    font-weight: 600;
    color: var(--text-primary);
    margin: 0 0 8px;
  }

  p {
    font-size: 13px;
    color: var(--text-muted);
    margin: 0 auto 20px;
    max-width: 400px;
  }

  form {
    display: flex;
    gap: 8px;
    max-width: 400px;
    margin: 0 auto;
  }

  form :global(.auth-input.kit-text-input) {
    flex: 1;
    height: 34px;
    font-family: var(--font-mono, monospace);
  }

  .auth-btn {
    height: 34px;
    padding: 0 16px;
    border-radius: var(--radius-sm);
    font-size: 13px;
    font-weight: 500;
    color: var(--accent-blue-foreground);
    background: var(--accent-blue);
    border: none;
    cursor: pointer;
    white-space: nowrap;
  }

  .auth-btn:disabled {
    opacity: var(--opacity-disabled);
    cursor: default;
  }

  .auth-btn:hover:not(:disabled) {
    opacity: 0.9;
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

<script lang="ts">
  import { useConsumedToken } from "./helpers.svelte";
  import AuthShell from "./AuthShell.svelte";
  import SetupForm from "./SetupForm.svelte";

  const token = useConsumedToken();
</script>

{#if !token}
  <AuthShell title="Set up Owlee" subtitle="The first account becomes the owner of this install.">
    <p class="text-sm text-[var(--ui-fg-faint)]">
      Open the setup link in the server logs. Restart the server to print a new one. The account you create there becomes the owner.
    </p>
    {#snippet footer()}Already set up? <a data-route class="auth-text-link" href="/login">Sign in</a>{/snippet}
  </AuthShell>
{:else}
  <AuthShell
    title="Create the owner account"
    subtitle="This account manages the install. Setup can only be completed once."
  >
    <SetupForm {token} />
    {#snippet footer()}Already set up? <a data-route class="auth-text-link" href="/login"> Sign in </a>{/snippet}
  </AuthShell>
{/if}

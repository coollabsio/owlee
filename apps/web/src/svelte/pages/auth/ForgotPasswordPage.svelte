<script lang="ts">
  import { requestRecovery } from "@/lib/api";
  import AuthShell from "./AuthShell.svelte";
  import EmailLinkForm from "./EmailLinkForm.svelte";
</script>

<AuthShell title="Reset your password" subtitle="We email a link to set a new password.">
  <EmailLinkForm submitLabel="Send reset link" request={requestRecovery}>
    {#snippet sent(email: string)}If an account exists for <span class="text-[var(--ui-fg)]">{email}</span>, we sent a
      link to reset its password. It works for one hour.{/snippet}
  </EmailLinkForm>
  {#snippet footer()}Remembered it? <a data-route class="auth-text-link" href="/login">Sign in</a>{/snippet}
</AuthShell>

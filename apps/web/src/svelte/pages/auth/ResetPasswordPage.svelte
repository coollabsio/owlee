<script lang="ts">
  import { completeRecovery } from "@/lib/api";
  import { useConsumedToken } from "./helpers.svelte";
  import MissingLink from "./MissingLink.svelte";
  import AuthShell from "./AuthShell.svelte";
  import TokenPasswordForm from "./TokenPasswordForm.svelte";

  const token = useConsumedToken();
</script>

<AuthShell title="Set a new password" subtitle="Every other device is signed out.">
  {#if token}
    <TokenPasswordForm
      submitLabel="Set password"
      restart={{ to: "/forgot-password", label: "Request a new reset link" }}
      submit={(password) => completeRecovery({ token, password })}
    />
  {:else}
    <MissingLink to="/forgot-password" label="Request a new reset link" />
  {/if}
  {#snippet footer()}Remembered it? <a data-route class="auth-text-link" href="/login">Sign in</a>{/snippet}
</AuthShell>

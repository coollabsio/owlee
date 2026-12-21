<script lang="ts">
  import { completeRegistration } from "@/lib/api";
  import { useConsumedToken } from "./helpers.svelte";
  import MissingLink from "./MissingLink.svelte";
  import AuthShell from "./AuthShell.svelte";
  import TokenPasswordForm from "./TokenPasswordForm.svelte";

  const token = useConsumedToken();
</script>

<AuthShell title="Finish your account" subtitle="Choose a name and a password.">
  {#if token}
    <TokenPasswordForm
      withName
      submitLabel="Create account"
      restart={{ to: "/register", label: "Request a new sign-up link" }}
      submit={(password, displayName) =>
        completeRegistration({ token, password, display_name: displayName || undefined })}
    />
  {:else}
    <MissingLink to="/register" label="Request a new sign-up link" />
  {/if}
  {#snippet footer()}Already registered? <a data-route class="auth-text-link" href="/login">Sign in</a>{/snippet}
</AuthShell>

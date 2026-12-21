<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api, requestRegistration } from "@/lib/api";
  import type { Meta } from "@/lib/api";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import AuthShell from "./AuthShell.svelte";
  import EmailLinkForm from "./EmailLinkForm.svelte";

  const meta = createQuery(() => ({ queryKey: ["meta"], queryFn: () => api<Meta>("/api/meta") }));
</script>

{#if meta.isLoading}
  <AuthShell title="Create an account" subtitle="Checking registration." footer={null}>
    <div class="space-y-3" aria-busy="true">
      <Skeleton className="h-8 w-full" /><Skeleton className="h-8 w-full" /><Skeleton className="h-8 w-32" />
    </div>
  </AuthShell>
{:else}{#if !meta.data?.signup_open}
    <AuthShell title="Registration is closed" subtitle="This Owlee does not accept public sign-up.">
      <p class="text-sm text-[var(--ui-fg-faint)]">
        The first account is created from the one-time setup link printed by the server. The root user can open
        registration in Admin after a mail server is saved.
      </p>
      {#snippet footer()}Already have an account? <a data-route class="auth-text-link" href="/login">
          Sign in
        </a>{/snippet}
    </AuthShell>
  {:else}
    <AuthShell title="Create an account" subtitle="Public registration is open on this install.">
      <EmailLinkForm submitLabel="Send sign-up link" request={requestRegistration}>
        {#snippet sent(email: string)}We sent a message to <span class="text-[var(--ui-fg)]">{email}</span>. Open the
          link inside to continue. It works for 24 hours.{/snippet}
      </EmailLinkForm>
      {#snippet footer()}Already registered? <a data-route class="auth-text-link" href="/login"> Sign in </a>{/snippet}
    </AuthShell>
  {/if}
{/if}

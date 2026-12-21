<script lang="ts">
  import { createMutation, createQuery } from "@tanstack/svelte-query";
  import { ApiError, api, loginPath, signOut } from "@/lib/api";
  import type { InvitationLookup, Meta } from "@/lib/api";
  import { useMe, switchWorkspace } from "@/svelte/lib/workspace.svelte";
  import { route, navigate } from "@/svelte/lib/router.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import AuthShell from "@/svelte/pages/auth/AuthShell.svelte";
  import InviteSignUpForm from "./InviteSignUpForm.svelte";

  const { token = "" } = $derived(route.params);

  const here = $derived(`/invite/${token}`);
  const me = useMe();
  const meta = createQuery(() => ({ queryKey: ["meta"], queryFn: () => api<Meta>("/api/meta") }));
  const invite = createQuery(() => ({
    queryKey: ["invitation", token],
    queryFn: () => api<InvitationLookup>(`/api/invitations/${encodeURIComponent(token)}`),
  }));
  const accept = createMutation(() => ({
    mutationFn: () =>
      api<{ workspace_id: string }>(`/api/invitations/${encodeURIComponent(token)}/accept`, { method: "POST" }),
    onSuccess: ({ workspace_id }) => {
      navigate("/", { replace: true });
      switchWorkspace(workspace_id);
    },
  }));
  const { workspace_name, email, role, account_exists, can_register } = $derived(invite.data!);
  const user = $derived(me.data);
  const signedOut = $derived(me.error instanceof ApiError && me.error.status === 401);
  const wrongAccount = $derived(user != null && user.email.toLowerCase() !== email.toLowerCase());
</script>

{#if invite.isLoading || me.isLoading}
  <AuthShell title="Invitation" subtitle="Checking the link." footer={null}>
    <p class="text-sm text-[var(--ui-fg-faint)]">Opening…</p>
  </AuthShell>
{:else}{#if !invite.data}
    <AuthShell title="Invitation not found" subtitle="The link is invalid, expired, revoked, or already used.">
      <p class="text-sm text-[var(--ui-fg-faint)]">Ask the person who invited you for a new link.</p>
      {#snippet footer()}<a data-route class="auth-text-link" href="/">Go to Owlee</a>{/snippet}
    </AuthShell>
  {:else}
    <AuthShell
      title={`Join ${workspace_name}`}
      subtitle={`You are invited as ${role === "admin" ? "an admin" : "a member"}. The invite is for ${email}.`}
      footer={null}
    >
      {#if user}
        <div class="space-y-4">
          <p class="text-sm text-[var(--ui-fg-faint)]">
            Signed in as <span class="text-[var(--ui-fg)]">{user.email}</span>.{wrongAccount
              ? ` Sign in as ${email} to accept this invite.`
              : ""}
          </p>
          {#if wrongAccount}
            <Button class="w-full" onclick={() => void signOut().then(() => navigate(loginPath(here)))}>
              Sign out and switch account
            </Button>
          {/if}
          <ErrorText error={accept.error} /><Button
            class="w-full"
            variant="primary"
            disabled={accept.isPending || wrongAccount}
            onclick={() => accept.mutate()}
          >
            {accept.isPending ? "Joining…" : `Accept and open ${workspace_name}`}
          </Button>
        </div>
      {:else}{#if signedOut && can_register}
          <InviteSignUpForm {token} workspaceName={workspace_name} />
        {:else}{#if signedOut && !account_exists}{#if meta.data?.signup_open}
              <div class="space-y-4">
                <p class="text-sm text-[var(--ui-fg-faint)]">
                  {email} has no account yet. Register with that address, then open this link again.
                </p>
                <a data-route class="button button-highlighted w-full" href="/register">Register</a>
              </div>
            {:else}<p class="text-sm text-[var(--ui-fg-faint)]">
                {email} has no account yet, and registration is closed. Ask an installation admin to create an account for
                {email}, or to send you a new invite. Then open the link again.
              </p>
            {/if}
          {:else}{#if signedOut}<a data-route class="button button-highlighted w-full" href={loginPath(here)}>
                Sign in to accept
              </a>{:else}
              <ErrorText error={me.error} />
            {/if}
          {/if}
        {/if}
      {/if}
    </AuthShell>
  {/if}
{/if}

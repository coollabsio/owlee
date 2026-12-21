<script lang="ts">
  import { createMutation } from "@tanstack/svelte-query";
  import { createWorkspace, signOut } from "@/lib/api";
  import { useMe, switchWorkspace } from "@/svelte/lib/workspace.svelte";
  import { navigate } from "@/svelte/lib/router.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import AuthShell from "@/svelte/pages/auth/AuthShell.svelte";
  import Navigate from "@/svelte/Navigate.svelte";

  const me = useMe();
  let name = $state("");

  const create = createMutation(() => ({
    mutationFn: () => createWorkspace(name.trim()),
    onSuccess: (workspace) => {
      navigate("/", { replace: true });
      switchWorkspace(workspace.id);
    },
  }));
  async function leave() {
    await signOut();
    navigate("/login");
  }
  function submit(event: Event) {
    event.preventDefault();
    create.mutate();
  }
</script>

{#if (me.data?.workspaces.length ?? 0) > 0}
  <Navigate to="/" replace />
{:else}
  <AuthShell
    title="Create a workspace"
    subtitle="Monitors, apps, and sites live in a workspace. You can invite others to it later."
  >
    <form class="space-y-4" onsubmit={submit}>
      <Field label="Workspace name">
        <Input
          required
          autofocus
          value={name}
          oninput={(event) => (name = event.currentTarget.value)}
          placeholder="Acme"
        />
      </Field><ErrorText error={create.error} /><Button
        class="w-full"
        variant="primary"
        type="submit"
        disabled={create.isPending || !name.trim()}
      >
        {create.isPending ? "Creating…" : "Create workspace"}
      </Button>
      <p class="text-[13px] text-[var(--ui-fg-faint)]">
        Joining a team instead? Open the invite link someone sent you. It adds you to their workspace.
      </p>
    </form>
    {#snippet footer()}Signed in as {me.data?.email}.{" "}<button
        type="button"
        class="auth-text-link"
        onclick={() => void leave()}
      >
        Sign out
      </button>
    {/snippet}
  </AuthShell>
{/if}

<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { User } from "@/lib/api";
  import { switchWorkspace } from "@/svelte/lib/workspace.svelte";
  import { navigate } from "@/svelte/lib/router.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let { token, workspaceName }: { token: string; workspaceName: string } = $props();

  const client = useQueryClient();
  let displayName = $state("");

  let password = $state("");

  let fields = $state<Record<string, string>>({});

  const register = createMutation(() => ({
    mutationFn: () =>
      api<User>(`/api/invitations/${encodeURIComponent(token)}/register`, {
        method: "POST",
        body: JSON.stringify({ password, display_name: displayName || undefined }),
      }),
    onSuccess: (user) => {
      client.clear();
      navigate("/", { replace: true });
      // A new account has exactly one workspace, the one it was invited to.
      if (user.workspaces[0]) switchWorkspace(user.workspaces[0].id);
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    register.mutate();
  }
</script>

<form class="space-y-4" onsubmit={submit}>
  <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
    Choose a name and a password to create your account and join.
  </p>
  <Field label="Name" error={fields.display_name}>
    <Input
      value={displayName}
      oninput={(event) => (displayName = event.currentTarget.value)}
      placeholder="Andras Bacsai"
    />
  </Field><Field label="Password" hint="12+ characters" error={fields.password}>
    <Input
      type="password"
      required
      autocomplete="new-password"
      value={password}
      oninput={(event) => (password = event.currentTarget.value)}
    />
  </Field><ErrorText error={Object.keys(fields).length ? null : register.error} /><Button
    class="w-full"
    variant="primary"
    type="submit"
    disabled={register.isPending}
  >
    {#if register.isPending}
      <Spinner />Working…{:else}{`Create account and join ${workspaceName}`}{/if}
  </Button>
</form>

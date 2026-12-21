<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { User } from "@/lib/api";
  import { navigate } from "@/svelte/lib/router.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let { token }: { token: string } = $props();

  const client = useQueryClient();
  let email = $state("");

  let password = $state("");

  let displayName = $state("");

  let fields = $state<Record<string, string>>({});

  const mutation = createMutation(() => ({
    mutationFn: () =>
      api<User>("/api/setup/complete", {
        method: "POST",
        body: JSON.stringify({
          token,
          email,
          password,
          display_name: displayName,
        }),
      }),
    onSuccess: () => {
      client.clear();
      navigate("/");
    },
    onError: (error) => {
      fields = error instanceof ApiError ? (error.fields ?? {}) : {};
    },
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    mutation.mutate();
  }
</script>

<form class="space-y-4" onsubmit={submit}>
  <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
    This account becomes the owner. Keep the password. The setup link works once.
  </p>
  <Field label="Name" error={fields.display_name}>
    <Input
      value={displayName}
      oninput={(event) => (displayName = event.currentTarget.value)}
      placeholder="Andras Bacsai"
    />
  </Field><Field label="Email" error={fields.email}>
    <Input
      type="email"
      required
      value={email}
      oninput={(event) => (email = event.currentTarget.value)}
      placeholder="you@coollabs.io"
    />
  </Field><Field label="Password" hint="12+ characters" error={fields.password}>
    <Input type="password" required value={password} oninput={(event) => (password = event.currentTarget.value)} />
  </Field><ErrorText error={mutation.error} /><Button
    class="w-full"
    variant="primary"
    type="submit"
    disabled={mutation.isPending}
  >
    {#if mutation.isPending}
      <Spinner />Working…{:else}{"Create owner account"}{/if}
  </Button>
</form>

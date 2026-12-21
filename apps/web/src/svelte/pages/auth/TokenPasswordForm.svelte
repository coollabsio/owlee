<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError } from "@/lib/api";
  import type { User } from "@/lib/api";
  import { navigate } from "@/svelte/lib/router.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let {
    withName = false,
    submitLabel,
    restart,
    submit: send,
  }: {
    withName?: boolean;
    submitLabel: string;
    restart: { to: string; label: string };
    submit: (password: string, displayName: string) => Promise<User>;
  } = $props();

  const client = useQueryClient();
  let password = $state("");

  let displayName = $state("");

  let fields = $state<Record<string, string>>({});

  const mutation = createMutation(() => ({
    mutationFn: () => send(password, displayName),
    onSuccess: () => {
      client.clear();
      navigate("/", { replace: true });
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    mutation.mutate();
  }
</script>

{#if fields.token}<p class="text-sm text-[var(--ui-fg-faint)]">
    This link is invalid, expired, or already used. <a data-route class="auth-text-link" href={restart.to}>
      {restart.label}
    </a>
  </p>
{:else}<form class="space-y-4" onsubmit={submit}>
    {#if withName}
      <Field label="Name" error={fields.display_name}>
        <Input
          value={displayName}
          oninput={(event) => (displayName = event.currentTarget.value)}
          placeholder="Andras Bacsai"
        />
      </Field>
    {/if}
    <Field label="Password" hint="12+ characters" error={fields.password}>
      <Input
        type="password"
        required
        autocomplete="new-password"
        value={password}
        oninput={(event) => (password = event.currentTarget.value)}
      />
    </Field><ErrorText error={mutation.error} /><Button
      class="w-full"
      variant="primary"
      type="submit"
      disabled={mutation.isPending}
    >
      {#if mutation.isPending}
        <Spinner />Working…{:else}{submitLabel}{/if}
    </Button>
  </form>{/if}

<script lang="ts">
  import { createMutation } from "@tanstack/svelte-query";
  import { ApiError } from "@/lib/api";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let {
    submitLabel,
    request,
    sent,
  }: {
    submitLabel: string;
    request: (email: string) => Promise<unknown>;
    sent: import("svelte").Snippet<[string]>;
  } = $props();
  let email = $state("");

  let fields = $state<Record<string, string>>({});

  const mutation = createMutation(() => ({
    mutationFn: () => request(email),
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    mutation.mutate();
  }
</script>

{#if mutation.isSuccess}
  <div class="space-y-2">
    <p class="text-sm font-medium text-[var(--ui-fg)]">Check your email</p>
    <p class="text-sm text-[var(--ui-fg-faint)]">{@render sent(email)}</p>
  </div>
{:else}<form class="space-y-4" onsubmit={submit}>
    <Field label="Email" error={fields.email}>
      <Input
        type="email"
        required
        value={email}
        oninput={(event) => (email = event.currentTarget.value)}
        placeholder="you@coollabs.io"
      />
    </Field><ErrorText error={mutation.error} /><Button
      class="w-full"
      variant="primary"
      type="submit"
      disabled={mutation.isPending}
    >
      {#if mutation.isPending}
        <Spinner />Sending…{:else}{submitLabel}{/if}
    </Button>
  </form>{/if}

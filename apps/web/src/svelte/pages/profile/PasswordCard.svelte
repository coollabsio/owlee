<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, changePassword } from "@/lib/api";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";

  const client = useQueryClient();
  let current = $state("");

  let next = $state("");

  let confirm = $state("");

  let fields = $state<Record<string, string>>({});

  const formId = $props.id();
  const save = createMutation(() => ({
    mutationFn: () => changePassword({ current_password: current, new_password: next }),
    onSuccess: () => {
      current = "";
      next = "";
      confirm = "";
      fields = {};
      void client.invalidateQueries({ queryKey: ["auth-sessions"] });
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  function submit(event: Event) {
    event.preventDefault();
    if (next !== confirm) {
      save.reset();
      fields = { confirm: "The new password confirmation does not match." };
      return;
    }
    fields = {};
    save.mutate();
  }
</script>

<LayerCard title="Password" info="Other devices will be signed out.">
  <form id={formId} class="grid gap-4 sm:grid-cols-2" onsubmit={submit}>
    <div class="sm:col-span-2">
      <Field label="Current password" error={fields.current_password}>
        <Input
          type="password"
          required
          autocomplete="current-password"
          value={current}
          oninput={(event) => (current = event.currentTarget.value)}
        />
      </Field>
    </div>
    <Field label="New password" hint="12+ characters" error={fields.new_password}>
      <Input
        type="password"
        required
        autocomplete="new-password"
        value={next}
        oninput={(event) => (next = event.currentTarget.value)}
      />
    </Field><Field label="Confirm new password" error={fields.confirm}>
      <Input
        type="password"
        required
        autocomplete="new-password"
        aria-invalid={fields.confirm ? true : undefined}
        value={confirm}
        oninput={(event) => (confirm = event.currentTarget.value)}
      />
    </Field>
    {#if save.isSuccess}<p class="text-xs text-[var(--ui-fg-faint)] sm:col-span-2">
        Password changed. Other devices are signed out.
      </p>
    {/if}
    {#if save.error && Object.keys(fields).length === 0}
      <div class="sm:col-span-2">
        <ErrorText error={save.error} />
      </div>
    {/if}
  </form>
  {#snippet actions()}
    <Button type="submit" form={formId} disabled={save.isPending}>
      {#if save.isPending}
        <Spinner />Saving…{:else}{"Change password"}{/if}
    </Button>
  {/snippet}
</LayerCard>

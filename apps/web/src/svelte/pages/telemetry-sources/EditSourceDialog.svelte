<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError } from "@/lib/api";
  import type { TelemetrySource } from "@/lib/logs";
  import { patchSource } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let { kind, source, onClose }: { kind: "rename" | "quota"; source: TelemetrySource; onClose: () => void } = $props();
  const client = useQueryClient();
  let value = $state(
    untrack(() => (kind === "rename" ? source.name : source.dailyQuota === null ? "" : String(source.dailyQuota))),
  );

  const save = createMutation(() => ({
    mutationFn: () => {
      const trimmed = value.trim();
      return patchSource(
        source.id,
        kind === "rename" ? { name: trimmed } : { dailyQuota: trimmed === "" ? null : Number(trimmed) },
      );
    },
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["telemetry-sources"] });
      onClose();
    },
  }));
  const field = $derived(kind === "rename" ? "name" : "dailyQuota");
  const fields = $derived(save.error instanceof ApiError ? (save.error.fields ?? {}) : {});
  const fieldError = $derived(fields[field] ?? fields.daily_quota);
  function submit(event: Event) {
    event.preventDefault();
    save.mutate();
  }
</script>

<Dialog
  open
  title={kind === "rename" ? "Rename source" : "Daily quota"}
  description={kind === "rename"
    ? undefined
    : "Items per day across logs, spans, and metric points. Empty inherits the instance default."}
  {onClose}
>
  <form id="edit-source" class="flex flex-col gap-3" onsubmit={submit}>
    <Field label={kind === "rename" ? "Name" : "Items per day"} error={fieldError}>
      {#if kind === "rename"}
        <Input {value} required oninput={(event) => (value = event.currentTarget.value)} />
      {:else}
        <Input
          inputmode="numeric"
          pattern="[0-9]*"
          title="A whole number"
          placeholder="Inherit"
          {value}
          oninput={(event) => (value = event.currentTarget.value)}
        />
      {/if}
    </Field>
    {#if !fieldError}
      <ErrorText error={save.error} />
    {/if}
  </form>
  {#snippet footer()}
    <Button type="button" onclick={onClose}>Cancel</Button><Button
      type="submit"
      form="edit-source"
      variant="highlighted"
      disabled={save.isPending}
    >
      {#if save.isPending}
        <Spinner />Saving…{:else}{"Save"}{/if}
    </Button>
  {/snippet}
</Dialog>

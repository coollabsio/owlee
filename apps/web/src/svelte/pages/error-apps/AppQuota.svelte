<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { ErrorApp } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { intakeSummary } from "@/svelte/lib/time.svelte";
  import { resetWhen } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  let { app }: { app: ErrorApp } = $props();
  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  let value = $state(untrack(() => (app.quotaOverride == null ? "" : String(app.quotaOverride))));

  const save = createMutation(() => ({
    mutationFn: (daily: number | null) =>
      api<ErrorApp>(`/api/error-apps/${app.id}/quota`, {
        method: "PUT",
        body: JSON.stringify({ daily_quota: daily }),
      }),
    onSuccess: (data) => {
      client.setQueryData(["app", app.id], data);
      value = data.quotaOverride == null ? "" : String(data.quotaOverride);
      void client.invalidateQueries({ queryKey: ["apps"] });
      void client.invalidateQueries({ queryKey: ["dashboard"] });
    },
  }));
  const inherited = $derived(app.quotaOverride == null);
</script>

{#snippet cardActions()}
  <StatusBadge tone="error">Cap reached</StatusBadge>
{/snippet}
<LayerCard
  title="Daily cap"
  description={inherited
    ? canEdit
      ? "Empty inherits the number from Admin → Ingest quotas."
      : "This app uses the instance default cap."
    : "This app uses its own cap instead of the instance default."}
  actions={app.quotaExceeded ? cardActions : undefined}
>
  <p class="mb-3 text-[0.8125rem] text-[var(--ui-fg-faint)]">
    {app.usedToday.toLocaleString()} of {app.dailyQuota.toLocaleString()} errors accepted today.{app.quotaExceeded
      ? " Further events are rejected until the counter resets."
      : ""} Resets {resetWhen(app.resetsAt)}.
  </p>
  <p class="mb-3 text-[13px] text-[var(--ui-fg-faint)]">{intakeSummary(app.intake)}</p>
  {#if canEdit}<form
      class="flex flex-col gap-3 sm:flex-row sm:items-end"
      onsubmit={(event) => {
        event.preventDefault();
        const trimmed = value.trim();
        save.mutate(trimmed === "" ? null : Number(trimmed));
      }}
    >
      <div class="sm:w-56">
        <Field label="Errors per day">
          <Input
            inputmode="numeric"
            pattern="[0-9]*"
            title="A whole number"
            placeholder="Inherit"
            {value}
            oninput={(event) => (value = event.currentTarget.value)}
          />
        </Field>
      </div>
      <Button variant="highlighted" type="submit" disabled={save.isPending}>
        {#if save.isPending}
          <Spinner />Saving…{:else}{"Save cap"}{/if}
      </Button>
      {#if app.quotaOverride != null}
        <Button type="button" disabled={save.isPending} onclick={() => save.mutate(null)}>Inherit</Button>
      {/if}
    </form>{/if}
  {#if save.error}<p class="field-error">{(save.error as Error).message}</p>
  {/if}
</LayerCard>

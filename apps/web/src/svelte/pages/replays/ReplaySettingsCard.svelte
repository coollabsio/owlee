<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { api, ApiError } from "@/lib/api";
  import type { ErrorApp } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { bytesToMb, formatBytes, mbToBytes, REPLAY_PRIVACY_TEXT } from "@/lib/replay";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import Switch from "@/svelte/components/ui/Switch.svelte";
  let { app }: { app: ErrorApp } = $props();
  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  const settings = $derived(app.replays);
  let enabled = $state(untrack(() => settings.enabled));
  function setEnabled(next: typeof enabled) {
    enabled = next;
  }
  let dailyMb = $state(untrack(() => String(bytesToMb(settings.dailyBytes))));

  let hourly = $state(untrack(() => String(settings.hourlyLimit)));

  const save = createMutation(() => ({
    mutationFn: () =>
      api<ErrorApp>(`/api/error-apps/${app.id}/replays-settings`, {
        method: "PUT",
        body: JSON.stringify({ enabled, dailyBytes: mbToBytes(Number(dailyMb)), hourlyLimit: Number(hourly) }),
      }),
    onSuccess: async (data) => {
      client.setQueryData(["app", app.id], data);
      await client.invalidateQueries({ queryKey: ["replays"] });
    },
  }));
  const fields = $derived(save.error instanceof ApiError ? (save.error.fields ?? {}) : {});
  const dailyError = $derived(fields.daily_bytes ?? fields.dailyBytes);
  const hourlyError = $derived(fields.hourly_limit ?? fields.hourlyLimit);
</script>

<LayerCard title="Session replay" info="Stores recordings that the browser SDK sends. Off until an editor turns it on.">
  <form
    class="flex flex-col gap-4"
    onsubmit={(event) => {
      event.preventDefault();
      save.mutate();
    }}
  >
    <div class="flex items-center justify-between gap-4">
      <div>
        <p class="text-[0.8125rem] text-[var(--ui-fg)]">Store replays</p>
        <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">{REPLAY_PRIVACY_TEXT}</p>
      </div>
      <Switch aria-label="Store replays" checked={enabled} disabled={!canEdit} onCheckedChange={setEnabled} />
    </div>
    <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
      {formatBytes(settings.todayBytes)} stored today. {settings.hourReplays.toLocaleString()} new {settings.hourReplays ===
      1
        ? "replay"
        : "replays"} this hour.{" "}{formatBytes(settings.totalBytes)} stored in total.
    </p>
    <div class="grid gap-3 sm:grid-cols-2">
      <Field label="Storage per day (MB)" hint="1 MB to 100 GB" error={dailyError}>
        <Input
          inputmode="decimal"
          value={dailyMb}
          readonly={!canEdit}
          oninput={(event) => (dailyMb = event.currentTarget.value)}
        />
      </Field><Field label="New replays per hour" hint="1 to 100,000" error={hourlyError}>
        <Input
          inputmode="numeric"
          value={hourly}
          readonly={!canEdit}
          oninput={(event) => (hourly = event.currentTarget.value)}
        />
      </Field>
    </div>
    {#if canEdit}
      <div>
        <Button variant="highlighted" type="submit" disabled={save.isPending}>
          {#if save.isPending}
            <Spinner />Saving…{:else}{"Save replay settings"}{/if}
        </Button>
      </div>
    {/if}
    {#if save.error && !dailyError && !hourlyError}
      <ErrorText error={save.error} />
    {/if}
  </form>
  {#snippet actions()}<a data-route class="button is-sm" href={`/errors/replays?app=${app.id}`}>
      View replays
    </a>{/snippet}
</LayerCard>

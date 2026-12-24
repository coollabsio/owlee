<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { api, ApiError } from "@/lib/api";
  import type { ErrorApp } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import Switch from "@/svelte/components/ui/Switch.svelte";
  import Textarea from "@/svelte/components/ui/Textarea.svelte";
  let { app }: { app: ErrorApp } = $props();
  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  let domains = $state(untrack(() => app.allowedDomains.join("\n")));

  let filters = $state(untrack(() => app.inboundFilters));

  let spike = $state(untrack(() => app.spikeProtection));
  function setSpike(next: typeof spike) {
    spike = next;
  }
  let checkIns = $state(untrack(() => app.acceptCheckIns));
  function setCheckIns(next: typeof checkIns) {
    checkIns = next;
  }
  const save = createMutation(() => ({
    mutationFn: () =>
      api<ErrorApp>(`/api/error-apps/${app.id}/protection`, {
        method: "PUT",
        body: JSON.stringify({
          allowedDomains: domains.split("\n"),
          inboundFilters: filters,
          spikeProtection: spike,
          acceptCheckIns: checkIns,
        }),
      }),
    onSuccess: (data) => client.setQueryData(["app", app.id], data),
  }));
  const fields = $derived(save.error instanceof ApiError ? (save.error.fields ?? {}) : {});
  const toggle = (id: string, on: boolean) =>
    (filters = on ? [...filters, id] : filters.filter((value) => value !== id));
</script>

<LayerCard title="Ingest protection" info="Keeps noise and floods from filling issues and spending the daily cap.">
  <form
    class="flex flex-col gap-4"
    onsubmit={(event) => {
      event.preventDefault();
      save.mutate();
    }}
  >
    <Field
      label="Allowed domains"
      hint="One per line. A domain also allows its subdomains. Empty allows every origin. Requests without an Origin, such as from server SDKs, always pass."
      error={fields.allowed_domains}
    >
      <Textarea
        rows={3}
        placeholder="example.com"
        value={domains}
        readonly={!canEdit}
        oninput={(event) => (domains = event.currentTarget.value)}
      />
    </Field>
    <div class="flex flex-col gap-3">
      <span class="text-[0.8125rem] font-medium text-[var(--ui-fg)]">
        Inbound filters
      </span>{#each app.filterOptions as option}
        <div class="flex items-center justify-between gap-4">
          <div>
            <p class="text-[0.8125rem] text-[var(--ui-fg)]">{option.label}</p>
            <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">{option.description}</p>
          </div>
          <Switch
            aria-label={option.label}
            checked={filters.includes(option.id)}
            disabled={!canEdit}
            onCheckedChange={(on) => toggle(option.id, on)}
          />
        </div>
      {/each}
      {#if fields.inbound_filters}<p class="field-error">{fields.inbound_filters}</p>
      {/if}
    </div>
    <div class="flex items-center justify-between gap-4">
      <div>
        <p class="text-[0.8125rem] text-[var(--ui-fg)]">Spike protection</p>
        <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
          {app.usedThisHour.toLocaleString()} of {app.spikeLimit.toLocaleString()} this hour. The hourly limit is the larger
          of 1/24 of the daily cap and three times the average plus three standard deviations of the past week's hours.
        </p>
      </div>
      <Switch aria-label="Spike protection" checked={spike} disabled={!canEdit} onCheckedChange={setSpike} />
    </div>
    <div class="flex items-center justify-between gap-4">
      <div>
        <p class="text-[0.8125rem] text-[var(--ui-fg)]">Accept cron check-ins</p>
        <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
          Sentry SDK cron check-ins create and update heartbeat monitors in this project. The DSN key is public in
          browser code, so turn this on only for apps that run jobs.
        </p>
      </div>
      <Switch
        aria-label="Accept cron check-ins"
        checked={checkIns}
        disabled={!canEdit}
        onCheckedChange={setCheckIns}
      />
    </div>
    {#if canEdit}
      <div>
        <Button variant="highlighted" type="submit" disabled={save.isPending}>
          {#if save.isPending}
            <Spinner />Saving…{:else}{"Save protection"}{/if}
        </Button>
      </div>
    {/if}
    {#if save.error && !fields.allowed_domains && !fields.inbound_filters}
      <ErrorText error={save.error} />
    {/if}
  </form>
</LayerCard>

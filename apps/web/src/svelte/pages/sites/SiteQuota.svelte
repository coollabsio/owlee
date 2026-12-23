<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "@/svelte/Notifications.svelte";
  import { api } from "@/lib/api";
  import type { InsightSite } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { intakeSummary } from "@/svelte/lib/time.svelte";
  import { resetWhen } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  let { site }: { site: InsightSite } = $props();
  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  let value = $state(untrack(() => (site.quota_override == null ? "" : String(site.quota_override))));

  const save = createMutation(() => ({
    mutationFn: (daily: number | null) =>
      api<InsightSite>(`/api/sites/${site.id}/quota`, {
        method: "PUT",
        body: JSON.stringify({ daily_quota: daily }),
      }),
    onSuccess: async (data) => {
      toast.success("Daily cap saved");
      value = data.quota_override == null ? "" : String(data.quota_override);
      await client.invalidateQueries({ queryKey: ["sites"] });
      await client.invalidateQueries({ queryKey: ["dashboard"] });
    },
  }));
</script>

<LayerCard title="Daily cap" info="A safety valve against floods, not a bill.">
  <p class={`mb-3 text-[0.8125rem] ${site.quota_exceeded ? "text-[var(--ui-error)]" : "text-[var(--ui-fg-faint)]"}`}>
    {site.used_today.toLocaleString()} of {site.daily_quota.toLocaleString()} events today{site.quota_override == null
      ? " (instance default)"
      : " (this site)"}{site.quota_exceeded ? ". Further events are rejected until the counter resets." : "."} Resets {resetWhen(
      site.resets_at,
    )}.
  </p>
  <p class="mb-3 text-[13px] text-[var(--ui-fg-faint)]">{intakeSummary(site.intake)}</p>
  {#if canEdit}<form
      class="flex flex-col gap-3 sm:flex-row sm:items-end"
      onsubmit={(event) => {
        event.preventDefault();
        const trimmed = value.trim();
        save.mutate(trimmed === "" ? null : Number(trimmed));
      }}
    >
      <div class="sm:w-56">
        <Field label="Events per day">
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
      <Button variant="primary" type="submit" disabled={save.isPending}>Save cap</Button>
      {#if site.quota_override != null}
        <Button type="button" disabled={save.isPending} onclick={() => save.mutate(null)}>Inherit</Button>
      {/if}
    </form>{/if}
  <ErrorText error={save.error} />
</LayerCard>

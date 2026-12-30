<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  let { siteId, query }: { siteId: string; query: string } = $props();
  const vitals = createQuery(() => ({
    queryKey: ["site-vitals", siteId, query],
    queryFn: () =>
      api<{ rows: { metric: string; device: string; p75: number | null; samples: number }[] }>(
        `/api/sites/${siteId}/vitals?${query}`,
      ),
  }));
  const rows = $derived(vitals.data?.rows ?? []);
  const metrics = $derived(["lcp", "inp", "cls", "fcp", "ttfb"]);
</script>

<LayerCard title="Web vitals" info="p75 from real visits, in ms (CLS has no unit)." flush>
  {#if vitals.error}
    <div class="px-4 pt-3"><ErrorText error={vitals.error} /></div>
  {/if}
  <ul class="flex flex-col gap-0.5 p-2">
    {#each metrics as metric}{const sample =
        $derived(rows.find((row) => row.metric === metric && row.device === "Desktop") ??
        rows.find((row) => row.metric === metric))}{const value =
        $derived(sample?.p75 == null ? "-" : metric === "cls" ? sample.p75.toFixed(3) : Math.round(sample.p75))}
      <li class="flex h-[1.875rem] items-center justify-between rounded-[6px] px-2.5 text-[0.75rem]">
        <span class="font-medium text-[var(--ui-fg-dim)]">{metric.toUpperCase()}</span><span
          class="font-mono text-[0.6875rem] text-[var(--ui-fg-dim)]"
        >
          {value}
        </span>
      </li>
    {/each}
  </ul>
</LayerCard>

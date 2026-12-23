<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { InsightRow, PublicInsight } from "@/lib/api";
  import { route } from "@/svelte/lib/router.svelte";
  import { notFound } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Empty from "@/svelte/components/ui/Empty.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";

  const { kind, slug } = $derived(route.params);
  const known = $derived(kind === "links" || kind === "sites");
  const safeKind = $derived(kind === "links" ? "links" : "sites");
  let to = $state((() => Math.floor(Date.now() / 1000))());
  const query = $derived(`from=${to - 30 * 86_400}&to=${to}`);
  const overview = createQuery(() => ({
    queryKey: ["public", safeKind, slug, query],
    queryFn: () => api<PublicInsight>(`/api/public/${safeKind}/${slug}/overview?${query}`),
    enabled: known && Boolean(slug),
  }));
  const dimension = $derived(safeKind === "links" ? "referrer" : "path");
  const rows = createQuery(() => ({
    queryKey: ["public-rows", safeKind, slug, dimension, query],
    queryFn: () => api<{ rows: InsightRow[] }>(`/api/public/${safeKind}/${slug}/${dimension}?${query}`),
    enabled: Boolean(slug) && overview.isSuccess,
  }));
  const data = $derived(overview.data);
  const metric = $derived(safeKind === "links" ? data?.clicks : data?.pageviews);
  const list = $derived(rows.data?.rows ?? []);
  const columns: Column<InsightRow>[] = $derived([
    {
      key: "label",
      header: safeKind === "links" ? "Referrer" : "Page",
      cellClassName: "break-all text-[var(--ui-fg)]",
      sort: (row) => row.label,
      cell: labelCell,
    },
    {
      key: "count",
      header: safeKind === "links" ? "Clicks" : "Views",
      className: "text-right",
      cellClassName: "tabular-nums",
      sort: (row) => row.count,
      cell: countCell,
    },
  ]);
</script>

{#snippet labelCell(row: InsightRow)}{row.label}{/snippet}
{#snippet countCell(row: InsightRow)}{row.count.toLocaleString()}{/snippet}
{#if !known || overview.error}
  <div class="grid min-h-svh place-items-center bg-[var(--ui-canvas)] px-4">
    <div class="w-full max-w-md">
      {#if !known || notFound(overview.error)}
        <Empty title="Shared analytics not found" body="Check the address of the page." />
      {:else}
        <Empty title="Shared analytics unavailable" body="The shared analytics could not be loaded. Try again later." />
      {/if}
    </div>
  </div>
{:else}
  <div class="min-h-svh bg-[var(--ui-canvas)] text-[var(--ui-fg)]">
    <div class="mx-auto flex max-w-3xl flex-col gap-6 px-4 py-12 sm:py-16">
      <header>
        <div class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)]">Owlee</div>
        <h1 class="text-[1.5rem] font-semibold leading-8 tracking-tight">{data?.name ?? "Shared analytics"}</h1>
        {#if data?.subtitle}<p class="mt-1 text-[0.8125rem] text-[var(--ui-fg-faint)]">{data.subtitle}</p>
        {/if}
      </header>
      <div class="grid gap-6 sm:grid-cols-2">
        <LayerCard title={safeKind === "links" ? "Clicks" : "Pageviews"} description="Last 30 days">
          <div class="text-[1.5rem] font-semibold tabular-nums">{metric?.toLocaleString() ?? "-"}</div>
        </LayerCard><LayerCard title="Visitors" description="Last 30 days">
          <div class="text-[1.5rem] font-semibold tabular-nums">{data?.visitors?.toLocaleString() ?? "-"}</div>
        </LayerCard>
      </div>
      <LayerCard title={safeKind === "links" ? "Referrers" : "Pages"} flush>
        {#if list.length === 0}<p class="px-4 py-10 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
            No data for this period.
          </p>
        {:else}
          <DataTable {columns} rows={list} rowKey={(row) => row.label} />
        {/if}
      </LayerCard>
      <footer class="pt-4 text-center text-[0.6875rem] text-[var(--ui-fg-faint)]">
        <a href="https://owlee.io" class="hover:text-[var(--ui-fg-dim)]">Powered by Owlee</a>
      </footer>
    </div>
  </div>
{/if}

<script lang="ts">
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import type { DashboardPageRow } from "@/lib/api";
  import { stateLabel } from "@/lib/utils";
  import { tone } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import Note from "./Note.svelte";
  let { pages }: { pages: DashboardPageRow[] } = $props();
  const pageColumns: Column<DashboardPageRow>[] = $derived([
    {
      key: "title",
      header: "Page",
      cell: titleCell,
    },
    {
      key: "banner",
      header: "Status",
      cellClassName: "text-right",
      cell: bannerCell,
    },
  ]);
</script>

{#snippet viewAll(to: string, label = "View all")}<a
    data-route
    class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]"
    href={to}
  >
    {label}
  </a>{/snippet}
{#snippet titleCell(page: DashboardPageRow)}<a data-route class="row-link" href={`/pages/${page.id}`}>{page.title}</a>
  <div class="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">/status/{page.slug}</div>
{/snippet}
{#snippet bannerCell(page: DashboardPageRow)}<span class="inline-flex flex-wrap items-center justify-end gap-1">
    {#if !page.published}
      <StatusBadge tone="neutral">Draft</StatusBadge>
    {/if}
    <StatusBadge tone={tone(page.banner)}>
      {stateLabel[page.banner] ?? page.banner}
    </StatusBadge>
  </span>{/snippet}
<LayerCard title="Status pages" flush>
  {#if pages.length === 0}
    <Note>
      No status pages. <a data-route class="auth-text-link" href="/pages">Create a page</a>
    </Note>
  {:else}
    <DataTable
      hideHeader
      columns={pageColumns}
      rows={pages}
      rowKey={(page) => page.id}
      rowLink={(page) => `/pages/${page.id}`}
    />
  {/if}
  {#snippet actions()}{@render viewAll("/pages")}{/snippet}
</LayerCard>

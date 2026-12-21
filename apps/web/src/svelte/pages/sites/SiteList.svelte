<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { InsightSite } from "@/lib/api";
  import { useCanEdit, useListScope } from "@/svelte/lib/workspace.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import Empty from "@/svelte/components/ui/Empty.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import ProjectTag from "@/svelte/components/project/ProjectTag.svelte";
  import NewSiteForm from "./NewSiteForm.svelte";

  const siteColumns: Column<InsightSite>[] = $derived([
    {
      key: "name",
      header: "Name",
      sort: (site) => site.name,
      cell: nameCell,
    },
    {
      key: "domain",
      header: "Domain",
      className: "hidden sm:table-cell",
      sort: (site) => site.domain,
      cell: domainCell,
    },
    {
      key: "visitors",
      header: "Visitors, 24h",
      className: "text-right!",
      cellClassName: "font-mono text-[0.75rem]",
      sort: (site) => site.visitors_24h,
      cell: visitorsCell,
    },
    {
      key: "pageviews",
      header: "Pageviews, 24h",
      className: "text-right!",
      cellClassName: "font-mono text-[0.75rem]",
      sort: (site) => site.pageviews_24h,
      cell: pageviewsCell,
    },
  ]);
  const scope = $derived(useListScope());
  const query = createQuery(() => ({
    queryKey: scope.key("sites"),
    queryFn: () => api<InsightSite[]>(scope.path("/api/sites")),
  }));
  const sites = $derived(query.data ?? []);
  const canEdit = $derived(useCanEdit());
  let open = $state(false);
</script>

{#snippet nameCell(site: InsightSite)}<span class="inline-flex items-center gap-2">
    <a data-route class="row-link" href={`/analytics/${site.id}`}>{site.name}</a><ProjectTag id={site.project_id} />
  </span>{/snippet}
{#snippet domainCell(site: InsightSite)}<span class="inline-flex items-center gap-2">
    {site.domain}{#if !site.verified}
      <StatusBadge tone="warning">Unverified</StatusBadge>
    {/if}
    {#if site.quota_exceeded}
      <StatusBadge tone="error">Quota reached</StatusBadge>
    {/if}
  </span>{/snippet}
{#snippet visitorsCell(site: InsightSite)}{site.visitors_24h.toLocaleString()}{/snippet}
{#snippet pageviewsCell(site: InsightSite)}{site.pageviews_24h.toLocaleString()}{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader
    title="Sites"
    info="Cookieless page views. Visitors are a daily hash of address and browser, and the address is not stored."
  /><ErrorText error={query.error} />
  {#if sites.length === 0 && !query.isLoading}
    {#snippet emptyAction()}
      <Button variant="primary" onclick={() => (open = true)}>New site</Button>
    {/snippet}
    <Empty
      title="No sites yet"
      body="Add the site you want to measure, then paste the tracker snippet."
      action={canEdit ? emptyAction : undefined}
    />
  {:else}{#snippet cardActions()}
      <Button variant="primary" onclick={() => (open = true)}>New site</Button>
    {/snippet}
    <LayerCard
      title="Sites"
      info="Open a site to see its traffic."
      actions={canEdit ? cardActions : undefined}
      flush
    >
      <DataTable
        columns={siteColumns}
        rows={sites}
        rowKey={(site) => site.id}
        rowLink={(site) => `/analytics/${site.id}`}
        loading={query.isLoading}
      />
    </LayerCard>
  {/if}
  <Dialog
    open={canEdit && open}
    title="New site"
    description="Paste the site's address. Only the hostname is kept."
    onClose={() => (open = false)}
  >
    {#if open}
      <NewSiteForm />
    {/if}
  </Dialog>
</div>

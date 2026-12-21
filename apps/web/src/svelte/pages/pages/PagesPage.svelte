<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { StatusPage } from "@/lib/api";
  import { useCanEdit, useListScope } from "@/svelte/lib/workspace.svelte";
  import { navigate } from "@/svelte/lib/router.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import Empty from "@/svelte/components/ui/Empty.svelte";
  import FilterChips from "@/svelte/components/ui/FilterChips.svelte";
  import FilterValue from "@/svelte/components/ui/FilterValue.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import RowActions from "@/svelte/components/ui/RowActions.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import ProjectTag from "@/svelte/components/project/ProjectTag.svelte";
  import NewPageForm from "./NewPageForm.svelte";

  const scope = $derived(useListScope());
  const query = createQuery(() => ({
    queryKey: scope.key("pages"),
    queryFn: () => api<StatusPage[]>(scope.path("/api/pages")),
  }));
  const canEdit = $derived(useCanEdit());

  let open = $state(false);

  let search = $state("");

  let publishedFilter = $state<boolean | null>(null);

  const needle = $derived(search.trim().toLowerCase());
  const filtered = $derived(
    (query.data ?? []).filter(
      (page) =>
        (page.title.toLowerCase().includes(needle) || page.slug.toLowerCase().includes(needle)) &&
        (publishedFilter === null || page.published === publishedFilter),
    ),
  );
  const columns: Column<StatusPage>[] = $derived([
    {
      key: "title",
      header: "Title",
      sort: (page) => page.title,
      cell: titleCell,
    },
    {
      key: "slug",
      header: "Slug",
      className: "hidden sm:table-cell",
      cellClassName: "font-mono text-[0.75rem]",
      sort: (page) => page.slug,
      cell: slugCell,
    },
    {
      key: "components",
      header: "Components",
      className: "hidden md:table-cell",
      sort: (page) => page.components.length,
      cell: componentsCell,
    },
    {
      key: "status",
      header: "Status",
      sort: (page) => (page.published ? "Published" : "Draft"),
      cell: statusCell,
    },
    {
      key: "actions",
      header: "Actions",
      className: "text-right",
      cell: actionsCell,
    },
  ]);
  const filters = $derived(
    publishedFilter === null
      ? []
      : [
          {
            key: "status",
            label: `Status: ${publishedFilter ? "Published" : "Draft"}`,
            onRemove: () => (publishedFilter = null),
          },
        ],
  );
</script>

{#snippet titleCell(page: StatusPage)}<a data-route class="row-link" href={`/pages/${page.id}`}>
    {page.title}
  </a><ProjectTag id={page.project_id} />
{/snippet}
{#snippet slugCell(page: StatusPage)}{`/${page.slug}`}{/snippet}
{#snippet componentsCell(page: StatusPage)}{page.components.length}{/snippet}
{#snippet statusCell(page: StatusPage)}
  <FilterValue
    active={publishedFilter === page.published}
    label={page.published ? "Published" : "Draft"}
    onToggle={() => (publishedFilter = publishedFilter === page.published ? null : page.published)}
  >
    <StatusBadge tone={page.published ? "success" : "neutral"}>{page.published ? "Published" : "Draft"}</StatusBadge>
  </FilterValue>
{/snippet}
{#snippet actionsCell(page: StatusPage)}
  <RowActions
    label={page.title}
    actions={[
      ...(canEdit ? [{ label: "Edit", onSelect: () => navigate(`/pages/${page.id}`) }] : []),
      ...(page.published ? [{ label: "View", onSelect: () => navigate(`/status/${page.slug}`) }] : []),
    ]}
  />
{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader title="Status pages" info="Public pages at /status/your-slug." />
  {#if !query.isLoading && (query.data?.length ?? 0) === 0}
    {#snippet emptyAction()}
      <Button variant="highlighted" onclick={() => (open = true)}>New page</Button>
    {/snippet}
    <Empty
      title="No status pages"
      body="Group monitors onto a page your customers can open without signing in."
      action={canEdit ? emptyAction : undefined}
    />
  {:else}{#snippet cardActions()}
      <Button variant="highlighted" onclick={() => (open = true)}>New page</Button>
    {/snippet}
    <LayerCard
      title="All pages"
      info="Customers open these pages without signing in."
      actions={canEdit ? cardActions : undefined}
      flush
    >
      <div class="flex items-center gap-2 border-b border-[var(--ui-divider)] p-2">
        <Input
          class="max-w-64"
          value={search}
          oninput={(event) => (search = event.currentTarget.value)}
          placeholder="Search pages"
          aria-label="Search pages"
        /><FilterChips {filters} onClear={() => (publishedFilter = null)} />
      </div>
      <DataTable {columns} rows={filtered} rowKey={(page) => page.id} loading={query.isLoading} />
      {#if !query.isLoading && filtered.length === 0}<p
          class="flex h-12 items-center justify-center px-4 text-[0.8125rem] text-[var(--ui-fg-faint)]"
        >
          No pages match your search or filters.
        </p>
      {/if}
    </LayerCard>
  {/if}
  <Dialog
    open={canEdit && open}
    title="New status page"
    description="Pick the monitors to show. You can add a description and homepage after."
    onClose={() => (open = false)}
  >
    {#if open}
      <NewPageForm />
    {/if}
  </Dialog>
</div>

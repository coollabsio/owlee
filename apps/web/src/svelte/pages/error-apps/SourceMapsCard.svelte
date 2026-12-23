<script lang="ts">
  import { createInfiniteQuery, createMutation, useQueryClient } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api, flattenPages, withCursor } from "@/lib/api";
  import type { ErrorApp, SourceMapBundle, SourceMapBundlePage } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { formatBytes } from "@/lib/replay";
  import { fullTime } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import { untrack } from "svelte";
  import { route } from "@/svelte/lib/router.svelte";
  import { UPLOAD_STEP } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import LoadMore from "@/svelte/components/ui/LoadMore.svelte";
  import RowActions from "@/svelte/components/ui/RowActions.svelte";
  let { app }: { app: ErrorApp } = $props();
  const canEdit = $derived(useCanEdit());
  const client = useQueryClient();
  let deleting = $state<SourceMapBundle | null>(null);

  const { hash } = $derived(route);
  const list = createInfiniteQuery(() => ({
    queryKey: ["sourcemaps", app.id],
    queryFn: ({ pageParam }) => api<SourceMapBundlePage>(withCursor(`/api/error-apps/${app.id}/sourcemaps`, pageParam)),
    initialPageParam: "",
    getNextPageParam: (page) => page.nextCursor ?? undefined,
  }));
  $effect(() => {
    [hash, list.isSuccess];
    return untrack(() => {
      if (hash === "#source-maps")
        document.getElementById("source-maps")?.scrollIntoView({ behavior: "smooth", block: "start" });
    });
  });
  const rows = $derived(flattenPages(list.data?.pages.map((page) => page.items)));
  const remove = createMutation(() => ({
    mutationFn: (bundle: SourceMapBundle) =>
      api(`/api/error-apps/${app.id}/sourcemaps/${bundle.id}`, { method: "DELETE" }),
    onSuccess: async () => {
      deleting = null;
      await client.invalidateQueries({ queryKey: ["sourcemaps", app.id] });
    },
  }));
  const columns: Column<SourceMapBundle>[] = $derived([
    {
      key: "uploaded",
      header: "Uploaded",
      cellClassName: "whitespace-nowrap",
      cell: uploadedCell,
    },
    {
      key: "kind",
      header: "Type",
      cellClassName: "whitespace-nowrap",
      cell: kindCell,
    },
    {
      key: "release",
      header: "Release",
      cellClassName: "break-all",
      cell: releaseCell,
    },
    { key: "files", header: "Files", className: "text-right", cellClassName: "tabular-nums", cell: filesCell },
    { key: "skipped", header: "Skipped", className: "text-right", cellClassName: "tabular-nums", cell: skippedCell },
    {
      key: "size",
      header: "Size",
      className: "text-right",
      cellClassName: "whitespace-nowrap tabular-nums",
      cell: sizeCell,
    },
    {
      key: "used",
      header: "Last used",
      cellClassName: "whitespace-nowrap",
      cell: usedCell,
    },
    ...(canEdit
      ? [
          {
            key: "actions",
            header: "Actions",
            className: "text-right",
            cell: actionsCell,
          },
        ]
      : []),
  ]);
</script>

{#snippet uploadedCell(row: SourceMapBundle)}<span title={fullTime(row.createdAt)}>
    {timeAgo(row.createdAt)}
  </span>{/snippet}
{#snippet kindCell(row: SourceMapBundle)}{#if row.kind === "proguard"}<span
      title={row.debugId ? `UUID ${row.debugId}` : undefined}
    >
      ProGuard mapping
    </span>{:else}{"Source maps"}{/if}
{/snippet}
{#snippet releaseCell(row: SourceMapBundle)}{#if row.release}{[row.release, row.dist]
      .filter(Boolean)
      .join(" · ")}{:else}<span class="text-[var(--ui-fg-faint)]">No release</span>{/if}
{/snippet}
{#snippet filesCell(row: SourceMapBundle)}{row.fileCount.toLocaleString()}{/snippet}
{#snippet skippedCell(row: SourceMapBundle)}{row.skippedCount.toLocaleString()}{/snippet}
{#snippet sizeCell(row: SourceMapBundle)}{formatBytes(row.size)}{/snippet}
{#snippet usedCell(row: SourceMapBundle)}{#if row.lastUsedAt}<span title={fullTime(row.lastUsedAt)}>
      {timeAgo(row.lastUsedAt)}
    </span>{:else}{"Never"}{/if}
{/snippet}
{#snippet actionsCell(row: SourceMapBundle)}
  <RowActions
    label={`Bundle uploaded ${timeAgo(row.createdAt)}`}
    actions={[{ label: "Delete", danger: true, onSelect: () => (deleting = row) }]}
  />
{/snippet}
<div id="source-maps" class="scroll-mt-20">
  <LayerCard
    title="Source maps"
    info="Source map bundles and ProGuard mappings uploaded from builds. Owlee uses them to show original files and lines in JavaScript and Android stack traces."
    flush
  >
    {#if list.isError}
      <div class="p-4">
        <ErrorText error={list.error} />
      </div>
    {:else}{#if !list.isLoading && rows.length === 0}<p
          class="p-6 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]"
        >
          No source maps yet.{" "}<a data-route class="text-[var(--ui-accent-light)]" href={`#${UPLOAD_STEP}`}>
            See how to upload them
          </a>
        </p>
      {:else}
        <DataTable {columns} {rows} rowKey={(row) => row.id} loading={list.isLoading} /><LoadMore
          query={list}
          label="Load older bundles"
        />
      {/if}
    {/if}
  </LayerCard><ConfirmDialog
    open={deleting !== null}
    title="Delete source maps?"
    description={`The ${deleting?.fileCount.toLocaleString() ?? ""} files of this bundle are deleted for this app. Stored events keep their resolved frames. New events from this build stay minified.`}
    pending={remove.isPending}
    error={remove.error}
    onConfirm={() => deleting && remove.mutate(deleting)}
    onClose={() => {
      deleting = null;
      remove.reset();
    }}
  />
</div>

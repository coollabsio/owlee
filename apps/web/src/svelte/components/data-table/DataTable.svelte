<script lang="ts" generics="T, K extends string">
  import { untrack } from "svelte";
  import { cn } from "@/lib/utils";
  import type { SortState, Props } from "./helpers.svelte";
  import { sortRows, nextSort } from "./helpers.svelte";
  import HeaderCell from "./HeaderCell.svelte";
  import SkeletonRows from "./SkeletonRows.svelte";
  let {
    columns,
    rows,
    rowKey,
    rowLink,
    onRowClick,
    rowSelected,
    loading,
    initialSort = null,
    sort: controlledSort,
    onSort,
    hideHeader,
    className,
  }: Props<T, K> = $props();
  let ownSort = $state<SortState<K>>(untrack(() => initialSort));

  const sort = $derived(controlledSort === undefined ? ownSort : controlledSort);
  const toggle = $derived(onSort ?? ((key: K) => (ownSort = nextSort(ownSort, key))));
  const sorted = $derived(sortRows(rows, columns, sort));
  // The cell must not stop the event: the router listens on the document for clicks on the links in the cell.
  const inStopCell = (event: MouseEvent) => (event.target as Element).closest("[data-stop-row-click]") !== null;
  const clickable = $derived(Boolean(rowLink || onRowClick));
</script>

<div class="overflow-x-auto">
  <table class={cn("cool-table", className)}>
    {#if !hideHeader}<thead>
        <tr>
          {#each columns as column}{#key column.key}<HeaderCell {column} {sort} onSort={toggle} />{/key}{/each}
        </tr>
      </thead>{/if}<tbody>
      {#if loading}
        <SkeletonRows columns={columns.map((column) => cn(column.className, column.cellClassName) || undefined)} />
      {/if}
      {#each sorted as row, index (rowKey(row, index))}{const to = $derived(rowLink?.(row))}<tr
          class={clickable ? "clickable-row" : undefined}
          aria-selected={rowSelected ? rowSelected(row) : undefined}
          onclick={onRowClick ? (event) => inStopCell(event) || onRowClick(row) : undefined}
        >
          {#each columns as column}<td
              class={cn(to && "cell-link", column.className, column.cellClassName)}
              data-stop-row-click={column.stopRowClick}
            >
              {#if to}<a data-route class="cell-link-anchor" href={to} tabindex={-1} aria-hidden="true"
                ></a>{/if}{@render column.cell(row)}
            </td>{/each}
        </tr>{/each}
    </tbody>
  </table>
</div>

<script lang="ts" generics="T, K extends string">
  import { cn } from "@/lib/utils";
  import type { SortState, Column } from "./helpers.svelte";
  import ChevronDown from "reicon-svelte/icons/ChevronDown";
  import ContentView from "@/svelte/ContentView.svelte";
  let { column, sort, onSort }: { column: Column<T, K>; sort: SortState<K>; onSort: (key: K) => void } = $props();
  const direction = $derived(sort?.key === column.key ? sort.direction : null);
  const name = $derived(column.label ?? (typeof column.header === "string" ? column.header : column.key));
</script>

{#if !column.sort}<th class={column.className}><ContentView value={column.header} /></th>{:else}<th
    class={column.className}
    aria-sort={direction === "asc" ? "ascending" : direction === "desc" ? "descending" : undefined}
  >
    <button
      type="button"
      class={cn("table-sort-header", direction && "is-sorted", direction === "desc" && "is-desc")}
      aria-label={`Sort by ${name}${direction ? `, sorted ${direction === "asc" ? "ascending" : "descending"}` : ""}`}
      onclick={() => onSort(column.key)}
    >
      <ContentView value={column.header} /><ChevronDown class="table-sort-icon" aria-hidden="true"></ChevronDown>
    </button>
  </th>{/if}

<script lang="ts">
  import type { InsightRow } from "@/lib/api";
  let {
    rows,
    total: fullTotal,
    empty = "Nothing in this range.",
  }: { rows: InsightRow[]; total?: number; empty?: string } = $props();
  const max = $derived(Math.max(...rows.map((row) => row.count), 1));
  const total = $derived(fullTotal || rows.reduce((sum, row) => sum + row.count, 0) || 1);
</script>

{#if rows.length === 0}<p class="px-4 py-10 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
    {empty}
  </p>
{:else}<ul class="flex flex-col gap-0.5 p-2">
    {#each rows as row}
      <li
        class="relative flex h-[1.875rem] items-center gap-3 overflow-hidden rounded-[6px] px-2.5"
        title={row.visitors != null
          ? `${row.label}: ${row.count}, ${row.visitors} visitors`
          : `${row.label}: ${row.count}`}
      >
        <span
          class="absolute inset-y-0 left-0 rounded-[6px] bg-[color-mix(in_oklab,var(--ui-accent)_16%,transparent)]"
          style:width={`${(row.count / max) * 100}%`}
          aria-hidden="true"
        ></span><span class="relative min-w-0 flex-1 truncate text-[0.75rem] font-medium text-[var(--ui-fg-dim)]">
          {row.label || "-"}
        </span><span class="relative font-mono text-[0.6875rem] text-[var(--ui-fg-dim)]">{row.count}</span><span
          class="relative w-9 text-right font-mono text-[0.625rem] text-[var(--ui-fg-faint)]"
        >
          {Math.round((row.count / total) * 100)}%
        </span>
      </li>
    {/each}
  </ul>{/if}

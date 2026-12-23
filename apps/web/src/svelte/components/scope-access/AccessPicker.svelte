<script lang="ts">
  import type { ApiScope } from "@/lib/api";
  import type { AccessRow, AccessHolder } from "./helpers.svelte";
  import AccessRowPicker from "./AccessRowPicker.svelte";
  let {
    rows,
    scopes,
    onChange,
    holder,
  }: { rows: AccessRow[]; scopes: ApiScope[]; onChange: (scopes: ApiScope[]) => void; holder: AccessHolder } = $props();
  const groups = $derived([...new Set(rows.map((row) => row.group))]);
</script>

<div class="flex flex-col gap-4">
  {#each groups as group}
    <div role="group" aria-label={group} class="flex flex-col gap-3">
      <span class="border-b border-[var(--ui-divider)] pb-1 text-[0.75rem] font-medium text-[var(--ui-fg-dim)]">
        {group}
      </span>{#each rows.filter((row) => row.group === group) as row}{#key row.product}<AccessRowPicker
            {row}
            {scopes}
            {onChange}
            {holder}
          />{/key}{/each}
    </div>
  {/each}
</div>

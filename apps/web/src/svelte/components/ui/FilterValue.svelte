<script lang="ts">
  import { cn } from "@/lib/utils";
  import type { Snippet } from "svelte";
  let {
    active,
    label,
    onToggle,
    children,
  }: {
    active: boolean;
    label: string;
    onToggle: () => void;
    children: Snippet;
  } = $props();
</script>

<button
  type="button"
  class={cn("table-filter-value", active && "is-active")}
  title={active ? `Remove filter ${label}` : `Filter by ${label}`}
  aria-pressed={active}
  onclick={onToggle}
>
  {@render children?.()}
</button>

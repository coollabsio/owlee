<script lang="ts">
  import { cn } from "@/lib/utils";
  import type { Snippet } from "svelte";
  let { active, onClick, children }: { active: boolean; onClick: () => void; children: Snippet } = $props();
</script>

<button
  type="button"
  aria-pressed={active}
  class={cn(
    "inline-flex h-7 items-center gap-2 rounded-md border px-2 text-[0.75rem] transition-colors",
    active
      ? "border-[var(--ui-accent)] bg-[color-mix(in_oklab,var(--ui-accent)_14%,transparent)] text-[var(--ui-fg)]"
      : "border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] text-[var(--ui-fg-dim)] hover:bg-[var(--ui-hover)]",
  )}
  onclick={onClick}
>
  {@render children?.()}
</button>

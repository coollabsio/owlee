<script lang="ts">
  import type { Snippet } from "svelte";
  let { id, number, title, children }: { id?: string; number: number; title: string; children: Snippet } = $props();
</script>

<li {id} class="flex scroll-mt-20 gap-3">
  <span
    class="flex size-6 shrink-0 items-center justify-center rounded-full border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] text-[0.75rem] font-medium tabular-nums text-[var(--ui-fg)]"
  >
    {number}
  </span>
  <div class="flex min-w-0 flex-1 flex-col gap-3">
    <h3 class="pt-0.5 text-[0.8125rem] font-medium text-[var(--ui-fg)]">{title}</h3>
    {@render children?.()}
  </div>
</li>

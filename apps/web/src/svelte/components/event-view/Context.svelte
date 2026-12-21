<script lang="ts">
  import type { Frame } from "@/lib/api";
  import { cn } from "@/lib/utils";
  let { frame }: { frame: Frame } = $props();
  const line = $derived(frame.lineno ?? 0);
  const rows = $derived.by(() => {
    const rows: { n: number; text: string; current: boolean }[] = [];
    frame.preContext.forEach((text, index) => {
      rows.push({ n: line - frame.preContext.length + index, text, current: false });
    });
    if (frame.contextLine != null) rows.push({ n: line, text: frame.contextLine, current: true });
    frame.postContext.forEach((text, index) => {
      rows.push({ n: line + 1 + index, text, current: false });
    });
    return rows;
  });
</script>

{#if rows.length > 0}
  <div
    class="mx-4 mb-3 overflow-auto rounded-lg border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] py-1 font-mono text-[0.75rem] leading-5"
  >
    {#each rows as row}
      <div
        class={cn(
          "grid min-w-max grid-cols-[3rem_1fr] gap-3 whitespace-pre pr-3",
          row.current
            ? "bg-[color-mix(in_oklab,var(--ui-accent)_14%,transparent)] text-[var(--ui-fg)]"
            : "text-[var(--ui-fg-dim)]",
        )}
      >
        <span class="select-none text-right text-[var(--ui-fg-faint)]">{row.n || ""}</span><span>
          {row.text || " "}
        </span>
      </div>
    {/each}
  </div>
{/if}

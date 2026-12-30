<script lang="ts" generics="T extends string">
  import { cn } from "@/lib/utils";
  import type { SegmentedOption } from "./helpers.svelte";
  let {
    value,
    options,
    onChange,
    "aria-label": ariaLabel,
  }: {
    value: T;
    options: SegmentedOption<T>[];
    onChange: (value: T) => void;
    "aria-label": string;
  } = $props();
</script>

<span
  role="group"
  aria-label={ariaLabel}
  class="inline-flex shrink-0 rounded-md border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] p-0.5"
>
  {#each options as option}{const selected = $derived(option.value === value)}<button
      type="button"
      aria-pressed={selected}
      disabled={option.disabled}
      title={option.title}
      class={cn(
        "h-6 rounded px-2.5 text-[0.75rem] font-medium whitespace-nowrap transition-colors disabled:cursor-not-allowed disabled:opacity-40",
        selected
          ? "bg-[var(--ui-accent)] text-[var(--ui-accent-fg)]"
          : option.included
            ? "bg-[color-mix(in_oklab,var(--ui-accent)_22%,transparent)] text-[var(--ui-fg)]"
            : "text-[var(--ui-fg-dim)] enabled:hover:bg-[var(--ui-hover)] enabled:hover:text-[var(--ui-fg)]",
      )}
      onclick={() => onChange(option.value)}
    >
      {option.label}
    </button>
  {/each}
</span>

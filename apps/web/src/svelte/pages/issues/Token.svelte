<script lang="ts">
  let { label, onRemove }: { label: string; onRemove: () => void } = $props();
</script>

<span
  class="inline-flex h-6 shrink-0 items-center gap-1 rounded-md border border-[var(--ui-control-border)] bg-[var(--ui-hover)] px-1.5 text-[0.75rem] text-[var(--ui-fg)]"
>
  {label}<button
    type="button"
    class="text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]"
    onclick={onRemove}
    aria-label={`Remove ${label}`}
  >
    ×
  </button>
</span>

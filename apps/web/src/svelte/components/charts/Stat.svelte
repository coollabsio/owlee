<script lang="ts">
  let { label, value }: { label: string; value: string | number | undefined } = $props();
</script>

<div class="min-w-0">
  <p class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)]">{label}</p>
  <p class="mt-1 text-[1.5rem] leading-8 font-semibold tracking-tight text-[var(--ui-fg)]">{value ?? "-"}</p>
</div>

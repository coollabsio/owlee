<script lang="ts">
  let { label, value }: { label: string; value: string } = $props();
</script>

<div>
  <div class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)]">{label}</div>
  <div class="mt-1 text-xl font-semibold text-[var(--ui-fg)]">{value}</div>
</div>

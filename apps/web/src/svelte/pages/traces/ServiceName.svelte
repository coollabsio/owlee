<script lang="ts">
  let { service }: { service: string } = $props();
</script>

{#if service}{service}{:else}<span class="text-[var(--ui-fg-faint)]">(none)</span>{/if}

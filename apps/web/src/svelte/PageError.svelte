<script lang="ts">
  import Button from "./components/ui/Button.svelte";
</script>

<div role="alert" class="grid min-h-80 place-items-center px-6 text-center">
  <div class="flex max-w-sm flex-col items-center gap-3">
    <h2 class="text-[0.875rem] font-medium text-[var(--ui-fg)]">Something went wrong</h2>
    <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">This page failed to show. Reloading often fixes it.</p>
    <Button variant="primary" onclick={() => window.location.reload()}>Reload</Button>
  </div>
</div>

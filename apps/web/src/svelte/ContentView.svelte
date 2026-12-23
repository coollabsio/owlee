<script lang="ts">
  import type { Content } from "./lib/shared.svelte";
  let { value }: { value: Content } = $props();
</script>

{#if typeof value === "function"}{@render value()}{:else}{value}{/if}

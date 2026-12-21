<script lang="ts">
  import type { Content } from "@/svelte/lib/shared.svelte";
  import InfoTip from "./InfoTip.svelte";
  import ContentView from "@/svelte/ContentView.svelte";
  let { title, info }: { title: Content; info?: string } = $props();
</script>

{#if !info}
  <ContentView value={title} />
{:else}<span class="inline-flex items-center gap-1.5">
    <ContentView value={title} /><InfoTip text={info} />
  </span>{/if}

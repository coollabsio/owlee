<script lang="ts">
  import { fullTime } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  let { at }: { at: string | null } = $props();
</script>

{#if at}<time dateTime={at} title={fullTime(at)}>{timeAgo(at)}</time>{:else}never{/if}

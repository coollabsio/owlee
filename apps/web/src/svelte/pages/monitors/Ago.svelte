<script lang="ts">
  import { fullTime, timeAgo } from "@/lib/utils";
  let { at }: { at: string | null } = $props();
</script>

{#if at}<time dateTime={at} title={fullTime(at)}>{timeAgo(at)}</time>{:else}never{/if}

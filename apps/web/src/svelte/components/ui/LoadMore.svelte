<script lang="ts">
  import { cn } from "@/lib/utils";
  import Button from "./Button.svelte";
  let {
    query,
    label = "Load more",
    className,
  }: {
    query: { hasNextPage: boolean; isFetchingNextPage: boolean; fetchNextPage: () => unknown };
    label?: string;
    className?: string;
  } = $props();
</script>

{#if query.hasNextPage}
  <div class={cn("flex justify-center border-t border-[var(--ui-divider)] p-2", className)}>
    <Button size="sm" disabled={query.isFetchingNextPage} onclick={() => void query.fetchNextPage()}>
      {query.isFetchingNextPage ? "Loading..." : label}
    </Button>
  </div>
{/if}

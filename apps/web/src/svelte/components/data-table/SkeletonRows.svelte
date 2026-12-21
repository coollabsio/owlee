<script lang="ts">
  import { cn } from "@/lib/utils";
  import { skeletonWidths } from "./helpers.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  let { columns, rows = 4 }: { columns: (string | undefined)[]; rows?: number } = $props();
</script>

{#each Array(rows) as _, row}<tr aria-hidden="true">
    {#each columns as className, column}<td class={className}>
        <Skeleton
          className={cn("h-3", skeletonWidths[column % skeletonWidths.length], column === 0 && row % 2 === 1 && "w-32")}
        />
      </td>{/each}
  </tr>{/each}

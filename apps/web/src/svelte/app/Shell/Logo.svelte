<script lang="ts">
  import { cn } from "@/lib/utils";
  let { className }: { className?: string } = $props();
</script>

<img src="/favicon.svg" alt="Owlee" draggable={false} class={cn("size-6 shrink-0", className)} />

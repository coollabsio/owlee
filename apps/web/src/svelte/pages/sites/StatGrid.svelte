<script lang="ts">
  import { cn } from "@/lib/utils";
  import type { Snippet } from "svelte";
  let { className, children }: { className?: string; children: Snippet } = $props();
</script>

<div class={cn("grid gap-6 sm:grid-cols-2", className)}>{@render children?.()}</div>

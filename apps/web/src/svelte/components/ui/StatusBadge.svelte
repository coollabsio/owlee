<script lang="ts">
  import { cn } from "@/lib/utils";
  import type { Snippet } from "svelte";
  let {
    tone = "neutral",
    children,
  }: {
    tone?: "neutral" | "success" | "warning" | "error" | "info";
    children: Snippet;
  } = $props();
</script>

<span class={cn("status-badge", tone)}><i></i><span class="truncate">{@render children?.()}</span></span>

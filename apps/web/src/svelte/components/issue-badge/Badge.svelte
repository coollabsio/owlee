<script lang="ts">
  import type { HTMLAttributes } from "svelte/elements";
  import { cn } from "@/lib/utils";
  import { tones } from "./helpers.svelte";
  let {
    tone = "neutral",
    className,
    children,
    ...props
  }: HTMLAttributes<HTMLSpanElement> & { tone?: string; className?: string } = $props();
</script>

<span class={cn("status-badge", tones[tone] ?? "neutral", className)} {...props}>
  <i></i><span class="truncate first-letter:uppercase">{@render children?.()}</span>
</span>

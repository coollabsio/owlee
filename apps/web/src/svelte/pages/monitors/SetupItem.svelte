<script lang="ts">
  import type { Snippet } from "svelte";
  import type { Content } from "@/svelte/lib/shared.svelte";
  import type { Tone } from "./helpers.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import ContentView from "@/svelte/ContentView.svelte";
  let {
    tone,
    label,
    title,
    action,
    children,
  }: { tone: Tone; label: string; title: string; action: Content; children: Snippet } = $props();
</script>

<li class="flex flex-wrap items-center gap-3">
  <span class="w-16 shrink-0"><StatusBadge {tone}><ContentView value={label} /></StatusBadge></span>
  <div class="min-w-0 flex-1">
    <p class="text-[0.8125rem] font-medium text-[var(--ui-fg)]"><ContentView value={title} /></p>
    <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">{@render children?.()}</p>
  </div>
  <ContentView value={action} />
</li>

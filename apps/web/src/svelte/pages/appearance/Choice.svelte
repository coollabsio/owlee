<script lang="ts">
  import { cn } from "@/lib/utils";
  import type { Content } from "@/svelte/lib/shared.svelte";
  import TickCircle from "reicon-svelte/icons/TickCircle";
  import ContentView from "@/svelte/ContentView.svelte";
  let {
    label,
    description,
    selected,
    onSelect,
    preview,
  }: {
    label: string;
    description: string;
    selected: boolean;
    onSelect: () => void;
    preview: Content;
  } = $props();
</script>

<button type="button" class={cn("choice-card", selected && "is-selected")} aria-pressed={selected} onclick={onSelect}>
  <div class="choice-card-preview"><ContentView value={preview} /></div>
  <div class="p-3">
    <div class="flex items-center justify-between gap-2">
      <span class="text-sm font-semibold text-[var(--ui-fg)]">
        <ContentView value={label} />
      </span>{#if selected}
        <TickCircle class="choice-card-check size-4"></TickCircle>
      {/if}
    </div>
    <p class="mt-1 text-xs leading-5 text-[var(--ui-fg-faint)]"><ContentView value={description} /></p>
  </div>
</button>

<script lang="ts">
  import { cn } from "@/lib/utils";
  import type { Snippet } from "svelte";
  import type { Content } from "@/svelte/lib/shared.svelte";
  import type { SectionKey } from "./helpers.svelte";
  import ChevronDown from "reicon-svelte/icons/ChevronDown";
  import ContentView from "@/svelte/ContentView.svelte";
  let {
    id,
    title,
    open,
    onToggle,
    actions,
    flush,
    children,
  }: {
    id: SectionKey;
    title: string;
    open: boolean;
    onToggle: () => void;
    actions?: Content;
    flush?: boolean;
    children: Snippet;
  } = $props();
</script>

<section id={`event-${id}`} class="layer-card scroll-mt-20">
  <header class={open ? undefined : "!pb-1"}>
    <button type="button" class="flex items-center gap-1.5 py-0.5 text-left" onclick={onToggle} aria-expanded={open}>
      <ChevronDown
        class={cn("size-3.5 text-[var(--ui-fg-faint)] transition-transform", !open && "-rotate-90")}
        aria-hidden="true"
      ></ChevronDown>
      <h2><ContentView value={title} /></h2>
    </button>
    {#if open && actions}
      <div class="flex flex-wrap items-center gap-2">
        <ContentView value={actions} />
      </div>
    {/if}
  </header>
  {#if open}
    <div class={cn("layer-card-body", flush && "is-flush")}>{@render children?.()}</div>
  {/if}
</section>

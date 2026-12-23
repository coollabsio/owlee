<script lang="ts">
  import { cn } from "@/lib/utils";
  import type { Snippet } from "svelte";
  import type { Content } from "@/svelte/lib/shared.svelte";
  import TitleWithInfo from "./TitleWithInfo.svelte";
  import ContentView from "@/svelte/ContentView.svelte";
  let {
    title,
    info,
    description,
    actions,
    flush,
    children,
    className,
  }: {
    title?: string;
    info?: string;
    description?: string;
    actions?: Content;
    flush?: boolean;
    children: Snippet;
    className?: string;
  } = $props();
</script>

<section class={cn("layer-card", className)}>
  {#if title}<header>
      <div class="min-w-0 py-0.5">
        <h2><TitleWithInfo {title} {info} /></h2>
        {#if description}<p><ContentView value={description} /></p>
        {/if}
      </div>
      {#if actions}
        <div class="flex flex-wrap items-center gap-2"><ContentView value={actions} /></div>
      {/if}
    </header>{/if}
  <div class={cn("layer-card-body", flush && "is-flush")}>{@render children?.()}</div>
</section>

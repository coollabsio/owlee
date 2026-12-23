<script lang="ts">
  import { cn } from "@/lib/utils";
  import type { Content } from "@/svelte/lib/shared.svelte";
  import { documentTitle } from "@/svelte/lib/shared.svelte";
  import TitleWithInfo from "./TitleWithInfo.svelte";
  import ContentView from "@/svelte/ContentView.svelte";
  let {
    title,
    info,
    description,
    actions,
    keepTitle = false,
  }: {
    title: Content;
    info?: string;
    description?: Content;
    actions?: Content;
    keepTitle?: boolean;
  } = $props();
  $effect(() => documentTitle(typeof title === "string" ? title : undefined));
</script>

<div class={cn("page-header", !keepTitle && "is-mobile-title", !keepTitle && !actions && "is-empty-desktop")}>
  <div class="page-header-text">
    <h1><TitleWithInfo {title} {info} /></h1>
    {#if description}<p><ContentView value={description} /></p>
    {/if}
  </div>
  {#if actions}
    <div class="page-header-actions flex flex-wrap items-center gap-2">
      <ContentView value={actions} />
    </div>
  {/if}
</div>

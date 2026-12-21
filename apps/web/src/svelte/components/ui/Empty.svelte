<script lang="ts">
  import type { Content } from "@/svelte/lib/shared.svelte";
  import LayerCard from "./LayerCard.svelte";
  import ContentView from "@/svelte/ContentView.svelte";
  let {
    icon: Icon,
    title,
    body,
    action,
  }: {
    icon?: typeof import("reicon-svelte/icons/Home").default;
    title: string;
    body: string;
    action?: Content;
  } = $props();
</script>

<LayerCard>
  <div class="flex min-h-80 flex-col items-center justify-center gap-4 p-6 text-center text-balance">
    <div class="flex max-w-sm flex-col items-center gap-2">
      {#if Icon}
        <div
          class="mb-2 flex size-8 items-center justify-center rounded-[10px] bg-[var(--ui-muted)] text-[var(--ui-fg)]"
          aria-hidden="true"
        >
          <Icon class="size-5"></Icon>
        </div>
      {/if}
      <h2 class="text-[0.875rem] font-medium tracking-tight text-[var(--ui-fg)]"><ContentView value={title} /></h2>
      <p class="text-[0.875rem] leading-[1.625] text-[var(--ui-fg-faint)]">{body}</p>
    </div>
    {#if action}
      <div class="flex flex-col items-center gap-2.5"><ContentView value={action} /></div>
    {/if}
  </div>
</LayerCard>

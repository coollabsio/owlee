<script lang="ts">
  import { products } from "@/svelte/lib/nav";
  import type { ProductId } from "./helpers.svelte";
  import { setup } from "./helpers.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  let { id }: { id: ProductId } = $props();
  const card = $derived(setup[id]);
  const Icon = $derived(products.find((product) => product.id === id)!.icon);
</script>

<LayerCard className="[&>.layer-card-body]:flex-1">
  <div class="flex h-full flex-col gap-3 p-1">
    <div class="flex items-center gap-2.5">
      <span
        class="flex size-8 shrink-0 items-center justify-center rounded-md border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] text-[var(--ui-fg)]"
      >
        <Icon class="size-4" aria-hidden="true"></Icon>
      </span>
      <h2 class="text-[0.875rem] font-medium text-[var(--ui-fg)]">{card.title}</h2>
    </div>
    <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">{card.text}</p>
    <div class="mt-auto flex flex-wrap gap-2">
      {#each card.actions as action}<a data-route class="button button-highlighted" href={action.to}>
          {action.label}
        </a>{/each}
    </div>
  </div>
</LayerCard>

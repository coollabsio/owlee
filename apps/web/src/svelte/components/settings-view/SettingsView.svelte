<script lang="ts">
  import type { Access } from "@/svelte/lib/nav";
  import { useAccess, useMe } from "@/svelte/lib/workspace.svelte";
  import type { Snippet } from "svelte";
  import { route } from "@/svelte/lib/router.svelte";
  import { documentTitle } from "@/svelte/lib/shared.svelte";
  import { areas } from "./helpers.svelte";
  import Navigate from "@/svelte/Navigate.svelte";
  let {
    title,
    requires,
    children,
  }: {
    title: string;
    requires?: keyof Access;
    children: Snippet;
  } = $props();
  const me = useMe();
  const access = $derived(useAccess());
  const pathname = $derived(route.pathname);
  $effect(() => documentTitle(title));
  const area = $derived(
    areas.find((product) =>
      product.groups.some((group) =>
        group.links.some((link) => pathname === link.to || pathname.startsWith(`${link.to}/`)),
      ),
    ),
  );
</script>

{#if requires && me.isPending}{:else}{#if requires && !access[requires]}
    <Navigate to="/settings" replace />
  {:else}
    <div class="flex w-full flex-col gap-6">
      <header class="settings-header">
        {#if area}<area.icon class="size-[15px] shrink-0" aria-hidden="true"></area.icon><span
            class="settings-header-area"
          >
            {area.label}
          </span><span aria-hidden="true">/</span>{/if}
        <h1>{title}</h1>
      </header>
      {@render children?.()}
    </div>
  {/if}
{/if}

<script lang="ts">
  import { untrack } from "svelte";
  import type { Access, Product } from "@/svelte/lib/nav";
  import { admin, allowed, home, manage, products } from "@/svelte/lib/nav";
  import { cn } from "@/lib/utils";
  import { route } from "@/svelte/lib/router.svelte";
  import { linkActive, productLinks, ownsPath } from "./helpers.svelte";
  import ChevronLeft from "reicon-svelte/icons/ChevronLeft";
  import UpdateItem from "./UpdateItem.svelte";
  let {
    pathname,
    shown,
    onOpenProduct,
    onBack,
    onNavigate,
    access,
  }: {
    access: Access;
    pathname: string;
    shown: Product | null;
    onOpenProduct: () => void;
    onBack: () => void;
    onNavigate?: () => void;
  } = $props();
  const adminActive = $derived(route.pathname === "/admin" || route.pathname.startsWith("/admin/"));
  const content = $derived(shown?.id ?? "root");
  let lastContent = $state(untrack(() => content));

  let enter = $state<"forward" | "back" | null>(null);

  $effect(() => {
    if (lastContent !== content) {
      lastContent = content;
      enter = content === "root" ? "back" : "forward";
    }
  });
</script>

{#key content}
<ul
  class={cn(
    "flex flex-1 flex-col gap-0.5",
    enter === "forward" && "nav-swap-forward",
    enter === "back" && "nav-swap-back",
  )}
>
  {#if shown}
    <li class="mb-1">
      <button
        type="button"
        class="menu-item menu-back"
        data-tip="Back to the main menu"
        aria-label="Back to the main menu"
        onclick={onBack}
      >
        <span class="menu-back-icon"><ChevronLeft class="size-3"></ChevronLeft></span><span class="menu-back-label">
          {shown.label}
        </span>
      </button>
    </li>
    {#each shown.groups as group}
      <li>
        {#if group.label}
          <div class="nav-section mt-3">{group.label}</div>
        {/if}
        <ul class="flex flex-col gap-0.5">
          {#each group.links.filter((link) => allowed(link, access)) as link}
            <li>
              <a
                data-route
                href={link.to}
                data-tip={link.label}
                aria-label={link.label}
                onclick={onNavigate}
                aria-current={linkActive(pathname, link) ? "page" : undefined}
                class={cn("menu-item", ownsPath(pathname, link, productLinks(shown)) && "menu-item-active")}
              >
                <link.icon class="menu-item-icon"></link.icon><span class="menu-item-label">{link.label}</span>
              </a>
            </li>
          {/each}
        </ul>
      </li>
    {/each}
  {:else}
    <li>
      <a
        data-route
        href={home.to}
        data-tip={home.label}
        aria-label={home.label}
        onclick={onNavigate}
        aria-current={route.pathname === home.to ? "page" : undefined}
        class={cn("menu-item", route.pathname === home.to && "menu-item-active")}
      >
        <home.icon class="menu-item-icon"></home.icon><span class="menu-item-label">{home.label}</span>
      </a>
    </li>
    {#each products as product}{const links = $derived(productLinks(product))}{const first = $derived(links.find((link) =>
        allowed(link, access),
      ))}{#if first}{const active = $derived(links.some((link) => linkActive(pathname, link)))}
        <li>
          <a
            data-route
            href={first.to}
            data-tip={product.label}
            aria-label={product.label}
            aria-current={linkActive(pathname, { ...first, end: false }) ? "page" : undefined}
            onclick={() => {
              onOpenProduct();
              onNavigate?.();
            }}
            class={cn("menu-item", active && "menu-item-active")}
          >
            <product.icon class="menu-item-icon"></product.icon><span class="menu-item-label">{product.label}</span>
          </a>
        </li>
      {/if}
    {/each}
    <li>
      <div class="nav-section mt-3">Manage</div>
      <ul class="flex flex-col gap-0.5">
        {#each manage as link}
          <li>
            <a
              data-route
              href={link.to}
              data-tip={link.label}
              aria-label={link.label}
              onclick={onNavigate}
              aria-current={linkActive(pathname, link) ? "page" : undefined}
              class={cn("menu-item", linkActive(pathname, link) && "menu-item-active")}
            >
              <link.icon class="menu-item-icon"></link.icon><span class="menu-item-label">{link.label}</span>
            </a>
          </li>
        {/each}
      </ul>
    </li>
    {#if access.admin}
      <li class="mt-auto">
        <UpdateItem /><a
          data-route
          href="/admin"
          data-tip={admin.label}
          aria-label={admin.label}
          onclick={onNavigate}
          aria-current={adminActive ? "page" : undefined}
          class={cn("menu-item menu-item-neutral", adminActive && "menu-item-active")}
        >
          <admin.icon class="menu-item-icon"></admin.icon><span class="menu-item-label">{admin.label}</span>
        </a>
      </li>
    {/if}
  {/if}
</ul>
{/key}

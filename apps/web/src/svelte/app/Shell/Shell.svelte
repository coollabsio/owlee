<script lang="ts">
  import { account, admin, products, settings } from "@/svelte/lib/nav";
  import { modKeyLabel } from "@/svelte/components/command-palette/helpers.svelte";
  import { toggleTheme } from "@/lib/shortcuts";
  import { signOut } from "@/lib/api";
  import { useAccess, useMe } from "@/svelte/lib/workspace.svelte";
  import { cn } from "@/lib/utils";
  import type { Snippet } from "svelte";
  import { untrack } from "svelte";
  import { route, navigate } from "@/svelte/lib/router.svelte";
  import { linkActive, productLinks } from "./helpers.svelte";
  import Search from "reicon-svelte/icons/Search4";
  import SidebarLeft from "reicon-svelte/icons/SidebarLeft";
  import SidebarRight2 from "reicon-svelte/icons/SidebarRight2";
  import X from "reicon-svelte/icons/X";
  import Notifications from "@/svelte/Notifications.svelte";
  import SponsorReminder from "@/svelte/app/SponsorReminder/SponsorReminder.svelte";
  import CommandPalette from "@/svelte/components/command-palette/CommandPalette.svelte";
  import ShortcutHelp from "@/svelte/components/shortcut-help/ShortcutHelp.svelte";
  import IconTooltips from "@/svelte/components/icon-tooltips/IconTooltips.svelte";
  import ProfileMenu from "@/svelte/components/profile-menu/ProfileMenu.svelte";
  import ScopeSwitcher from "@/svelte/components/scope-switcher/ScopeSwitcher.svelte";
  import NavItems from "./NavItems.svelte";
  import Logo from "./Logo.svelte";
  import AlphaLink from "./AlphaLink.svelte";
  let { children }: { children: Snippet } = $props();

  const location = route;
  const me = useMe();
  const access = $derived(useAccess());
  let open = $state(false);

  let mainMenu = $state(false);

  let collapsed = $state((() => localStorage.getItem("sidebarCollapsed") === "true")());
  let searchOpen = $state(false);

  let helpOpen = $state(false);

  const showShortcuts = () => (helpOpen = true);
  let tooltip = $state<{ text: string; x: number; y: number } | null>(null);

  $effect(() => {
    return untrack(() => {
      function onKeyDown(event: KeyboardEvent) {
        const target = event.target as HTMLElement;
        const typing = target.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName);
        const mod = event.metaKey || event.ctrlKey;
        const key = event.key.toLowerCase();
        if (mod && !event.shiftKey && !event.altKey && key === "k") {
          helpOpen = false;
          searchOpen = !searchOpen;
        } else if (mod && !event.shiftKey && !event.altKey && key === ",") {
          searchOpen = false;
          helpOpen = false;
          navigate("/settings");
        } else if (mod && event.shiftKey && !event.altKey && key === "l") {
          toggleTheme();
        } else if (!mod && !event.altKey && !typing && key === "/") {
          searchOpen = true;
        } else if (!mod && !event.altKey && !typing && key === "?") {
          searchOpen = false;
          helpOpen = true;
        } else return;
        event.preventDefault();
      }
      window.addEventListener("keydown", onKeyDown);
      return () => window.removeEventListener("keydown", onKeyDown);
    });
  });
  const views = $derived([...products, settings, account, admin]);
  const routeProduct = $derived(
    views.find((product) => productLinks(product).some((link) => linkActive(location.pathname, link))),
  );
  const shown = $derived(mainMenu ? null : (routeProduct ?? null));
  $effect(() => {
    void location.pathname;
    mainMenu = false;
  });

  function showTooltip(event: Event) {
    if (!collapsed) return;
    const row = (event.target as HTMLElement).closest<HTMLElement>(".menu-item");
    const text = row?.dataset.tip;
    if (!row || !text) return (tooltip = null);
    const rect = row.getBoundingClientRect();
    tooltip = { text, x: rect.right + 4, y: rect.top + rect.height / 2 };
  }
  function toggleSidebar() {
    collapsed = !collapsed;
    localStorage.setItem("sidebarCollapsed", String(collapsed));
  }
  async function logout() {
    await signOut();
    navigate("/login");
  }
</script>

{#snippet searchButton(onClick?: () => void)}
  <div class="sidebar-search-wrap px-1 pb-3">
    <button
      type="button"
      class="menu-item sidebar-search"
      data-tip="Search"
      aria-label={`Search (${modKeyLabel} or /)`}
      onclick={() => {
        onClick?.();
        searchOpen = true;
      }}
    >
      <span class="flex min-w-0 items-center gap-2.5">
        <Search class="menu-item-icon sidebar-search-icon"></Search><span class="menu-item-label">Search</span>
      </span><kbd>{modKeyLabel}</kbd>
    </button>
  </div>
{/snippet}
{#snippet nav(onNavigate?: () => void)}
  <NavItems
    pathname={location.pathname}
    {shown}
    onOpenProduct={() => (mainMenu = false)}
    onBack={() => (mainMenu = true)}
    {onNavigate}
    {access}
  />
{/snippet}
<div class={cn("app-shell min-h-svh text-[var(--color-fg)]", collapsed && "is-collapsed")}>
  <div class="mobile-topbar sticky top-0 z-40 flex items-center justify-between gap-3 px-4 py-2.5 sm:px-6 lg:hidden">
    <div class="flex min-w-0 flex-1 items-center gap-2.5">
      <a data-route href="/" class="mobile-logo-tile" aria-label="Home">
        <Logo className="size-[1.125rem]" />
      </a><ScopeSwitcher topbar />
    </div>
    <div class="flex shrink-0 items-center gap-1">
      <AlphaLink /><ProfileMenu user={me.data} onLogout={logout} compact /><button
        type="button"
        class="icon-button mobile-drawer-toggle"
        onclick={() => (open = true)}
        aria-label="Open menu"
        aria-expanded={open}
      >
        <SidebarRight2 class="size-5"></SidebarRight2>
      </button>
    </div>
  </div>
  {#if open}
    <div class="fixed inset-0 z-50 lg:hidden">
      <button class="absolute inset-0 bg-black/50" aria-label="Close menu" onclick={() => (open = false)}></button>
      <div
        class="app-drawer absolute inset-y-0 right-0 flex w-72 max-w-[85vw] flex-col shadow-[var(--ui-modal-shadow)]"
      >
        <div class="flex shrink-0 justify-end px-2 pt-2">
          <button type="button" class="icon-button" onclick={() => (open = false)} aria-label="Close menu">
            <X class="size-4"></X>
          </button>
        </div>
        <div class="flex flex-1 flex-col overflow-y-auto px-3 pb-3">
          {@render searchButton(() => (open = false))}{@render nav(() => (open = false))}
        </div>
      </div>
    </div>
  {/if}
  <aside
    class={cn(
      "app-sidebar fixed top-0 bottom-0 left-0 z-30 hidden flex-col transition-[width] duration-200 lg:flex",
      collapsed ? "sidebar-collapsed w-16" : "w-56",
    )}
  >
    <div class="sidebar-header flex h-14 shrink-0 items-center px-3"><ScopeSwitcher /></div>
    <nav
      class="flex min-h-0 flex-1 flex-col overflow-y-auto px-3 pb-2"
      onmouseover={showTooltip}
      onfocusin={showTooltip}
      onmouseleave={() => (tooltip = null)}
      onfocusout={() => (tooltip = null)}
    >
      {@render searchButton()}{@render nav()}
    </nav>
    <div class={cn("sidebar-footer flex shrink-0 items-center gap-1 px-3 py-2", collapsed && "flex-col")}>
      <ProfileMenu user={me.data} onLogout={logout} /><AlphaLink /><button
        type="button"
        class="menu-item sidebar-toggle"
        title={collapsed ? "Expand sidebar" : "Collapse sidebar"}
        aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
        aria-expanded={!collapsed}
        onclick={toggleSidebar}
      >
        <SidebarLeft class={cn("sidebar-toggle-icon", collapsed && "rotate-180")} aria-hidden="true"></SidebarLeft>
      </button>
    </div>
  </aside>
  <main
    class={cn(
      "app-main min-h-svh bg-[var(--ui-canvas)] px-5 py-6 transition-[margin] duration-200 sm:px-8 lg:px-10 lg:pt-7 lg:pb-10",
      collapsed ? "lg:ml-16" : "lg:ml-56",
    )}
  >
    <div class="app-content mx-auto w-full max-w-[87.5rem]">{@render children()}</div>
  </main>
  {#if collapsed && tooltip}
    <div class="sidebar-tooltip" style:left={tooltip.x + "px"} style:top={tooltip.y + "px"}>
      {tooltip.text}
    </div>
  {/if}
  <CommandPalette open={searchOpen} onClose={() => (searchOpen = false)} onShowShortcuts={showShortcuts} /><ShortcutHelp
    open={helpOpen}
    onClose={() => (helpOpen = false)}
  /><IconTooltips /><SponsorReminder /><Notifications />
</div>

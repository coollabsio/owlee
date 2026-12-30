<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { account, admin, allowed, home, products, settings } from "@/svelte/lib/nav";
  import type { NavLinkItem } from "@/svelte/lib/nav";
  import type { Agent, ErrorApp, Incident, InsightLink, InsightSite, Monitor, Paged, StatusPage } from "@/lib/api";
  import { api } from "@/lib/api";
  import { useAccess, useListScope } from "@/svelte/lib/workspace.svelte";
  import { shortcutKeys, toggleTheme } from "@/lib/shortcuts";
  import { cn } from "@/lib/utils";
  import { navigate } from "@/svelte/lib/router.svelte";
  import type { Entry, Section } from "./helpers.svelte";
  import { RESULTS_PER_GROUP, EMPTY_NAVIGATION, matches } from "./helpers.svelte";
  import Search from "reicon-svelte/icons/Search4";
  import Setting2 from "reicon-svelte/icons/Setting2";
  import ShortcutKeys from "@/svelte/components/shortcut-help/ShortcutKeys.svelte";

  import Portal from "@/svelte/Portal.svelte";
  let { open, onClose, onShowShortcuts }: { open: boolean; onClose: () => void; onShowShortcuts: () => void } =
    $props();

  let query = $state("");

  let active = $state(0);

  let input = $state<HTMLInputElement | null>(null);
  let list = $state<HTMLDivElement | null>(null);
  const scope = $derived(useListScope());
  const scopedList = <T,>(name: string, path: string) => ({
    queryKey: scope.key(name),
    queryFn: () => api<T[]>(scope.path(path)),
    enabled: open,
  });
  const monitors = createQuery(() => scopedList<Monitor>("monitors", "/api/monitors"));
  const pages = createQuery(() => scopedList<StatusPage>("pages", "/api/pages"));
  const incidents = createQuery(() => ({
    queryKey: scope.key("incidents", "palette"),
    queryFn: () => api<Paged<Incident>>(scope.path("/api/incidents")).then((page) => page.items),
    enabled: open,
  }));
  const sites = createQuery(() => scopedList<InsightSite>("sites", "/api/sites"));
  const links = createQuery(() => scopedList<InsightLink>("links", "/api/links"));
  const apps = createQuery(() => scopedList<ErrorApp>("apps", "/api/error-apps"));
  const agents = createQuery(() => scopedList<Agent>("agents", "/api/agents"));
  const access = $derived(useAccess());
  const navigation = $derived.by(() => {
    const go = (link: NavLinkItem, product?: string): Entry => ({
      id: `nav-${link.to}`,
      title: `Go to ${link.label}`,
      icon: link.icon,
      meta: product,
      to: link.to,
    });
    return [
      go(home),
      ...[...products, settings, account, admin].flatMap((product) =>
        product.groups.flatMap((group) =>
          group.links.filter((link) => allowed(link, access)).map((link) => go(link, product.label)),
        ),
      ),
    ];
  });
  const general = $derived.by(() => [
    { id: "theme", title: "Change theme", icon: Setting2, keys: shortcutKeys("Change theme"), run: toggleTheme },
    { id: "settings", title: "Open settings", icon: Setting2, keys: shortcutKeys("Open settings"), to: "/settings" },
    {
      id: "shortcuts",
      title: "Show keyboard shortcuts",
      icon: Setting2,
      keys: shortcutKeys("Show keyboard shortcuts"),
      run: onShowShortcuts,
    },
  ]);
  const data = $derived.by(() => {
    const icons = new Map(navigation.map((entry) => [entry.to, entry.icon]));
    const icon = (to: string) => icons.get(to) ?? Search;
    const section = <T,>(
      heading: string,
      rows: T[] | undefined,
      entry: (row: T) => Omit<Entry, "icon">,
      listPath: string,
    ): Section => ({
      heading,
      entries: (rows ?? []).map((row) => ({ ...entry(row), icon: icon(listPath) })),
    });
    return [
      section(
        "Monitors",
        monitors.data,
        (m) => ({ id: `monitor-${m.id}`, title: m.name, meta: m.url, to: `/monitors/${m.id}` }),
        "/monitors",
      ),
      section(
        "Status pages",
        pages.data,
        (p) => ({ id: `page-${p.id}`, title: p.title, meta: `/status/${p.slug}`, to: `/pages/${p.id}` }),
        "/pages",
      ),
      section(
        "Incidents",
        incidents.data,
        (i) => ({ id: `incident-${i.id}`, title: i.title, meta: i.status, to: `/incidents/${i.id}` }),
        "/incidents",
      ),
      section("Agents", agents.data, (a) => ({ id: `agent-${a.id}`, title: a.name, to: "/agents" }), "/agents"),
      section(
        "Error apps",
        apps.data,
        (a) => ({ id: `app-${a.id}`, title: a.name, meta: a.platform, to: `/errors/apps/${a.id}` }),
        "/errors/apps",
      ),
      section(
        "Sites",
        sites.data,
        (s) => ({ id: `site-${s.id}`, title: s.name, meta: s.domain, to: `/analytics/${s.id}` }),
        "/analytics",
      ),
      section(
        "Links",
        links.data,
        (l) => ({ id: `link-${l.id}`, title: `/${l.slug}`, meta: l.destination, to: `/links/${l.id}` }),
        "/links",
      ),
    ];
  });
  const sections = $derived.by(() => {
    const needle = query.trim().toLowerCase();
    const all: Section[] = needle
      ? [
          ...data.map((section) => ({
            ...section,
            entries: section.entries.filter((entry) => matches(entry, needle)).slice(0, RESULTS_PER_GROUP),
          })),
          { heading: "Navigation", entries: navigation.filter((entry) => matches(entry, needle)) },
          { heading: "General", entries: general.filter((entry) => matches(entry, needle)) },
        ]
      : [
          { heading: "Navigation", entries: navigation.slice(0, EMPTY_NAVIGATION) },
          { heading: "General", entries: general },
        ];
    return all.filter((section) => section.entries.length > 0);
  });
  const results = $derived(sections.flatMap((section) => section.entries));
  $effect(() => {
    if (!open) return;
    query = "";
    active = 0;
    input?.focus();
  });
  $effect(() => {
    void query;
    active = 0;
  });
  $effect(() => {
    list?.querySelector(`[data-index="${active}"]`)?.scrollIntoView({ block: "nearest" });
  });
  function select(entry: Entry | undefined) {
    if (!entry) return;
    onClose();
    if (entry.to) navigate(entry.to);
    else entry.run?.();
  }
  function onKeyDown(event: KeyboardEvent) {
    if (event.key === "ArrowDown") active = Math.min(results.length - 1, active + 1);
    else if (event.key === "ArrowUp") active = Math.max(0, active - 1);
    else if (event.key === "Enter") select(results[active]);
    else if (event.key === "Escape") onClose();
    else return;
    event.preventDefault();
  }
  const loading = $derived([monitors, pages, incidents, sites, links, apps, agents].some((q) => q.isLoading));
  const description =
    "Search monitors, agents, status pages, incidents, error apps, sites and links, or jump to a page.";
</script>

{#if open}
  <Portal>
    <div
      class="command-palette-root"
      role="dialog"
      aria-modal="true"
      aria-label="Command menu"
      aria-describedby="command-palette-description"
    >
      <button type="button" class="command-palette-backdrop" aria-label="Close search" onclick={onClose}></button>
      <div class="command-palette">
        <p id="command-palette-description" class="sr-only">{description}</p>
        <div class="command-palette-header">
          <Search class="command-palette-search-icon" aria-hidden="true"></Search><input
            bind:this={input}
            class="command-palette-input"
            placeholder="Search monitors, status pages, incidents, sites and more…"
            value={query}
            oninput={(event) => (query = event.currentTarget.value)}
            onkeydown={onKeyDown}
            role="combobox"
            aria-expanded="true"
            aria-controls="command-palette-results"
            aria-activedescendant={results[active] ? `command-palette-item-${active}` : undefined}
            autocomplete="off"
            spellcheck={false}
          /><kbd class="command-palette-kbd">esc</kbd>
        </div>
        <div bind:this={list} id="command-palette-results" role="listbox" class="command-palette-body">
          {#if results.length === 0}<p class="command-palette-empty">
              {loading ? "Loading…" : `No results for “${query}”`}
            </p>
          {:else}{#each sections as section}
              <div role="group" aria-label={section.heading}>
                <div class="command-palette-group-label" aria-hidden="true">{section.heading}</div>
                {#each section.entries as entry}{const at = $derived(results.indexOf(entry))}<button
                    type="button"
                    id={`command-palette-item-${at}`}
                    role="option"
                    aria-selected={at === active}
                    data-index={at}
                    class={cn("command-palette-item", at === active && "is-active")}
                    onmousemove={() => (active = at)}
                    onclick={() => select(entry)}
                  >
                    <entry.icon class="command-palette-item-icon" aria-hidden="true"></entry.icon><span
                      class="command-palette-item-name"
                    >
                      {entry.title}
                    </span>{#if entry.keys}
                      <ShortcutKeys keys={entry.keys} className="command-palette-item-meta" />
                    {:else}{#if entry.meta}<span class="command-palette-item-meta">{entry.meta}</span>{/if}
                    {/if}
                  </button>
                {/each}
              </div>
            {/each}
          {/if}
        </div>
      </div>
    </div>
  </Portal>
{/if}

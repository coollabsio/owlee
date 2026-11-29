import { useQuery } from "@tanstack/react-query";
import { type KeyboardEvent, useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useNavigate } from "react-router";
import { type IconComponent, Search4 as Search, Setting2 } from "reicon-react";
import { account, admin, allowed, home, type NavLinkItem, products, settings } from "@/app/nav";
import { ShortcutKeys } from "@/components/shortcut-help";
import {
  type Agent,
  api,
  type ErrorApp,
  type Incident,
  type InsightLink,
  type InsightSite,
  type Monitor,
  type Paged,
  type StatusPage,
} from "@/lib/api";
import { useAccess } from "@/lib/me";
import { isMac, shortcutKeys, toggleTheme } from "@/lib/shortcuts";
import { useListScope } from "@/lib/workspace";
import { cn } from "@/lib/utils";

type Entry = {
  id: string;
  title: string;
  icon: IconComponent;
  /** Right-aligned hint; a binding's key caps replace it. */
  meta?: string;
  keys?: string;
  /** Where the entry goes; without it, `run` acts in place. */
  to?: string;
  run?: () => void;
};

type Section = { heading: string; entries: Entry[] };

/** Hits per data group while searching, so one kind never crowds out the others. */
const RESULTS_PER_GROUP = 6;
/** Navigation rows on the empty palette. */
const EMPTY_NAVIGATION = 9;

export const modKeyLabel = isMac ? "⌘K" : "Ctrl K";

const matches = (entry: Entry, needle: string) => `${entry.title} ${entry.meta ?? ""}`.toLowerCase().includes(needle);

/* Global search, after Orbit's command menu: a filled search box on top and
   the results in an inset well, grouped by kind. Lists share the page query keys. */
export function CommandPalette({ open, onClose, onShowShortcuts }: { open: boolean; onClose: () => void; onShowShortcuts: () => void }) {
  const navigate = useNavigate();
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);

  const scope = useListScope();
  const scopedList = <T,>(name: string, path: string) => ({ queryKey: scope.key(name), queryFn: () => api<T[]>(scope.path(path)), enabled: open });
  const monitors = useQuery(scopedList<Monitor>("monitors", "/api/monitors"));
  const pages = useQuery(scopedList<StatusPage>("pages", "/api/pages"));
  const incidents = useQuery({
    queryKey: scope.key("incidents", "palette"),
    queryFn: () => api<Paged<Incident>>(scope.path("/api/incidents")).then((page) => page.items),
    enabled: open,
  });
  const sites = useQuery(scopedList<InsightSite>("sites", "/api/sites"));
  const links = useQuery(scopedList<InsightLink>("links", "/api/links"));
  const apps = useQuery(scopedList<ErrorApp>("apps", "/api/error-apps"));
  const agents = useQuery(scopedList<Agent>("agents", "/api/agents"));
  const access = useAccess();

  const navigation = useMemo<Entry[]>(() => {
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
        product.groups.flatMap((group) => group.links.filter((link) => allowed(link, access)).map((link) => go(link, product.label))),
      ),
    ];
  }, [access]);

  const general = useMemo<Entry[]>(
    () => [
      { id: "theme", title: "Change theme", icon: Setting2, keys: shortcutKeys("Change theme"), run: toggleTheme },
      { id: "settings", title: "Open settings", icon: Setting2, keys: shortcutKeys("Open settings"), to: "/settings" },
      { id: "shortcuts", title: "Show keyboard shortcuts", icon: Setting2, keys: shortcutKeys("Show keyboard shortcuts"), run: onShowShortcuts },
    ],
    [onShowShortcuts],
  );

  const data = useMemo<Section[]>(() => {
    const icons = new Map(navigation.map((entry) => [entry.to, entry.icon]));
    const icon = (to: string) => icons.get(to) ?? Search;
    const section = <T,>(heading: string, rows: T[] | undefined, entry: (row: T) => Omit<Entry, "icon">, listPath: string): Section => ({
      heading,
      entries: (rows ?? []).map((row) => ({ ...entry(row), icon: icon(listPath) })),
    });
    return [
      section("Monitors", monitors.data, (m) => ({ id: `monitor-${m.id}`, title: m.name, meta: m.url, to: `/monitors/${m.id}` }), "/monitors"),
      section("Status pages", pages.data, (p) => ({ id: `page-${p.id}`, title: p.title, meta: `/status/${p.slug}`, to: `/pages/${p.id}` }), "/pages"),
      section("Incidents", incidents.data, (i) => ({ id: `incident-${i.id}`, title: i.title, meta: i.status, to: `/incidents/${i.id}` }), "/incidents"),
      section("Agents", agents.data, (a) => ({ id: `agent-${a.id}`, title: a.name, to: "/agents" }), "/agents"),
      section("Error apps", apps.data, (a) => ({ id: `app-${a.id}`, title: a.name, meta: a.platform, to: `/errors/apps/${a.id}` }), "/errors/apps"),
      section("Sites", sites.data, (s) => ({ id: `site-${s.id}`, title: s.name, meta: s.domain, to: `/analytics/${s.id}` }), "/analytics"),
      section("Links", links.data, (l) => ({ id: `link-${l.id}`, title: `/${l.slug}`, meta: l.destination, to: `/links/${l.id}` }), "/links"),
    ];
  }, [navigation, monitors.data, pages.data, incidents.data, agents.data, apps.data, sites.data, links.data]);

  const sections = useMemo<Section[]>(() => {
    const needle = query.trim().toLowerCase();
    const all: Section[] = needle
      ? [
          ...data.map((section) => ({ ...section, entries: section.entries.filter((entry) => matches(entry, needle)).slice(0, RESULTS_PER_GROUP) })),
          { heading: "Navigation", entries: navigation.filter((entry) => matches(entry, needle)) },
          { heading: "General", entries: general.filter((entry) => matches(entry, needle)) },
        ]
      : [
          { heading: "Navigation", entries: navigation.slice(0, EMPTY_NAVIGATION) },
          { heading: "General", entries: general },
        ];
    return all.filter((section) => section.entries.length > 0);
  }, [data, navigation, general, query]);
  const results = sections.flatMap((section) => section.entries);

  useEffect(() => {
    if (!open) return;
    setQuery("");
    setActive(0);
    input.current?.focus();
  }, [open]);

  useEffect(() => setActive(0), [query]);

  useEffect(() => {
    list.current?.querySelector(`[data-index="${active}"]`)?.scrollIntoView({ block: "nearest" });
  }, [active]);

  function select(entry: Entry | undefined) {
    if (!entry) return;
    onClose();
    if (entry.to) navigate(entry.to);
    else entry.run?.();
  }

  function onKeyDown(event: KeyboardEvent<HTMLInputElement>) {
    if (event.key === "ArrowDown") setActive((index) => Math.min(results.length - 1, index + 1));
    else if (event.key === "ArrowUp") setActive((index) => Math.max(0, index - 1));
    else if (event.key === "Enter") select(results[active]);
    else if (event.key === "Escape") onClose();
    else return;
    event.preventDefault();
  }

  if (!open) return null;
  const loading = [monitors, pages, incidents, sites, links, apps, agents].some((q) => q.isLoading);
  const description = "Search monitors, agents, status pages, incidents, error apps, sites and links, or jump to a page.";
  let index = -1;
  return createPortal(
    <div className="command-palette-root" role="dialog" aria-modal="true" aria-label="Command menu" aria-describedby="command-palette-description">
      <button type="button" className="command-palette-backdrop" aria-label="Close search" onClick={onClose} />
      <div className="command-palette">
        <p id="command-palette-description" className="sr-only">{description}</p>
        <div className="command-palette-header">
          <Search className="command-palette-search-icon" aria-hidden="true" />
          <input
            ref={input}
            className="command-palette-input"
            placeholder="Search monitors, status pages, incidents, sites and more…"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            onKeyDown={onKeyDown}
            role="combobox"
            aria-expanded="true"
            aria-controls="command-palette-results"
            aria-activedescendant={results[active] ? `command-palette-item-${active}` : undefined}
            autoComplete="off"
            spellCheck={false}
          />
          <kbd className="command-palette-kbd">esc</kbd>
        </div>
        <div ref={list} id="command-palette-results" role="listbox" className="command-palette-body">
          {results.length === 0 ? (
            <p className="command-palette-empty">{loading ? "Loading…" : `No results for “${query}”`}</p>
          ) : (
            sections.map((section) => (
              <div key={section.heading} role="group" aria-label={section.heading}>
                <div className="command-palette-group-label" aria-hidden="true">{section.heading}</div>
                {section.entries.map((entry) => {
                  index += 1;
                  const at = index;
                  return (
                    <button
                      key={entry.id}
                      type="button"
                      id={`command-palette-item-${at}`}
                      role="option"
                      aria-selected={at === active}
                      data-index={at}
                      className={cn("command-palette-item", at === active && "is-active")}
                      onMouseMove={() => setActive(at)}
                      onClick={() => select(entry)}
                    >
                      <entry.icon className="command-palette-item-icon" aria-hidden="true" />
                      <span className="command-palette-item-name">{entry.title}</span>
                      {entry.keys ? (
                        <ShortcutKeys keys={entry.keys} className="command-palette-item-meta" />
                      ) : entry.meta ? (
                        <span className="command-palette-item-meta">{entry.meta}</span>
                      ) : null}
                    </button>
                  );
                })}
              </div>
            ))
          )}
        </div>
      </div>
    </div>,
    document.body,
  );
}

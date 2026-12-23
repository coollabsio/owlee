type IconComponent = typeof import("reicon-svelte/icons/Home").default;
import { isMac } from "@/lib/shortcuts";
export type Entry = {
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
export type Section = { heading: string; entries: Entry[] };
export const RESULTS_PER_GROUP = 6;
export const EMPTY_NAVIGATION = 9;
export const modKeyLabel = isMac ? "⌘K" : "Ctrl K";
export const matches = (entry: Entry, needle: string) =>
  `${entry.title} ${entry.meta ?? ""}`.toLowerCase().includes(needle);

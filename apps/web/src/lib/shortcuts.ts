import { setAppearance } from "@/lib/appearance";

export const isMac = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform);

export type Shortcut = { title: string; group: "General" | "Command menu"; keys: string[] };

/** Every binding, as the help dialog lists it. Keys are `Mod+Shift+L` steps; Shell.tsx handles them. */
export const SHORTCUTS: Shortcut[] = [
  { title: "Open command menu", group: "General", keys: ["Mod+K"] },
  { title: "Search", group: "General", keys: ["/"] },
  { title: "Show keyboard shortcuts", group: "General", keys: ["?"] },
  { title: "Open settings", group: "General", keys: ["Mod+,"] },
  { title: "Change theme", group: "General", keys: ["Mod+Shift+L"] },
  { title: "Move through results", group: "Command menu", keys: ["↑", "↓"] },
  { title: "Open the result", group: "Command menu", keys: ["Enter"] },
  { title: "Close", group: "Command menu", keys: ["Esc"] },
];

export const shortcutKeys = (title: string) => SHORTCUTS.find((shortcut) => shortcut.title === title)?.keys[0];

/** The key caps of one binding: `Mod+Shift+L` is ⌘ ⇧ L on macOS, Ctrl Shift L elsewhere. */
export function keyParts(keys: string) {
  const names: Record<string, string> = isMac ? { Mod: "⌘", Shift: "⇧", Alt: "⌥" } : { Mod: "Ctrl" };
  return keys.split(/\+(?=.)/).map((part) => names[part] ?? part);
}

/** Flips the theme in view: light to dark, and dark (or a dark custom theme) to light. */
export function toggleTheme() {
  setAppearance({ theme: document.documentElement.classList.contains("dark") ? "light" : "dark" });
}

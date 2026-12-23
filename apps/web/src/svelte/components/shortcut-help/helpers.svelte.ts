import { SHORTCUTS } from "@/lib/shortcuts";
export const GROUPS = [...new Set(SHORTCUTS.map((shortcut) => shortcut.group))];

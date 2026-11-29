import { useState } from "react";
import { Dialog, Input } from "@/components/ui";
import { keyParts, SHORTCUTS } from "@/lib/shortcuts";
import { cn } from "@/lib/utils";

/** A binding as key caps. */
export function ShortcutKeys({ keys, className }: { keys: string; className?: string }) {
  return (
    <span className={cn("shortcut-keys", className)}>
      {keyParts(keys).map((part) => (
        <kbd key={part}>{part}</kbd>
      ))}
    </span>
  );
}

const GROUPS = [...new Set(SHORTCUTS.map((shortcut) => shortcut.group))];

/** Every keyboard shortcut, grouped, with a filter. Opened with `?`. */
export function ShortcutHelp({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [query, setQuery] = useState("");
  const needle = query.trim().toLowerCase();
  const rows = SHORTCUTS.filter(
    (row) => !needle || row.title.toLowerCase().includes(needle) || row.keys.some((keys) => keys.toLowerCase().includes(needle)),
  );

  return (
    <Dialog
      open={open}
      title="Keyboard shortcuts"
      onClose={() => {
        setQuery("");
        onClose();
      }}
    >
      <Input
        type="search"
        aria-label="Search shortcuts"
        placeholder="Search shortcuts…"
        value={query}
        onChange={(event) => setQuery(event.target.value)}
        className="shortcut-help-search"
      />
      {rows.length === 0 ? <p className="shortcut-help-empty">No shortcut matches “{query.trim()}”.</p> : null}
      {GROUPS.map((group) => {
        const groupRows = rows.filter((row) => row.group === group);
        return groupRows.length > 0 ? (
          <section key={group} role="group" aria-label={group} className="shortcut-help-group">
            <h3>{group}</h3>
            <ul>
              {groupRows.map((row) => (
                <li key={row.title}>
                  <span className="truncate">{row.title}</span>
                  <span className="shortcut-help-keys">
                    {row.keys.map((keys) => (
                      <ShortcutKeys key={keys} keys={keys} />
                    ))}
                  </span>
                </li>
              ))}
            </ul>
          </section>
        ) : null;
      })}
    </Dialog>
  );
}

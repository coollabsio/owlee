/** The UI of Owlee: React (Classic, the default) or Svelte (New, alpha). */
export type UiInterface = "react" | "svelte";

// One key in both stores: localStorage keeps the choice in Appearance for the browser,
// sessionStorage keeps a `?ui=` switch for one tab.
const key = "owlee:ui";

const isInterface = (value: unknown): value is UiInterface => value === "react" || value === "svelte";

/** A `?ui=react` or `?ui=svelte` switch holds for this tab. Remove it before either router reads the URL. */
export function takeUrlSwitch() {
  const url = new URL(location.href);
  const ui = url.searchParams.get("ui");
  if (!isInterface(ui)) return;
  sessionStorage.setItem(key, ui);
  url.searchParams.delete("ui");
  history.replaceState(history.state, "", url);
}

/** The UI of this tab: a `?ui=` switch, else the choice in Appearance, else React. */
export function currentInterface(): UiInterface {
  const tab = sessionStorage.getItem(key);
  if (isInterface(tab)) return tab;
  const saved = localStorage.getItem(key);
  return isInterface(saved) ? saved : "react";
}

/** Saves the choice for this browser and loads the page again in that UI. */
export function chooseInterface(value: UiInterface) {
  localStorage.setItem(key, value);
  sessionStorage.removeItem(key);
  location.reload();
}

export const interfaceOptions: { value: UiInterface; label: string; description: string }[] = [
  { value: "react", label: "Classic", description: "The interface that Owlee uses by default." },
  { value: "svelte", label: "New", description: "The same Owlee, rewritten in Svelte to make it faster." },
];

export const interfaceNote =
  "The new interface is in alpha. It has the same pages and functions as the classic interface, rewritten in Svelte for faster page loads. Some pages can still have bugs or small differences. You can switch back here at any time.";

export const issuesUrl = "https://github.com/coollabsio/owlee/issues";

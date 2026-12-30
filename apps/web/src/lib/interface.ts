/** The UI of Owlee: Svelte (New, the default) or React (Classic, the fallback for one release). */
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

/** The UI of this tab: a `?ui=` switch, else the choice in Appearance, else Svelte. */
export function currentInterface(): UiInterface {
  const tab = sessionStorage.getItem(key);
  if (isInterface(tab)) return tab;
  const saved = localStorage.getItem(key);
  return isInterface(saved) ? saved : "svelte";
}

/** Saves the choice for this browser and loads the page again in that UI. */
export function chooseInterface(value: UiInterface) {
  localStorage.setItem(key, value);
  sessionStorage.removeItem(key);
  location.reload();
}

export const interfaceOptions: { value: UiInterface; label: string; description: string }[] = [
  { value: "svelte", label: "New", description: "The interface that Owlee uses by default." },
  { value: "react", label: "Classic", description: "The interface before the Svelte rewrite." },
];

export const interfaceNote =
  "Both interfaces have the same pages and functions. The new one is rewritten in Svelte for faster page loads. The next release removes the classic interface, so report what keeps you on it.";

export const issuesUrl = "https://github.com/coollabsio/owlee/issues";

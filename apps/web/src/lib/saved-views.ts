export type SavedView = { name: string; query: string };

/** The saved issue views from their localStorage entry. A missing or broken entry reads as no views. */
export function parseSavedViews(raw: string | null): SavedView[] {
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw ?? "[]");
  } catch {
    return [];
  }
  if (!Array.isArray(parsed)) return [];
  return parsed.filter(
    (view): view is SavedView => typeof view?.name === "string" && typeof view?.query === "string",
  );
}

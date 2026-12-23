export const STORAGE_KEY = "owlee:sponsor_reminder_dismissed";
export const SPONSOR_URL = "https://github.com/sponsors/coollabsio";
export const OTHER_WAYS_URL = "https://coollabs.io/sponsorships?ref=owlee";
export function readDismissedAt(): string | null {
  try {
    return localStorage.getItem(STORAGE_KEY);
  } catch {
    return null;
  }
}

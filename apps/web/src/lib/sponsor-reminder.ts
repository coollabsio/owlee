/** Like Coolify and Orbit: a dismissal holds for the rest of its calendar month, so the reminder comes back once a month. */
export function shouldShowSponsorReminder(dismissedAt: string | null, now: Date): boolean {
  const time = Number(dismissedAt);
  if (!dismissedAt || !Number.isFinite(time)) return true;
  const dismissed = new Date(time);
  return dismissed.getFullYear() !== now.getFullYear() || dismissed.getMonth() !== now.getMonth();
}

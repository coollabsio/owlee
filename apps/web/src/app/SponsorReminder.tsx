import { useState } from "react";
import { Heart, X } from "reicon-react";
import { useAccess } from "@/lib/me";
import { shouldShowSponsorReminder } from "@/lib/sponsor-reminder";

const STORAGE_KEY = "owlee:sponsor_reminder_dismissed";
const SPONSOR_URL = "https://github.com/sponsors/coollabsio";
const OTHER_WAYS_URL = "https://coollabs.io/sponsorships?ref=owlee";

function readDismissedAt(): string | null {
  try {
    return localStorage.getItem(STORAGE_KEY);
  } catch {
    return null;
  }
}

/**
 * A card in the bottom corner asks installation admins to sponsor Owlee, once a month. Any choice (sponsor,
 * "Maybe next time", close) hides it until next month in this browser.
 */
export function SponsorReminder() {
  const { admin } = useAccess();
  const [open, setOpen] = useState(() => shouldShowSponsorReminder(readDismissedAt(), new Date()));
  if (!open || !admin) return null;

  const dismiss = () => {
    try {
      localStorage.setItem(STORAGE_KEY, String(Date.now()));
    } catch {
      // Private mode: the reminder only closes for this page load.
    }
    setOpen(false);
  };

  return (
    <section aria-label="Support Owlee" className="sponsor-reminder">
      <button type="button" className="icon-button modal-close" aria-label="Dismiss sponsor reminder" onClick={dismiss}>
        <X className="size-4" />
      </button>
      <div className="flex items-start gap-3 pr-7">
        <span className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-[color-mix(in_oklab,var(--ui-accent)_14%,transparent)] text-[var(--ui-accent-light)]">
          <Heart className="size-5" />
        </span>
        <div className="min-w-0">
          <h2 className="text-sm font-semibold">Enjoy Owlee? Support our work.</h2>
          <p className="mt-1 text-xs leading-5 text-[var(--ui-fg-dim)]">
            Owlee will be free forever. To support our work, please consider sponsoring us.
          </p>
        </div>
      </div>
      <div className="mt-4 flex items-center gap-2">
        <a href={SPONSOR_URL} target="_blank" rel="noopener noreferrer" onClick={dismiss} className="button button-highlighted is-sm">
          GitHub Sponsors
        </a>
        <a href={OTHER_WAYS_URL} target="_blank" rel="noopener noreferrer" onClick={dismiss} className="button is-sm">
          Other ways
        </a>
        <button
          type="button"
          onClick={dismiss}
          className="ml-auto px-1 text-xs font-medium whitespace-nowrap text-[var(--ui-fg-dim)] transition-colors hover:text-[var(--ui-fg)]"
        >
          Maybe next time
        </button>
      </div>
    </section>
  );
}

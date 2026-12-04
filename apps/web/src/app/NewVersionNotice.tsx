import { type CSSProperties, useEffect } from "react";
import { Toaster, toast } from "sonner";
// Sonner adds its CSS as a runtime <style> tag, which the CSP (`style-src 'self'`) blocks; vite.config.ts turns that off.
// This import bundles the same CSS into the stylesheet.
import "sonner/dist/styles.css";
import { Button } from "@/components/ui";

const CHECK_INTERVAL_MS = 5 * 60_000;

function showNewVersionToast() {
  toast("New version available", {
    id: "owlee-new-version",
    duration: Infinity,
    dismissible: false,
    action: (
      <Button size="sm" className="ml-auto" onClick={() => window.location.reload()}>
        Reload
      </Button>
    ),
  });
}

/**
 * Compares the running build with the deployed one (`/owlee-build.json`) every few minutes and when the tab becomes
 * visible again, and asks the user to reload once they differ. The running build is the `owlee-revision` meta tag that
 * `vite build` adds to `index.html`; the dev server has none.
 */
export function NewVersionNotice() {
  useEffect(() => {
    const revision = document.querySelector<HTMLMetaElement>('meta[name="owlee-revision"]')?.content;
    if (!revision) return;

    let found = false;
    const check = async () => {
      if (found || document.visibilityState !== "visible") return;
      try {
        const response = await fetch("/owlee-build.json", { cache: "no-store" });
        if (!response.ok) return;
        const deployed = (await response.json()) as { revision?: string };
        if (deployed.revision && deployed.revision !== revision) {
          found = true;
          showNewVersionToast();
        }
      } catch {
        // Offline or the server is restarting; the next check tries again.
      }
    };
    // A lazy chunk of the old build is gone after a deploy.
    const preloadError = () => {
      found = true;
      showNewVersionToast();
    };

    const interval = window.setInterval(check, CHECK_INTERVAL_MS);
    document.addEventListener("visibilitychange", check);
    window.addEventListener("vite:preloadError", preloadError);
    return () => {
      window.clearInterval(interval);
      document.removeEventListener("visibilitychange", check);
      window.removeEventListener("vite:preloadError", preloadError);
    };
  }, []);

  return (
    <Toaster
      position="bottom-right"
      style={
        {
          "--normal-bg": "var(--ui-menu-bg)",
          "--normal-text": "var(--ui-fg)",
          "--normal-border": "var(--ui-menu-border)",
        } as CSSProperties
      }
    />
  );
}

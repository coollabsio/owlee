import { useEffect, useState } from "react";
import { createPortal } from "react-dom";

type Tip = { text: string; left: number; top: number; above: boolean };

/* Coolify's icon tooltips: an icon-only button shows its aria-label on hover
   and keyboard focus, above the button unless the top of the window is too close. Close and dismiss buttons explain themselves. Mounted
   once, so pages only need a good aria-label. */
export function IconTooltips() {
  const [tip, setTip] = useState<Tip | null>(null);

  useEffect(() => {
    let current: HTMLElement | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;
    function show(event: Event) {
      const target = (event.target as Element | null)?.closest?.<HTMLElement>(".icon-button[aria-label]");
      if (!target || target === current) return;
      const text = target.getAttribute("aria-label") ?? "";
      if (/^(close|dismiss)/i.test(text) || target.getAttribute("aria-expanded") === "true") return;
      // Focus from a click shows nothing; keyboard focus shows at once, hover after 400ms (Orbit).
      if (event.type === "focusin" && !target.matches(":focus-visible")) return;
      current = target;
      clearTimeout(timer);
      setTip(null);
      timer = setTimeout(
        () => {
          if (current !== target || !target.isConnected) return;
          const rect = target.getBoundingClientRect();
          const above = rect.top - 40 >= 0;
          setTip({ text, left: rect.left + rect.width / 2, top: above ? rect.top - 4 : rect.bottom + 4, above });
        },
        event.type === "focusin" ? 0 : 400,
      );
    }
    function hide(event: Event) {
      if (!current) return;
      const next = (event as FocusEvent | PointerEvent).relatedTarget as Node | null;
      if (event.type !== "pointerdown" && event.type !== "scroll" && next && current.contains(next)) return;
      current = null;
      clearTimeout(timer);
      setTip(null);
    }
    document.addEventListener("pointerover", show);
    document.addEventListener("focusin", show);
    document.addEventListener("pointerout", hide);
    document.addEventListener("focusout", hide);
    document.addEventListener("pointerdown", hide);
    window.addEventListener("scroll", hide, true);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("pointerover", show);
      document.removeEventListener("focusin", show);
      document.removeEventListener("pointerout", hide);
      document.removeEventListener("focusout", hide);
      document.removeEventListener("pointerdown", hide);
      window.removeEventListener("scroll", hide, true);
    };
  }, []);

  if (!tip) return null;
  return createPortal(
    <div
      role="presentation"
      className="app-tooltip"
      style={{ left: tip.left, top: tip.top, transform: `translate(-50%, ${tip.above ? "-100%" : "0"})` }}
    >
      {tip.text}
    </div>,
    document.body,
  );
}

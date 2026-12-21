<script lang="ts">
  import type { Tip } from "./helpers.svelte";

  import Portal from "@/svelte/Portal.svelte";

  let tip = $state<Tip | null>(null);

  $effect(() => {
    let current = $state<HTMLElement | null>(null);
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
      tip = null;
      timer = setTimeout(
        () => {
          if (current !== target || !target.isConnected) return;
          const rect = target.getBoundingClientRect();
          const above = rect.top - 40 >= 0;
          tip = { text, left: rect.left + rect.width / 2, top: above ? rect.top - 4 : rect.bottom + 4, above };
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
      tip = null;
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
  });
</script>

{#if tip}
  <Portal>
    <div
      role="presentation"
      class="app-tooltip"
      style:left={tip.left + "px"}
      style:top={tip.top + "px"}
      style:transform={`translate(-50%, ${tip.above ? "-100%" : "0"})`}
    >
      {tip.text}
    </div>
  </Portal>
{/if}

<script lang="ts">
  import InfoCircle from "reicon-svelte/icons/InfoCircle";

  import Portal from "@/svelte/Portal.svelte";
  let { text }: { text: string } = $props();
  let button = $state<HTMLButtonElement | null>(null);
  let place = $state<{ left: number; top: number } | null>(null);

  function show() {
    if (!button) return;
    const rect = button.getBoundingClientRect();
    const width = Math.min(320, window.innerWidth - 16);
    place = {
      left: Math.max(8, Math.min(rect.left + rect.width / 2 - width / 2, window.innerWidth - width - 8)),
      top: rect.bottom + 6,
    };
  }
  $effect(() => {
    if (!place) return;
    const hide = () => (place = null);
    const onPointerDown = (event: PointerEvent) => {
      if (!button?.contains(event.target as Node)) hide();
    };
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key === "Escape") hide();
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    window.addEventListener("scroll", hide, true);
    window.addEventListener("resize", hide);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("scroll", hide, true);
      window.removeEventListener("resize", hide);
    };
  });
</script>

<button
  bind:this={button}
  type="button"
  class="info-tip"
  aria-label={text}
  aria-expanded={place !== null}
  onpointerenter={(event) => event.pointerType === "mouse" && show()}
  onpointerleave={(event) => event.pointerType === "mouse" && (place = null)}
  onfocus={(event) => event.currentTarget.matches(":focus-visible") && show()}
  onblur={() => (place = null)}
  onclick={(event) => {
    event.preventDefault();
    event.stopPropagation();
    if (!place) show();
  }}
>
  <InfoCircle class="size-3.5" aria-hidden="true"></InfoCircle>
</button>
{#if place}
  <Portal>
    <div
      role="presentation"
      class="app-tooltip info-tip-popup"
      style:left={place.left + "px"}
      style:top={place.top + "px"}
    >
      {text}
    </div>
  </Portal>
{/if}

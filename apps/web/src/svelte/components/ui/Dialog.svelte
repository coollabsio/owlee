<script lang="ts">
  import { cn } from "@/lib/utils";
  import type { Snippet } from "svelte";
  import type { Content } from "@/svelte/lib/shared.svelte";
  import { focusable } from "./helpers.svelte";
  import X from "reicon-svelte/icons/X";

  import ContentView from "@/svelte/ContentView.svelte";
  let {
    open,
    title,
    description,
    onClose,
    children,
    footer,
    wide,
    className,
  }: {
    open: boolean;
    title: string;
    description?: string;
    onClose: () => void;
    children?: Snippet;
    /** Actions on the right, below a divider. */
    footer?: Content;
    /** 64rem instead of 24rem. */
    wide?: boolean;
    className?: string;
  } = $props();
  let panel = $state<HTMLDivElement | null>(null);
  const titleId = $props.id();
  const close = () => onClose();
  $effect(() => {
    if (!open || !panel) return;
    const node = panel;
    const previous = document.activeElement as HTMLElement | null;
    (
      node.querySelector<HTMLElement>("[data-autofocus], input:not(:disabled), textarea:not(:disabled)") ?? node
    ).focus();
    function onKeyDown(event: globalThis.KeyboardEvent) {
      // An open Select inside the dialog handles its own Escape first.
      if (event.defaultPrevented) return;
      if (event.key === "Escape") {
        event.preventDefault();
        close();
        return;
      }
      if (event.key !== "Tab") return;
      const items = [...node.querySelectorAll<HTMLElement>(focusable)];
      if (items.length === 0) return;
      const first = items[0];
      const last = items[items.length - 1];
      if (event.shiftKey && (document.activeElement === first || document.activeElement === node)) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      } else if (!node.contains(document.activeElement)) {
        event.preventDefault();
        first.focus();
      }
    }
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      if (previous?.isConnected) previous.focus();
    };
  });
</script>

{#if open}
  <div class="modal-backdrop">
    <button type="button" class="absolute inset-0" tabindex={-1} aria-label="Close dialog" onclick={onClose}></button>
    <div
      bind:this={panel}
      tabindex={-1}
      class={cn("modal-panel outline-none", wide && "is-wide", className)}
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
    >
      <div class="modal-heading">
        <h2 id={titleId}><ContentView value={title} /></h2>
        {#if description}<p><ContentView value={description} /></p>
        {/if}
      </div>
      <button type="button" class="icon-button modal-close" onclick={onClose} aria-label="Close">
        <X class="size-4"></X>
      </button>
      {#if children}
        <div class="modal-body">{@render children?.()}</div>
      {/if}
      {#if footer}
        <div class="modal-footer">
          <ContentView value={footer} />
        </div>
      {/if}
    </div>
  </div>
{/if}

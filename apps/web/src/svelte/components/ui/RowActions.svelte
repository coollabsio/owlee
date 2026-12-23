<script lang="ts">
  import type { RowAction } from "./helpers.svelte";
  import MoreH from "reicon-svelte/icons/MoreH";
  import Trash9 from "reicon-svelte/icons/Trash9";
  import Button from "./Button.svelte";

  import Portal from "@/svelte/Portal.svelte";
  let { label, actions }: { label: string; actions: RowAction[] } = $props();
  let rect = $state<DOMRect | null>(null);

  let trigger = $state<HTMLButtonElement | null>(null);
  let panel = $state<HTMLDivElement | null>(null);
  $effect(() => {
    if (!rect) return;
    const close = (event: Event) => {
      if (
        event.type === "mousedown" &&
        (trigger?.contains(event.target as Node) || panel?.contains(event.target as Node))
      )
        return;
      rect = null;
    };
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key !== "Escape") return;
      event.preventDefault();
      rect = null;
      trigger?.focus();
    };
    panel?.querySelector<HTMLElement>("button")?.focus();
    document.addEventListener("mousedown", close);
    document.addEventListener("keydown", onKeyDown);
    window.addEventListener("resize", close);
    window.addEventListener("scroll", close, true);
    return () => {
      document.removeEventListener("mousedown", close);
      document.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("resize", close);
      window.removeEventListener("scroll", close, true);
    };
  });
  const action = $derived(actions[0]);
  function choose(action: RowAction) {
    rect = null;
    trigger?.focus();
    action.onSelect();
  }
  function onMenuKeyDown(event: KeyboardEvent) {
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    event.preventDefault();
    const items = [...(panel?.querySelectorAll<HTMLElement>("button:not(:disabled)") ?? [])];
    const index = items.indexOf(document.activeElement as HTMLElement);
    items[(index + (event.key === "ArrowDown" ? 1 : -1) + items.length) % items.length]?.focus();
  }
  const safe = $derived(actions.filter((action) => !action.danger));
  const danger = $derived(actions.filter((action) => action.danger));
  const width = 176;
</script>

{#snippet singleAction()}
  <Button size="sm" class="relative z-[2]" disabled={action.disabled} onclick={action.onSelect}>
    {action.label}
  </Button>
{/snippet}
{#snippet deleteAction()}
  <button
    type="button"
    class="icon-button is-danger relative z-[2]"
    aria-label={`${action.label} ${label}`}
    disabled={action.disabled}
    onclick={action.onSelect}
  >
    <Trash9 class="size-4"></Trash9>
  </button>
{/snippet}
{#if actions.length === 1}{#if action.danger}{@render deleteAction()}{:else}{@render singleAction()}{/if}
{:else if actions.length > 1}<button
    bind:this={trigger}
    type="button"
    class="icon-button relative z-[2]"
    aria-label={`Actions for ${label}`}
    aria-haspopup="menu"
    aria-expanded={Boolean(rect)}
    onclick={() => (rect = rect ? null : (trigger?.getBoundingClientRect() ?? null))}
  >
    <MoreH class="size-4"></MoreH>
  </button>
  {#if rect}
    <Portal>
      <div
        bind:this={panel}
        role="menu"
        tabindex={-1}
        aria-label={`Actions for ${label}`}
        class="listbox-panel row-actions-menu"
        style:width={width + "px"}
        style:left={Math.max(8, Math.min(rect.right - width, window.innerWidth - width - 8)) + "px"}
        style:top={window.innerHeight - rect.bottom > 200 ? rect.bottom + 4 + "px" : undefined}
        style:bottom={window.innerHeight - rect.bottom > 200 ? undefined : window.innerHeight - rect.top + 4 + "px"}
        onkeydown={onMenuKeyDown}
      >
        {#each safe as action}
          <button
            type="button"
            role="menuitem"
            class="listbox-option"
            disabled={action.disabled}
            onclick={() => choose(action)}
          >
            {action.label}
          </button>
        {/each}
        {#if safe.length > 0 && danger.length > 0}
          <div class="row-actions-divider" role="separator"></div>
        {/if}
        {#each danger as action}
          <button
            type="button"
            role="menuitem"
            class="listbox-option is-danger"
            disabled={action.disabled}
            onclick={() => choose(action)}
          >
            {action.label}
          </button>
        {/each}
      </div>
    </Portal>
  {/if}
{/if}

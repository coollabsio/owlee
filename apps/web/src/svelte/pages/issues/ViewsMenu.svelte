<script lang="ts">
  import { parseSavedViews } from "@/lib/saved-views";
  import type { SavedView } from "@/lib/saved-views";
  import { VIEWS_KEY } from "./helpers.svelte";
  import Check from "reicon-svelte/icons/Check";
  import ChevronDown from "reicon-svelte/icons/ChevronDown";
  import X from "reicon-svelte/icons/X";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";

  let { current, onApply }: { current: string; onApply: (query: string) => void } = $props();
  let open = $state(false);

  let name = $state("");

  let views = $state((() => parseSavedViews(localStorage.getItem(VIEWS_KEY)))());

  let root = $state<HTMLDivElement | null>(null);
  const active = $derived(views.find((view) => view.query === current));
  $effect(() => {
    if (!open) return;
    function onKey(event: KeyboardEvent) {
      if (event.key === "Escape") open = false;
    }
    function onPointer(event: PointerEvent) {
      if (!root?.contains(event.target as Node)) open = false;
    }
    document.addEventListener("keydown", onKey);
    document.addEventListener("pointerdown", onPointer);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("pointerdown", onPointer);
    };
  });
  function store(next: SavedView[]) {
    views = next;
    localStorage.setItem(VIEWS_KEY, JSON.stringify(next));
  }
  function save() {
    const trimmed = name.trim();
    if (!trimmed) return;
    store([...views.filter((view) => view.name !== trimmed), { name: trimmed, query: current }]);
    name = "";
  }
</script>

<div class="relative" bind:this={root}>
  <Button type="button" size="sm" aria-haspopup="true" aria-expanded={open} onclick={() => (open = !open)}>
    <span class="max-w-[10rem] truncate">{active ? active.name : "Views"}</span><ChevronDown
      class="ml-1 size-3.5 text-[var(--ui-fg-faint)]"
      aria-hidden="true"
    ></ChevronDown>
  </Button>
  {#if open}
    <div
      class="absolute right-0 z-20 mt-1 flex w-64 flex-col gap-px rounded-[10px] border border-[var(--ui-menu-border)] bg-[var(--ui-menu-bg)] p-1 shadow-[var(--ui-menu-shadow)]"
    >
      {#if views.length === 0}<p class="px-2 py-1.5 text-[0.75rem] text-[var(--ui-fg-faint)]">No saved views yet.</p>
      {/if}
      {#each views as view}
        <div class="flex items-center gap-1">
          <button
            type="button"
            class="listbox-option min-w-0 flex-1"
            onclick={() => {
              onApply(view.query);
              open = false;
            }}
          >
            <span class="truncate">{view.name}</span>{#if view === active}
              <Check class="size-3.5 shrink-0 text-[var(--ui-fg)]" aria-label="Active view"></Check>
            {/if}
          </button><button
            type="button"
            class="icon-button size-7 shrink-0"
            aria-label={`Delete view ${view.name}`}
            onclick={() => store(views.filter((item) => item !== view))}
          >
            <X class="size-3.5"></X>
          </button>
        </div>
      {/each}
      <form
        class="mt-1 flex flex-col gap-2 border-t border-[var(--ui-divider)] p-1 pt-2"
        onsubmit={(event) => {
          event.preventDefault();
          save();
        }}
      >
        <Input
          placeholder="Name this view"
          aria-label="View name"
          value={name}
          oninput={(event) => (name = event.currentTarget.value)}
        /><Button variant="highlighted" size="sm" type="submit" disabled={!name.trim()}>Save current view</Button>
      </form>
    </div>
  {/if}
</div>

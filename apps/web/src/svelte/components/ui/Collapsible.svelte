<script lang="ts">
  import { untrack } from "svelte";
  import { cn } from "@/lib/utils";
  import type { Snippet } from "svelte";
  import type { Content } from "@/svelte/lib/shared.svelte";
  import ChevronDown from "reicon-svelte/icons/ChevronDown";
  import ContentView from "@/svelte/ContentView.svelte";
  let {
    title,
    defaultOpen = false,
    open: controlledOpen,
    onOpenChange,
    children,
    className,
  }: {
    title: Content;
    defaultOpen?: boolean;
    open?: boolean;
    onOpenChange?: (open: boolean) => void;
    children: Snippet;
    className?: string;
  } = $props();
  let localOpen = $state(untrack(() => defaultOpen));

  const open = $derived(controlledOpen ?? localOpen);
  const setOpen = (next: boolean) => {
    localOpen = next;
    onOpenChange?.(next);
  };
  const id = $props.id();
</script>

<div class={cn("rounded-lg border border-[var(--ui-card-border)]", className)}>
  <button
    type="button"
    class="flex w-full items-center justify-between gap-2 rounded-lg px-3 py-2.5 text-left text-[0.8125rem] font-medium text-[var(--ui-fg-dim)] transition-colors hover:bg-[var(--ui-card-bg)] hover:text-[var(--ui-fg)]"
    aria-expanded={open}
    aria-controls={id}
    onclick={() => setOpen(!open)}
  >
    <ContentView value={title} /><ChevronDown
      class={cn("size-3.5 shrink-0 transition-transform duration-200", open && "rotate-180")}
      aria-hidden="true"
    ></ChevronDown>
  </button>
  <div
    {id}
    inert={!open}
    class={cn(
      "grid transition-[grid-template-rows] duration-200 ease-[var(--ui-ease-out)] motion-reduce:transition-none",
      open ? "grid-rows-[1fr]" : "grid-rows-[0fr]",
    )}
  >
    <div class="min-h-0 overflow-hidden">
      <div class="border-t border-[var(--ui-card-border)] p-3">{@render children?.()}</div>
    </div>
  </div>
</div>

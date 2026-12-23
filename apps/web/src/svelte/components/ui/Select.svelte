<script lang="ts" generics="T extends string">
  import { cn } from "@/lib/utils";
  import type { SelectOption } from "./helpers.svelte";
  import Check from "reicon-svelte/icons/Check";
  import ChevronDown from "reicon-svelte/icons/ChevronDown";

  import Portal from "@/svelte/Portal.svelte";
  let {
    value,
    options,
    onChange,
    placeholder = "Choose",
    className,
    disabled,
    "aria-label": ariaLabel,
  }: {
    value: T;
    options: SelectOption<T>[];
    onChange: (value: T) => void;
    placeholder?: string;
    className?: string;
    disabled?: boolean;
    "aria-label"?: string;
  } = $props();
  let open = $state(false);

  let active = $state(0);

  let rect = $state<DOMRect | null>(null);

  let trigger = $state<HTMLButtonElement | null>(null);
  let panel = $state<HTMLDivElement | null>(null);
  const listId = $props.id();
  const selected = $derived(options.find((option) => option.value === value));
  function show() {
    if (disabled || !trigger) return;
    rect = trigger.getBoundingClientRect();
    active = Math.max(
      0,
      options.findIndex((option) => option.value === value),
    );
    open = true;
  }
  function choose(option: SelectOption<T>) {
    onChange(option.value);
    open = false;
    trigger?.focus();
  }
  $effect(() => {
    if (!open) return;
    const close = (event: Event) => {
      if (
        event.type === "mousedown" &&
        (trigger?.contains(event.target as Node) || panel?.contains(event.target as Node))
      )
        return;
      if (event.type === "scroll" && panel?.contains(event.target as Node)) return;
      open = false;
    };
    document.addEventListener("mousedown", close);
    window.addEventListener("resize", close);
    window.addEventListener("scroll", close, true);
    return () => {
      document.removeEventListener("mousedown", close);
      window.removeEventListener("resize", close);
      window.removeEventListener("scroll", close, true);
    };
  });
  function onKeyDown(event: KeyboardEvent) {
    if (!open) {
      if (["ArrowDown", "ArrowUp", "Enter", " "].includes(event.key)) {
        event.preventDefault();
        show();
      }
      return;
    }
    if (event.key === "Escape" || event.key === "Tab") open = false;
    else if (event.key === "ArrowDown") active = Math.min(options.length - 1, active + 1);
    else if (event.key === "ArrowUp") active = Math.max(0, active - 1);
    else if ((event.key === "Enter" || event.key === " ") && options[active]) choose(options[active]);
    else return;
    event.preventDefault();
  }
  const below = $derived(rect ? window.innerHeight - rect.bottom > 280 || rect.top < 280 : true);
</script>

<button
  bind:this={trigger}
  type="button"
  class={cn("input select-trigger", className)}
  {disabled}
  aria-haspopup="listbox"
  aria-expanded={open}
  aria-controls={open ? listId : undefined}
  aria-label={ariaLabel}
  onclick={() => (open ? (open = false) : show())}
  onkeydown={onKeyDown}
>
  <span class={cn("truncate", !selected && "text-[var(--ui-fg-faint)]")}>
    {selected?.label ?? placeholder}
  </span><ChevronDown class="size-4 shrink-0 text-[var(--ui-fg-faint)]" aria-hidden="true"></ChevronDown>
</button>
{#if open && rect}
  <Portal>
    <div
      bind:this={panel}
      id={listId}
      role="listbox"
      class="listbox-panel"
      style:left={rect.left + "px"}
      style:min-width={rect.width + "px"}
      style:transform-origin={below ? "top" : "bottom"}
      style:top={below ? rect.bottom + 4 + "px" : undefined}
      style:bottom={below ? undefined : window.innerHeight - rect.top + 4 + "px"}
    >
      {#each options as option, index}
        <button
          type="button"
          role="option"
          aria-selected={option.value === value}
          class={cn("listbox-option", index === active && "is-active")}
          onmouseenter={() => (active = index)}
          onclick={() => choose(option)}
        >
          <span class="truncate">{option.label}</span>{#if option.value === value}
            <Check class="size-3.5 shrink-0 text-[var(--ui-fg)]" aria-hidden="true"></Check>
          {/if}
        </button>
      {/each}
    </div>
  </Portal>
{/if}

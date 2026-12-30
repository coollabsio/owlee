<script lang="ts">
  import { untrack } from "svelte";
  import type { Appearance, CustomTheme } from "@/lib/appearance";
  import {
    accentTextOn,
    customThemePresets,
    defaultCustomColors,
    parseCustomTheme,
    readableTextOn,
    serializeCustomTheme,
    setAppearance,
  } from "@/lib/appearance";
  import { cn } from "@/lib/utils";
  import { colorFields } from "./helpers.svelte";
  import Activity from "reicon-svelte/icons/Activity";
  import Global from "reicon-svelte/icons/Global";
  import Home from "reicon-svelte/icons/Home";
  import Button from "@/svelte/components/ui/Button.svelte";
  import CopyButton from "@/svelte/components/ui/CopyButton.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Swatch from "./Swatch.svelte";
  let { appearance, onClose }: { appearance: Appearance; onClose: () => void } = $props();
  let draft = $state<CustomTheme | null>(
    untrack(() => (appearance.theme === "custom" ? appearance.customTheme : null)),
  );

  let code = $state<string | null>(null);

  const colors = $derived(draft ?? defaultCustomColors);
  const shareCode = $derived(serializeCustomTheme(colors));
  const codeInvalid = $derived(code !== null && code.trim() !== "" && !parseCustomTheme(code));
  const onSidebar = $derived(readableTextOn(colors.sidebar));
  const onPage = $derived(readableTextOn(colors.background));
  const card = $derived({
    background: `color-mix(in oklab, ${onPage} 4%, ${colors.background})`,
    borderColor: `color-mix(in oklab, ${onPage} 14%, ${colors.background})`,
  });
  function setColor(key: keyof CustomTheme, value: string) {
    const theme = parseCustomTheme(serializeCustomTheme({ ...colors, [key]: value }));
    if (theme) draft = theme;
  }
  function save() {
    if (draft) setAppearance({ theme: "custom", customTheme: draft });
    else setAppearance({ theme: "dark" });
    onClose();
  }
</script>

<Dialog
  open
  wide
  title="Custom theme"
  description="Colors of Owlee in this browser. Text stays readable on every color."
  {onClose}
>
  <div class="grid gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)]">
    <div>
      <div class="mb-2 text-xs font-medium text-[var(--ui-fg-faint)]">Presets</div>
      <div class="grid grid-cols-2 gap-3 sm:grid-cols-3">
        {#each customThemePresets as preset}{const pressed =
            $derived(preset.theme === null || draft === null
              ? preset.theme === draft
              : serializeCustomTheme(preset.theme) === serializeCustomTheme(draft))}<button
            type="button"
            aria-pressed={pressed}
            class="preset-button"
            onclick={() => {
              draft = preset.theme && { ...preset.theme };
              code = null;
            }}
          >
            <Swatch
              theme={preset.theme ?? preset.swatch!}
              className={cn("h-14 w-full", pressed && "is-pressed")}
            /><span class="truncate text-xs text-[var(--ui-fg-dim)]">{preset.name}</span>
          </button>
        {/each}
      </div>
    </div>
    <div class="flex min-w-0 flex-col gap-5">
      <div class="flex h-48 overflow-hidden rounded-lg border border-[var(--ui-divider)] text-xs" aria-hidden="true">
        <div class="flex w-2/5 flex-col gap-0.5 p-2.5" style:background={colors.sidebar} style:color={onSidebar}>
          <div class="mb-2 px-2 text-sm font-semibold">Owlee</div>
          <div class="flex items-center gap-2 rounded-md px-2 py-1.5 opacity-75">
            <Home class="size-3.5"></Home> Home
          </div>
          <div
            class="flex items-center gap-2 rounded-md px-2 py-1.5 font-medium"
            style:background={colors.selected}
            style:color={readableTextOn(colors.selected)}
          >
            <Activity class="size-3.5"></Activity> Monitors
          </div>
          <div class="flex items-center gap-2 rounded-md px-2 py-1.5 opacity-75">
            <Global class="size-3.5"></Global> Status pages<span
              class="ml-auto rounded-full px-1.5 text-[0.625rem] font-semibold"
              style:background={colors.accent}
              style:color={accentTextOn(colors.accent)}
            >
              3
            </span>
          </div>
        </div>
        <div class="flex min-w-0 flex-1 flex-col gap-2 p-3" style:background={colors.background} style:color={onPage}>
          <div class="flex items-center justify-between gap-2">
            <span class="text-sm font-semibold">Monitors</span><span
              class="rounded-md px-2 py-1 text-[0.6875rem] font-medium"
              style:background={colors.accent}
              style:color={accentTextOn(colors.accent)}
            >
              + New
            </span>
          </div>
          <div class="rounded-md border p-2.5" style:background={card.background} style:border-color={card.borderColor}>
            <div class="font-medium">API</div>
            <div class="mt-0.5 opacity-60">Operational</div>
          </div>
          <div class="rounded-md border p-2.5" style:background={card.background} style:border-color={card.borderColor}>
            <div class="font-medium">Website</div>
            <div class="mt-0.5 opacity-60">Operational</div>
          </div>
        </div>
      </div>
      <div>
        <div class="mb-2 text-xs font-medium text-[var(--ui-fg-faint)]">Colors</div>
        <div class="flex flex-col gap-2.5">
          {#each colorFields as field}
            <div class="flex items-center gap-3">
              <label
                class="relative size-9 shrink-0 cursor-pointer overflow-hidden rounded-md border border-black/10 shadow-sm dark:border-white/15"
              >
                <span class="absolute inset-0" style:background={colors[field.key]}></span><input
                  type="color"
                  autocomplete="off"
                  value={colors[field.key]}
                  oninput={(event) => setColor(field.key, event.currentTarget.value)}
                  aria-label={`${field.label} color`}
                  class="absolute inset-0 h-full w-full cursor-pointer opacity-0"
                />
              </label>
              <div class="min-w-0 flex-1">
                <div class="text-sm font-medium text-[var(--ui-fg)]">{field.label}</div>
                <div class="truncate text-xs text-[var(--ui-fg-faint)]">{field.description}</div>
              </div>
              <div class="w-28 shrink-0">
                {#key colors[field.key]}<Input
                    defaultValue={colors[field.key]}
                    maxlength={7}
                    spellcheck={false}
                    autocomplete="off"
                    aria-label={`${field.label} hex color`}
                    class="font-mono text-sm"
                    onblur={(event) => setColor(field.key, event.currentTarget.value)}
                    onkeydown={(event) => event.key === "Enter" && setColor(field.key, event.currentTarget.value)}
                  />{/key}
              </div>
            </div>
          {/each}
        </div>
      </div>
      <div>
        <label for="custom-theme-share-code" class="mb-2 block text-xs font-medium text-[var(--ui-fg-faint)]">
          Share code
        </label>
        <div class="relative">
          <Input
            id="custom-theme-share-code"
            value={code ?? shareCode}
            spellcheck={false}
            autocomplete="off"
            aria-invalid={codeInvalid}
            class={cn("pr-9 font-mono text-sm", codeInvalid && "border-[var(--ui-error)]")}
            oninput={(event) => {
              code = event.currentTarget.value;
              const theme = parseCustomTheme(event.currentTarget.value);
              if (theme) draft = theme;
            }}
            onblur={() => (code = null)}
          /><CopyButton text={shareCode} label="Copy share code" />
        </div>
        <p class={cn("mt-1.5 text-xs", codeInvalid ? "text-[var(--ui-error)]" : "text-[var(--ui-fg-faint)]")}>
          {codeInvalid
            ? "Enter four hex colors, separated by commas."
            : "Paste a code that someone shared, or copy yours."}
        </p>
      </div>
    </div>
  </div>
  {#snippet footer()}
    <Button type="button" onclick={onClose}>Cancel</Button><Button type="button" variant="highlighted" onclick={save}>
      Save theme
    </Button>
  {/snippet}
</Dialog>

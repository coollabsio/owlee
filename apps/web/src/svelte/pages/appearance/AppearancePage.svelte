<script lang="ts">
  import { defaultCustomColors, setAppearance } from "@/lib/appearance";
  import { useAppearance } from "@/svelte/lib/shared.svelte";
  import { chooseInterface, currentInterface, interfaceNote, interfaceOptions, issuesUrl } from "@/lib/interface";
  import { cn } from "@/lib/utils";
  import Activity from "reicon-svelte/icons/Activity";
  import ChartLine from "reicon-svelte/icons/ChartLine";
  import Global from "reicon-svelte/icons/Global";
  import Home from "reicon-svelte/icons/Home";
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Choice from "./Choice.svelte";
  import ChoiceGrid from "./ChoiceGrid.svelte";
  import Swatch from "./Swatch.svelte";
  import CustomThemeDialog from "./CustomThemeDialog.svelte";

  const appearance = $derived(useAppearance());
  let dialogOpen = $state(false);
</script>

<SettingsView title="Appearance">
  <LayerCard title="Color theme" info="Choose the color scheme used in this browser.">
    <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
      {#each [["light", "Light", "Bright surfaces and dark text.", "bg-white"], ["system", "System", "Follow your operating system.", "bg-gradient-to-r from-white via-neutral-400 to-[#050505]"], ["dark", "Dark", "Dark surfaces and soft contrast.", "bg-[#181818]"]] as const as [value, label, description, preview]}
        {#snippet themePreview()}
            <div class={cn("flex h-full items-center justify-center", preview)}>
              <div
                class="h-8 w-20 rounded-md border border-black/10 bg-neutral-100/80 shadow-sm dark:border-white/10 dark:bg-black/20"
              ></div>
            </div>
          {/snippet}{#key value}<Choice
              {label}
              {description}
              selected={appearance.theme === value}
              onSelect={() => setAppearance({ theme: value })}
              preview={themePreview}
            />{/key}
      {/each}
      <Choice
        label="Custom"
        description="Pick a preset or your own colors."
        selected={appearance.theme === "custom"}
        onSelect={() => (dialogOpen = true)}
      >
        {#snippet preview()}
          <div class="flex h-full items-center justify-center bg-neutral-100 dark:bg-black/20">
            <Swatch theme={appearance.customTheme ?? defaultCustomColors} className="h-12 w-24" />
          </div>
        {/snippet}
      </Choice>
    </div>
  </LayerCard><LayerCard title="Page width" info="Choose how content uses the available browser width.">
    <ChoiceGrid
      value={appearance.pageWidth}
      onChange={(pageWidth) => setAppearance({ pageWidth })}
      options={[
        { value: "full", label: "Full width", description: "Use all available space for page content." },
        { value: "centered", label: "Centered", description: "Keep content centered at a comfortable maximum width." },
      ]}
    >
      {#snippet preview(value: string)}
        <div class="flex h-full items-center px-4">
          <div
            class="flex h-11 w-full gap-1.5 rounded-md border border-neutral-300 bg-white p-1.5 dark:border-white/15 dark:bg-[#181818]"
          >
            <div class="w-3 shrink-0 rounded-sm bg-neutral-200 dark:bg-white/10"></div>
            <div
              class={cn(
                "h-full rounded-sm bg-neutral-200 dark:bg-white/10",
                value === "full" ? "w-full" : "mx-auto w-2/3",
              )}
            ></div>
          </div>
        </div>
      {/snippet}
    </ChoiceGrid>
  </LayerCard><LayerCard title="Navigation style" info="Choose how the sidebar and the content sit on the page.">
    <ChoiceGrid
      value={appearance.navStyle}
      onChange={(navStyle) => setAppearance({ navStyle })}
      options={[
        { value: "default", label: "Default", description: "The sidebar and the content run edge to edge." },
        {
          value: "floating",
          label: "Floating",
          description: "Framed panels float on a dotted backdrop. Only on wide screens.",
        },
      ]}
    >
      {#snippet preview(value: string)}{const floating = $derived(value === "floating")}{const frame =
          $derived("rounded-lg border border-neutral-200 dark:border-white/[0.08]")}
        <div class={cn("flex h-full", floating && "gap-1.5 p-1.5")}>
          <div
            class={cn(
              "flex flex-col items-center gap-1.5 bg-white px-2 py-2 dark:bg-white/[0.04]",
              floating ? frame : "border-r border-neutral-200 dark:border-white/[0.07]",
            )}
          >
            {#each [Activity, Global] as Icon}<span
                class="flex size-6 items-center justify-center rounded-md border border-neutral-200 bg-neutral-50 text-neutral-500 dark:border-white/[0.08] dark:bg-white/[0.04] dark:text-[var(--ui-fg-dim)]"
              >
                <Icon class="size-3.5"></Icon>
              </span>{/each}
          </div>
          <div
            class={cn(
              "h-5 flex-1 bg-white dark:bg-white/[0.04]",
              floating ? frame : "border-b border-neutral-200 dark:border-white/[0.07]",
            )}
          ></div>
        </div>
      {/snippet}
    </ChoiceGrid>
  </LayerCard><LayerCard title="Style" info="Choose how buttons and sidebar items look.">
    <ChoiceGrid
      value={appearance.navItems}
      onChange={(navItems) => setAppearance({ navItems })}
      options={[
        {
          value: "3d",
          label: "3D",
          description: "Buttons and sidebar icons sit on a raised edge that lifts on hover.",
        },
        {
          value: "flat",
          label: "Flat",
          description: "No raised edges. Sidebar items are plain rows with a highlight for the current page.",
        },
      ]}
    >
      {#snippet preview(value: string)}
        <div class="flex h-full flex-col justify-center gap-1.5 px-4">
          {#each [Home, ChartLine] as Icon, index}
            <div
              class={cn(
                "flex items-center gap-2 rounded-md text-neutral-500 dark:text-[var(--ui-fg-dim)]",
                value === "flat" && "px-1.5 py-1",
                value === "flat" && index === 0 && "bg-neutral-200/70 dark:bg-white/[0.08]",
              )}
            >
              <span
                class={cn(
                  "flex items-center justify-center",
                  value === "3d" &&
                    "size-6 rounded-md border border-neutral-200 bg-white shadow-[0_2px_0_rgb(0_0_0/0.22)] dark:border-white/[0.09] dark:bg-white/[0.04] dark:shadow-[0_2px_0_rgb(255_255_255/0.08)]",
                )}
              >
                <Icon class="size-3.5"></Icon>
              </span><span class="h-1.5 w-16 rounded-full bg-neutral-200 dark:bg-white/10"></span>
            </div>
          {/each}
        </div>
      {/snippet}
    </ChoiceGrid>
  </LayerCard><LayerCard
    title="UI scale"
    info="Make text and controls smaller to fit more on the screen. Screens narrower than 768px stay at 100%."
  >
    <ChoiceGrid
      value={appearance.uiScale}
      onChange={(uiScale) => setAppearance({ uiScale })}
      options={[
        { value: "100", label: "100%", description: "The default size." },
        { value: "90", label: "90%", description: "A bit more on each screen." },
        { value: "80", label: "80%", description: "The most on each screen." },
      ]}
    >
      {#snippet preview(value: string)}
        <div
          class="flex h-full items-center justify-center font-medium text-[var(--ui-fg)]"
          style:font-size={`${Number(value) * 0.24}px`}
        >
          Aa
        </div>
      {/snippet}
    </ChoiceGrid>
  </LayerCard><LayerCard title="Chart times" info="Choose which times chart tooltips show.">
    <ChoiceGrid
      value={appearance.chartTimes}
      onChange={(chartTimes) => setAppearance({ chartTimes })}
      options={[
        { value: "local", label: "Your time", description: "Show the time in the time zone of this browser." },
        {
          value: "utc",
          label: "Your time and UTC",
          description: "Also show the UTC time. Use it to compare with server logs.",
        },
      ]}
    >
      {#snippet preview(value: string)}
        <div class="flex h-full items-center justify-center px-4">
          <div
            class="rounded-md border border-neutral-300 bg-white px-2.5 py-1.5 text-[0.6875rem] leading-4 dark:border-white/15 dark:bg-[#181818]"
          >
            <div class="text-[var(--ui-fg)]">Latency: <span class="font-semibold">42 ms</span></div>
            {#each value === "utc" ? ["Your time: Oct 24, 12:30:33 GMT+2", "UTC: Oct 24, 10:30:33 UTC"] : ["Oct 24, 12:30:33"] as line}
              <div class="text-[var(--ui-fg-faint)]">
                {line}
              </div>
            {/each}
          </div>
        </div>
      {/snippet}
    </ChoiceGrid>
  </LayerCard>
  <LayerCard title="Interface" info="Choose the interface of Owlee in this browser.">
    <ChoiceGrid value={currentInterface()} onChange={chooseInterface} options={interfaceOptions}>
      {#snippet preview(value: string)}
        <div class="flex h-full items-center justify-center gap-2 text-sm font-semibold text-[var(--ui-fg)]">
          {value === "svelte" ? "Svelte" : "React"}
          {#if value === "svelte"}<span class="alpha-badge">Alpha</span>{/if}
        </div>
      {/snippet}
    </ChoiceGrid>
    <p class="mt-3 text-xs leading-5 text-[var(--ui-fg-faint)]">
      {interfaceNote}
      <a class="row-link" href={issuesUrl} target="_blank" rel="noopener noreferrer">Report problems on GitHub</a>.
    </p>
  </LayerCard>
  {#if dialogOpen}
    <CustomThemeDialog {appearance} onClose={() => (dialogOpen = false)} />
  {/if}
</SettingsView>

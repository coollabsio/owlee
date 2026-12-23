<script lang="ts">
  import { useCopy } from "@/svelte/components/ui/helpers.svelte";
  import type { ErrorApp } from "@/lib/api";
  import { guideFor, isPlatformId, platformGuides, platformIds } from "@/lib/platform-guides";
  import type { PlatformId } from "@/lib/platform-guides";
  import { cn } from "@/lib/utils";
  import { untrack } from "svelte";
  import { route } from "@/svelte/lib/router.svelte";
  import { agentPrompt, UPLOAD_STEP, curlTest } from "./helpers.svelte";
  import ChevronDown from "reicon-svelte/icons/ChevronDown";
  import CodeBlock from "@/svelte/components/setup-guide/CodeBlock.svelte";
  import GuideStep from "@/svelte/components/setup-guide/GuideStep.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import SourceMapStep from "./SourceMapStep.svelte";
  let { app, open, onToggle }: { app: ErrorApp; open: boolean; onToggle?: () => void } = $props();
  let platform = $state<PlatformId>(untrack(() => (isPlatformId(app.platform) ? app.platform : "other")));
  function setPlatform(next: typeof platform) {
    platform = next;
  }
  const guide = $derived(guideFor(platform));
  const { hash } = $derived(route);
  $effect(() => {
    if (hash !== `#${UPLOAD_STEP}`) return;
    untrack(() => {
      if (!guideFor(platform).sourceMaps) platform = "javascript";
    });
  });
  const clipboard = useCopy();
  const { copy } = clipboard;
  const copied = $derived(clipboard.copied);
</script>

{#snippet heading()}
  <div class="min-w-0 py-0.5">
    <h2>Set up the SDK</h2>
    {#if open}<p>
        {`Three steps for ${guide.label}${guide.sourceMaps ? ", and an optional fourth" : ""}. Full reference in the official docs.`}
      </p>
    {/if}
  </div>
{/snippet}
<section class="layer-card">
  <header class={open ? undefined : "!pb-1"}>
    {#if onToggle}
      <button type="button" class="flex items-start gap-1.5 text-left" onclick={onToggle} aria-expanded={open}>
        <ChevronDown
          class={cn("mt-1.5 size-3.5 shrink-0 text-[var(--ui-fg-faint)] transition-transform", !open && "-rotate-90")}
          aria-hidden="true"
        ></ChevronDown>{@render heading()}
      </button>
    {:else}{@render heading()}{/if}
    {#if open}
      <div class="flex flex-wrap items-center gap-2">
        <div class="w-44">
          <Select
            aria-label="Platform"
            value={platform}
            onChange={setPlatform}
            options={platformIds.map((id) => ({ value: id, label: platformGuides[id].label }))}
          />
        </div>
        <Button onclick={() => void copy(agentPrompt(app, guide))}>{copied ? "Copied" : "Copy AI prompt"}</Button><a
          class="button"
          href={guide.docs}
          target="_blank"
          rel="noreferrer"
        >
          Docs
        </a>
      </div>
    {/if}
  </header>
  {#if open}
    <div class="layer-card-body">
      <ol class="flex flex-col gap-6">
        <GuideStep number={1} title={`Install ${guide.sdk}`}><CodeBlock {...guide.install} /></GuideStep><GuideStep
          number={2}
          title="Configure it with your DSN"
        >
          {#each guide.configure(app.dsn) as block}{#key block.code}<CodeBlock {...block} />{/key}{/each}
        </GuideStep><GuideStep number={3} title="Send a test error">
          {#if guide.test}
            <CodeBlock {...guide.test} />
          {/if}
          <CodeBlock
            file={guide.test ? "No SDK at hand? Send one with curl" : "Send one with curl"}
            code={curlTest(app)}
          />
        </GuideStep>
        {#if guide.sourceMaps}
          <SourceMapStep {app} />
        {/if}
      </ol>
    </div>
  {/if}
</section>

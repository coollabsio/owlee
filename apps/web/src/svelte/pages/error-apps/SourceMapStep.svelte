<script lang="ts">
  import type { ErrorApp } from "@/lib/api";
  import type { SourceMapTool } from "@/lib/platform-guides";
  import { sourceMapUploads } from "@/lib/platform-guides";
  import { route } from "@/svelte/lib/router.svelte";
  import { UPLOAD_STEP, SOURCE_MAP_TOOLS, publicBase } from "./helpers.svelte";
  import CodeBlock from "@/svelte/components/setup-guide/CodeBlock.svelte";
  import GuideStep from "@/svelte/components/setup-guide/GuideStep.svelte";
  import Segmented from "@/svelte/components/ui/Segmented.svelte";

  let { app }: { app: ErrorApp } = $props();
  let tool = $state<SourceMapTool>("vite");
  function setTool(next: typeof tool) {
    tool = next;
  }
  const { hash } = $derived(route);
  $effect(() => {
    if (hash === `#${UPLOAD_STEP}`)
      document.getElementById(UPLOAD_STEP)?.scrollIntoView({ behavior: "smooth", block: "start" });
  });
</script>

<GuideStep id={UPLOAD_STEP} number={4} title="Upload source maps (optional)">
  <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
    Minified stack traces are hard to read. Upload your source maps at each build, and Owlee shows the original files
    and lines. You need a token with Source maps write access.{" "}<a
      data-route
      class="text-[var(--ui-accent-light)]"
      href="/settings/api?scope=sourcemaps:write"
    >
      Create a token
    </a>
  </p>
  <div><Segmented aria-label="Upload tool" value={tool} options={SOURCE_MAP_TOOLS} onChange={setTool} /></div>
  {#each sourceMapUploads(publicBase(app), app.slug)[tool] as block}{#key block.code}<CodeBlock
        {...block}
      />{/key}{/each}
  <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
    {tool === "vite"
      ? 'Set OWLEE_SOURCEMAPS_TOKEN in your build environment. With sourcemap "hidden", browsers do not load the maps.'
      : "Run these commands where the build has written ./dist."}{" "}After the upload, delete the .map files from the
    deploy output, so they are not public.
  </p>
</GuideStep>

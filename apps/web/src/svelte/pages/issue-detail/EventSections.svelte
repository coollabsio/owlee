<script lang="ts">
  import type { NormalizedEvent } from "@/lib/api";
  import { fullTime } from "@/lib/utils";
  import type { SectionKey } from "./helpers.svelte";
  import { stackText } from "./helpers.svelte";
  import ProcessingErrors from "@/svelte/components/event-view/ProcessingErrors.svelte";
  import StackFrames from "@/svelte/components/event-view/StackFrames.svelte";
  import Badge from "@/svelte/components/issue-badge/Badge.svelte";
  import CopyButton from "./CopyButton.svelte";
  import Highlights from "./Highlights.svelte";
  import ContextBlock from "./ContextBlock.svelte";
  import Section from "./Section.svelte";
  let {
    event,
    appId,
    open,
    toggle,
    inAppOnly,
    onInAppOnly,
  }: {
    event: NormalizedEvent;
    appId: string;
    open: Record<SectionKey, boolean>;
    toggle: (key: SectionKey) => () => void;
    inAppOnly: boolean;
    onInAppOnly: (value: boolean) => void;
  } = $props();
</script>

{#snippet sectionActions()}<label class="flex items-center gap-1.5 text-[0.75rem] text-[var(--ui-fg-faint)]">
    <input type="checkbox" checked={inAppOnly} oninput={(input) => onInAppOnly(input.currentTarget.checked)} />In-app
    only
  </label><CopyButton text={stackText(event.exceptions)} label="Copy as text" />
{/snippet}
<Section
  id="stack"
  title="Stack trace"
  open={open.stack}
  onToggle={toggle("stack")}
  flush
  actions={event.exceptions.length > 0 ? sectionActions : undefined}
>
  <ProcessingErrors errors={event.processingErrors} {appId} />
  {#if event.exceptions.length === 0}<p class="p-4 text-[0.8125rem] text-[var(--ui-fg-faint)]">
      {event.message || "No exception payload."}
    </p>
  {:else}{#each event.exceptions as exception, exceptionIndex}
      <div class={exceptionIndex > 0 ? "border-t border-[var(--ui-divider)]" : undefined}>
        <div class="flex flex-wrap items-center gap-2 px-4 py-3 text-[0.8125rem]">
          <span class="font-medium text-[var(--ui-fg)]">{exception.type || "Error"}</span>{#if exception.value}<span
              class="text-[var(--ui-fg-dim)]"
            >
              {exception.value}
            </span>{/if}
          {#if exception.handled === false}
            <Badge tone="fatal">Unhandled</Badge>
          {/if}
          {#if exception.handled === true}
            <Badge tone="info">Handled</Badge>
          {/if}
        </div>
        <StackFrames frames={exception.frames} inAppOnly={inAppOnly && exception.frames.some((frame) => frame.inApp)} />
      </div>
    {/each}
  {/if}
</Section><Section id="highlights" title="Highlights" open={open.highlights} onToggle={toggle("highlights")}>
  <Highlights {event} />
</Section><Section id="breadcrumbs" title="Breadcrumbs" open={open.breadcrumbs} onToggle={toggle("breadcrumbs")}>
  {#if event.breadcrumbs.length === 0}<p class="text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
      No breadcrumbs on this event.
    </p>
  {:else}<ol class="flex flex-col gap-3">
      {#each event.breadcrumbs as crumb}
        <li class="border-l-2 border-[var(--ui-divider)] pl-3 text-[0.8125rem] text-[var(--ui-fg)]">
          <div class="text-[0.75rem] text-[var(--ui-fg-faint)]">
            {crumb.category || crumb.type || "default"}{crumb.timestamp ? ` · ${fullTime(crumb.timestamp)}` : ""}
          </div>
          <div>{crumb.message}</div>
        </li>
      {/each}
    </ol>{/if}
</Section><Section id="tags" title="Tags" open={open.tags} onToggle={toggle("tags")}>
  {#if event.tags.length === 0}<p class="text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">No tags.</p>
  {:else}<dl class="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1.5 text-[0.8125rem]">
      {#each event.tags as tag}
        <div class="contents">
          <dt class="text-[var(--ui-fg-faint)]">{tag.key}</dt>
          <dd class="break-all text-[var(--ui-fg)]">{tag.value}</dd>
        </div>
      {/each}
    </dl>{/if}
</Section><Section id="context" title="Context" open={open.context} onToggle={toggle("context")}>
  <ContextBlock {event} />
</Section><Section id="raw" title="Raw JSON" open={open.raw} onToggle={toggle("raw")}>
  <pre
    class="max-h-96 overflow-auto rounded-lg border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] p-3 font-mono text-[0.75rem] leading-5 text-[var(--ui-fg-dim)]">{JSON.stringify(
      event.raw,
      null,
      2,
    )}</pre>
  {#snippet actions()}
    <CopyButton text={JSON.stringify(event.raw, null, 2)} label="Copy" />
  {/snippet}
</Section>

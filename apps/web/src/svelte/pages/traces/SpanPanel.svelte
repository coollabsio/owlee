<script lang="ts">
  import { exceptionOf, formatDuration, tracePath } from "@/lib/traces";
  import type { Span } from "@/lib/traces";
  import { cn } from "@/lib/utils";
  import { logTime } from "@/svelte/pages/logs/helpers.svelte";
  import { STATUS_TONE } from "./helpers.svelte";
  import X from "reicon-svelte/icons/X";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import KeyValues from "@/svelte/pages/logs/KeyValues.svelte";
  import Section from "@/svelte/pages/logs/Section.svelte";
  let { span, color, onClose }: { span: Span; color: string; onClose: () => void } = $props();
</script>

<section class="layer-card self-start xl:sticky xl:top-4" aria-label="Span detail">
  <header>
    <div class="min-w-0 py-0.5">
      <h2 class="break-all">{span.name}</h2>
      <p class="flex items-center gap-1.5">
        <i class="inline-block size-2 rounded-sm" style:background={color} aria-hidden="true"></i>{span.service}
      </p>
    </div>
    <button type="button" class="icon-button" aria-label="Close span" onclick={onClose}><X class="size-4"></X></button>
  </header>
  <div class="layer-card-body flex max-h-[80vh] flex-col gap-4 overflow-y-auto">
    <div class="flex flex-wrap items-center gap-2">
      <StatusBadge tone={STATUS_TONE[span.status]}>{span.status}</StatusBadge><span
        class="font-mono text-[0.75rem] text-[var(--ui-fg-dim)]"
      >
        {formatDuration(span.durationMs)}
      </span>
    </div>
    {#if span.statusMessage}<p class="break-words text-[0.8125rem] text-[var(--ui-error)]">
        {span.statusMessage}
      </p>
    {/if}
    <KeyValues
      entries={[
        ["Kind", span.kind],
        ["Started", logTime(span.startMs)],
        ["HTTP method", span.httpMethod ?? ""],
        ["HTTP route", span.httpRoute ?? ""],
        ["HTTP status", span.httpStatus === null ? "" : String(span.httpStatus)],
        ["Source", span.sourceName],
        ["Span id", span.spanId],
        ["Parent id", span.parentSpanId],
      ]}
    /><Section title="Attributes" values={span.attributes} /><Section title="Resource" values={span.resource} />
    <div>
      <h3 class="mb-1.5 text-[0.75rem] font-medium text-[var(--ui-fg-dim)]">Events</h3>
      {#if span.events.length === 0}<p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">None.</p>
      {:else}<ul class="flex flex-col gap-2">
          {#each span.events as event}{const exception = $derived(exceptionOf(event))}
            <li
              class={cn(
                "rounded-lg border p-2.5 text-[0.8125rem]",
                exception
                  ? "border-[color-mix(in_oklab,var(--ui-error)_40%,transparent)] bg-[color-mix(in_oklab,var(--ui-error)_6%,transparent)]"
                  : "border-[var(--ui-control-border)]",
              )}
            >
              <p class="flex justify-between gap-2">
                <span class={cn("font-medium", exception && "text-[var(--ui-error)]")}>
                  {exception?.type || event.name}
                </span><span class="font-mono text-[0.6875rem] text-[var(--ui-fg-faint)]">
                  +{formatDuration(event.timeMs - span.startMs)}
                </span>
              </p>
              {#if exception}{#if exception.message}<p class="mt-1 break-words">
                    {exception.message}
                  </p>
                {/if}
                {#if exception.stack}<pre
                    class="mt-2 max-h-60 overflow-auto rounded-md bg-[var(--ui-control-bg)] p-2 font-mono text-[0.6875rem] whitespace-pre text-[var(--ui-fg-dim)]">{exception.stack}</pre>{/if}
              {:else}{#if Object.keys(event.attributes).length > 0}
                  <div class="mt-1.5">
                    <KeyValues
                      entries={Object.entries(event.attributes).map(([key, value]) => [
                        key,
                        typeof value === "string" ? value : JSON.stringify(value),
                      ])}
                    />
                  </div>
                {/if}
              {/if}
            </li>
          {/each}
        </ul>{/if}
    </div>
    <div>
      <h3 class="mb-1.5 text-[0.75rem] font-medium text-[var(--ui-fg-dim)]">Links</h3>
      {#if span.links.length === 0}<p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">None.</p>
      {:else}<ul class="flex flex-col gap-1.5">
          {#each span.links as link}
            <li class="font-mono text-[0.75rem]">
              <a
                data-route
                class="break-all text-[var(--ui-accent)] hover:underline"
                href={tracePath(link.traceId, link.spanId)}
              >
                {link.traceId} / {link.spanId}
              </a>
            </li>
          {/each}
        </ul>{/if}
    </div>
  </div>
</section>

<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { clock, formatBytes, mergeSegments, replayTimeline } from "@/lib/replay";
  import type { ReplayDetail } from "@/lib/replay";
  import { cn, fullTime } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import { route, navigate } from "@/svelte/lib/router.svelte";
  import { iso, useSegments, kindLabel } from "./helpers.svelte";
  import type { Seek } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import NotFound from "@/svelte/components/ui/NotFound.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import ReplayPlayer from "./ReplayPlayer.svelte";
  import Fact from "./Fact.svelte";

  const { appId: id = "", replayId = "" } = $derived(route.params);
  const searchParams = $derived(new URLSearchParams(route.search));

  const canEdit = $derived(useCanEdit());
  const client = useQueryClient();
  const base = $derived(`/api/error-apps/${id}/replays/${replayId}`);
  const detail = createQuery(() => ({
    queryKey: ["replay", id, replayId],
    queryFn: () => api<ReplayDetail>(base),
    refetchInterval: (query) => (query.state.data?.live ? 10_000 : false),
  }));
  const playable = $derived(detail.data?.hasStart === true);
  const segments = useSegments(
    () => base,
    () => (playable ? detail.data!.segments : []),
  );
  let seek = $state<Seek | null>(null);

  let now = $state({ timeMs: 0, playing: false });

  let confirming = $state(false);

  const remove = createMutation(() => ({
    mutationFn: () => api(base, { method: "DELETE" }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["replays"] });
      client.removeQueries({ queryKey: ["replay", id, replayId] });
      navigate("/errors/replays");
    },
  }));
  const events = $derived.by(() => mergeSegments(segments.ready));
  const origin = $derived(events[0]?.timestamp ?? detail.data?.startedMs ?? 0);
  const total = $derived(Math.max(1, (events.at(-1)?.timestamp ?? origin) - origin));
  const errors = $derived(detail.data?.errors);
  const timeline = $derived.by(() => (errors ? replayTimeline(events, errors) : []));
  const startAt = $derived(Number(searchParams.get("t")));
  const hasStartAt = $derived(searchParams.has("t") && Number.isFinite(startAt));
  const startedMs = $derived(detail.data?.startedMs ?? null);
  const loaded = $derived(events.length > 0);
  const seekToStart = () => {
    if (hasStartAt) seek = { timeMs: Math.max(0, (startedMs ?? origin) + startAt - origin), key: 0 };
  };
  $effect(() => {
    // Once: a later part of a live replay can move `origin`.
    if (loaded) untrack(seekToStart);
  });
  const data = $derived(detail.data!);
  const jump = (atMs: number) => (seek = { timeMs: Math.max(0, atMs - origin), key: (seek?.key ?? 0) + 1 });
  const currentAt = $derived(origin + now.timeMs);
  const facts = $derived(
    [
      data.startedMs != null ? fullTime(iso(data.startedMs)) : null,
      data.durationMs != null ? clock(data.durationMs) : null,
      data.userLabel,
      [data.browser, data.os].filter(Boolean).join(" on ") || null,
      data.release ? `Release ${data.release}` : null,
      data.environment,
    ].filter(Boolean),
  );
</script>

{#if detail.isLoading}
  <div class="flex flex-col gap-6" aria-busy="true">
    <Skeleton className="h-6 w-80" /><LayerCard><Skeleton className="h-[600px] w-full" /></LayerCard>
  </div>
{:else}{#if detail.isError || !detail.data}
    <NotFound
      error={detail.error}
      title="Replay not found"
      body="This replay was deleted, or it is past the retention of its app."
      back={{ to: "/errors/replays", label: "All replays" }}
    />
  {:else}
    <div class="flex flex-col gap-4">
      <div>
        <nav class="mb-2 flex flex-wrap items-center gap-2 text-[0.8125rem] text-[var(--ui-fg-faint)]">
          <a data-route href="/errors/replays">Replays</a><span>/</span><a
            data-route
            href={`/errors/replays?app=${id}`}
          >
            {data.appName}
          </a><span>/</span><span class="text-[var(--ui-fg-dim)]">Replay</span>
        </nav>
        {#snippet pageActions()}
          <Button variant="danger" onclick={() => (confirming = true)}>Delete replay</Button>
        {/snippet}
        <PageHeader
          title={data.firstUrl ?? "Replay"}
          keepTitle
          description={facts.join(" · ")}
          actions={canEdit ? pageActions : undefined}
        />
        <div class="-mt-3 flex flex-wrap gap-2">
          {#if data.live}
            <StatusBadge tone="success">Live: new segments may arrive</StatusBadge>
          {/if}
          {#if !data.hasStart}
            <StatusBadge tone="warning">Incomplete: the start of this replay was not stored</StatusBadge>
          {/if}
        </div>
      </div>
      <div class="grid min-w-0 gap-4 xl:grid-cols-[minmax(0,1fr)_320px]">
        <div class="flex min-w-0 flex-col gap-4">
          {#if playable}
            <LayerCard flush>
              <ReplayPlayer
                segments={segments.ready}
                {seek}
                onState={(timeMs, playing) => (now = { timeMs, playing })}
              />
              <div class="border-t border-[var(--ui-divider)] px-4 py-3">
                <div class="relative h-6" aria-label="Errors on the timeline">
                  <div class="absolute inset-x-0 top-1/2 h-1 -translate-y-1/2 rounded-full bg-[var(--ui-hover)]"></div>
                  <div
                    class="absolute top-1/2 h-1 -translate-y-1/2 rounded-full bg-[var(--ui-accent)]"
                    style:width={`${Math.min(100, (now.timeMs / total) * 100)}%`}
                  ></div>
                  {#each data.errors as error}
                    <button
                      type="button"
                      title={`${clock(error.timestampMs - origin)} ${error.title}`}
                      aria-label={`Go to error at ${clock(error.timestampMs - origin)}`}
                      class="absolute top-0 h-6 w-1.5 -translate-x-1/2 rounded-sm bg-[var(--ui-error)] hover:scale-x-150"
                      style:left={`${Math.min(100, Math.max(0, ((error.timestampMs - origin) / total) * 100))}%`}
                      onclick={() => jump(error.timestampMs)}
                    ></button>
                  {/each}
                </div>
                {#if segments.loading}<p class="mt-2 text-[0.75rem] text-[var(--ui-fg-faint)]">
                    <Spinner /> Loading {segments.ready.length} of {data.segments.length} parts…
                  </p>
                {/if}
                <ErrorText error={segments.error} />
              </div>
            </LayerCard>
          {:else}
            <LayerCard>
              <p class="py-10 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
                Incomplete: the start of this replay was not stored, so it cannot be played. The errors and pages below
                are still listed.
              </p>
            </LayerCard>
          {/if}
          <LayerCard
            title="Pages"
            description={`${data.urls.length} ${data.urls.length === 1 ? "page" : "pages"} visited`}
          >
            <ul class="flex flex-col gap-1 text-[0.8125rem]">
              {#each data.urls as url}
                <li class="break-all text-[var(--ui-fg-dim)]">{url}</li>
              {/each}
            </ul>
          </LayerCard>
        </div>
        <aside class="flex flex-col gap-4 xl:sticky xl:top-7 xl:self-start">
          <LayerCard title="Activity" info={playable ? "Click a line to move the player there." : undefined} flush>
            {#if timeline.length === 0}<p class="p-4 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
                {segments.loading ? "Loading…" : "No errors, clicks, or page changes recorded."}
              </p>
            {:else}<ol class="max-h-[640px] overflow-y-auto py-1">
                {#each timeline as item}{const passed = $derived(loaded && item.atMs <= currentAt)}
                  <li class="flex items-start gap-2 px-3 py-1.5 text-[0.75rem]">
                    <button
                      type="button"
                      disabled={!playable || !loaded}
                      class={cn(
                        "flex min-w-0 flex-1 items-start gap-2 text-left hover:text-[var(--ui-fg)]",
                        passed ? "text-[var(--ui-fg)]" : "text-[var(--ui-fg-faint)]",
                      )}
                      onclick={() => jump(item.atMs)}
                    >
                      <span class="w-12 shrink-0 tabular-nums">{loaded ? clock(item.atMs - origin) : "-"}</span><span
                        class={cn("w-10 shrink-0", item.kind === "error" && "text-[var(--ui-error)]")}
                      >
                        {kindLabel[item.kind]}
                      </span><span class="min-w-0 break-all">
                        {item.label}{#if item.detail}<span class="block text-[var(--ui-fg-faint)]">
                            {item.detail}
                          </span>{/if}
                      </span>
                    </button>
                    {#if item.error}<a
                        data-route
                        class="shrink-0 text-[var(--ui-accent-light)]"
                        href={`/errors/${item.error.issueId}/events/${item.error.eventId}`}
                      >
                        Open
                      </a>{/if}
                  </li>
                {/each}
              </ol>{/if}
          </LayerCard><LayerCard title="Details">
            <dl class="grid grid-cols-2 gap-3 text-[0.8125rem]">
              <Fact label="Received">{timeAgo(iso(data.lastReceivedMs))}</Fact><Fact label="Parts">
                {data.segmentCount.toLocaleString()}
              </Fact><Fact label="Size">{formatBytes(data.bytes)}</Fact><Fact label="Errors">
                {data.errorCount.toLocaleString()}
              </Fact><Fact label="Recorded">
                {data.replayType === "buffer" ? "Before an error" : "Whole session"}
              </Fact><Fact label="Environment">{data.environment ?? "-"}</Fact>
            </dl>
          </LayerCard>
        </aside>
      </div>
      <ConfirmDialog
        open={confirming}
        title="Delete replay?"
        description="The recording and its stored parts are deleted. Linked error events stay. This cannot be undone."
        confirmLabel="Delete replay"
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => remove.mutate()}
        onClose={() => (confirming = false)}
      />
    </div>
  {/if}
{/if}

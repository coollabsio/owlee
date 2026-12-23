<script lang="ts">
  import type { FromPlayer, RrwebEvent, ToPlayer } from "@/lib/replay";
  import { mergeSegments } from "@/lib/replay";
  import { untrack } from "svelte";
  import type { Seek } from "./helpers.svelte";
  let {
    segments,
    seek,
    onState,
  }: { segments: RrwebEvent[][]; seek: Seek | null; onState: (timeMs: number, playing: boolean) => void } = $props();
  let frame = $state<HTMLIFrameElement | null>(null);
  let ready = false;
  let posted = 0;
  let seeked: number | null = null;
  function send(message: ToPlayer) {
    frame?.contentWindow?.postMessage(message, location.origin);
  }
  const flush = () => {
    if (!ready || segments.length === 0) return;
    if (posted === 0) send({ type: "load", events: mergeSegments(segments) });
    else if (segments.length > posted) send({ type: "append", events: mergeSegments(segments.slice(posted)) });
    posted = segments.length;
    if (seek && seeked !== seek.key) {
      seeked = seek.key;
      send({ type: "seek", timeMs: seek.timeMs });
    }
  };
  const report = (timeMs: number, playing: boolean) => onState(timeMs, playing);
  $effect(() => {
    return untrack(() => {
      function receive(event: MessageEvent) {
        if (!frame || event.source !== frame.contentWindow || event.origin !== location.origin) return;
        const message = event.data as FromPlayer;
        if (message.type === "ready") {
          ready = true;
          posted = 0;
          seeked = null;
          flush();
        } else if (message.type === "state") {
          report(message.timeMs, message.playing);
        }
      }
      window.addEventListener("message", receive);
      return () => window.removeEventListener("message", receive);
    });
  });
  $effect(() => {
    void segments;
    void seek;
    flush();
  });
</script>

<iframe
  bind:this={frame}
  src="/replay-player.html"
  title="Replay player"
  class="block h-[600px] w-full rounded-b-lg bg-black"
></iframe>

<script lang="ts">
  import { ApiError } from "@/lib/api";
  import Empty from "./Empty.svelte";
  import ErrorText from "./ErrorText.svelte";
  let {
    error,
    title,
    body,
    back,
  }: {
    error: unknown;
    title: string;
    body: string;
    back: { to: string; label: string };
  } = $props();
</script>

{#if error && !(error instanceof ApiError && (error.status === 404 || error.status === 400))}
  <ErrorText {error} />
{:else}
  <Empty {title} {body}>
    {#snippet action()}<a data-route class="button" href={back.to}>{back.label}</a>{/snippet}
  </Empty>
{/if}

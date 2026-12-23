<script lang="ts">
  import { QueryClientProvider } from "@tanstack/svelte-query";
  import { queryClient } from "@/lib/query-client";
  import { subscribeSelection, workspaceVersion } from "@/lib/selection";
  import { createSubscriber } from "svelte/reactivity";
  import { route, listen } from "./lib/router.svelte";
  import { match } from "./routes";
  import Empty from "./components/ui/Empty.svelte";

  const signedIn = () => import("./SignedIn.svelte");
  const hosted = document.querySelector('meta[name="owlee-status-page"]')?.getAttribute("content");
  const page = $derived(match(hosted ? "/status/" + encodeURIComponent(hosted) : route.pathname));
  const pageKey = $derived(page?.instance?.(page.params) ?? route.pathname);
  const load = $derived(page?.load);
  const module = $derived(load?.());
  const subscribe = createSubscriber(subscribeSelection);
  const version = $derived.by(() => {
    subscribe();
    return workspaceVersion();
  });
  listen();
  $effect.pre(() => {
    route.params = page?.params ?? {};
  });
</script>

{#snippet content()}
  {#key pageKey}
    <svelte:boundary>
      {#if module}
        {#await module then loaded}
          <loaded.default />
        {:catch error}
          <p class="field-error">{error.message}</p>
        {/await}
      {:else}
        <Empty
          title="Page not found"
          body="No page lives at this address. The link may be old, or the item was deleted."
          action={back}
        />
      {/if}
      {#snippet failed(error, reset)}
        <p class="field-error">{error instanceof Error ? error.message : "Something went wrong."}</p>
        <button class="button" onclick={reset}>Try again</button>
      {/snippet}
    </svelte:boundary>
  {/key}
{/snippet}
{#snippet back()}<a class="button" data-route href="/">Go to Home</a>{/snippet}
<QueryClientProvider client={queryClient}>
  {#if page?.public}
    {@render content()}
  {:else}
    {#await signedIn() then auth}
      {#key version}<auth.default onboarding={page?.path === "/onboarding"}>{@render content()}</auth.default>{/key}
    {:catch error}
      <p class="field-error">{error.message}</p>
    {/await}
  {/if}
</QueryClientProvider>

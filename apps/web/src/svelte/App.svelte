<script lang="ts">
  import { QueryClientProvider } from "@tanstack/svelte-query";
  import { queryClient } from "@/lib/query-client";
  import { subscribeSelection, workspaceVersion } from "@/lib/selection";
  import { untrack } from "svelte";
  import { createSubscriber } from "svelte/reactivity";
  import { route, listen } from "./lib/router.svelte";
  import { match } from "./routes";
  import Empty from "./components/ui/Empty.svelte";
  import PageError from "./PageError.svelte";

  const signedIn = () => import("./SignedIn.svelte");
  const hosted = document.querySelector('meta[name="owlee-status-page"]')?.getAttribute("content");
  const page = $derived(match(hosted ? "/status/" + encodeURIComponent(hosted) : route.pathname));
  const pageKey = $derived(page?.instance?.(page.params) ?? route.pathname);
  const load = $derived(page?.load);
  // A loaded module renders at once. A promise would leave the page empty for a moment, which loses the scroll position
  // on Back.
  const loadedModules = new Map<NonNullable<typeof load>, Awaited<ReturnType<NonNullable<typeof load>>>>();
  const module = $derived.by(() => {
    void pageKey;
    if (!load) return;
    return (
      loadedModules.get(load) ??
      load().then((loaded) => {
        loadedModules.set(load, loaded);
        return loaded;
      })
    );
  });
  const subscribe = createSubscriber(subscribeSelection);
  const version = $derived.by(() => {
    subscribe();
    return workspaceVersion();
  });
  listen();
  $effect.pre(() => {
    route.params = page?.params ?? {};
  });
  // A new page opens at the top. On Back and Forward the browser restores the position.
  $effect.pre(() => {
    void pageKey;
    if (untrack(() => route.action) !== "POP") window.scrollTo(0, 0);
  });
</script>

{#snippet content()}
  {#key pageKey}
    <svelte:boundary onerror={(error) => console.error(error)}>
      {#if module}
        {#await module then loaded}
          <loaded.default />
        {:catch}
          <PageError />
        {/await}
      {:else}
        <Empty
          title="Page not found"
          body="No page lives at this address. The link may be old, or the item was deleted."
          action={back}
        />
      {/if}
      {#snippet failed()}
        <PageError />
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
    {:catch}
      <PageError />
    {/await}
  {/if}
</QueryClientProvider>

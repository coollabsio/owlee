<script module lang="ts">
  type Notice = { id: number; message: string; error: boolean };
  const notices = $state<Notice[]>([]);
  let nextId = 0;

  function show(message: string, error: boolean) {
    const id = nextId++;
    notices.push({ id, message, error });
    window.setTimeout(() => {
      const index = notices.findIndex((notice) => notice.id === id);
      if (index >= 0) notices.splice(index, 1);
    }, 4000);
  }

  export const toast = {
    success: (message: string) => show(message, false),
    error: (message: string) => show(message, true),
  };
</script>

<script lang="ts">
  import { onMount } from "svelte";
  const CHECK_INTERVAL_MS = 5 * 60_000;
  let found = $state(false);
  onMount(() => {
    const revision = document.querySelector<HTMLMetaElement>('meta[name="owlee-revision"]')?.content;
    if (!revision) return;

    const check = async () => {
      if (found || document.visibilityState !== "visible") return;
      try {
        const response = await fetch("/owlee-build.json", { cache: "no-store" });
        if (!response.ok) return;
        const deployed = (await response.json()) as { revision?: string };
        if (deployed.revision && deployed.revision !== revision) {
          found = true;
        }
      } catch {
        // Offline or the server is restarting; the next check tries again.
      }
    };
    // A lazy chunk of the old build is gone after a deploy.
    const preloadError = () => {
      found = true;
    };

    const interval = window.setInterval(check, CHECK_INTERVAL_MS);
    document.addEventListener("visibilitychange", check);
    window.addEventListener("vite:preloadError", preloadError);
    return () => {
      window.clearInterval(interval);
      document.removeEventListener("visibilitychange", check);
      window.removeEventListener("vite:preloadError", preloadError);
    };
  });
</script>

<div class="fixed inset-x-4 bottom-4 z-[100] flex flex-col gap-2 sm:bottom-6 sm:left-auto sm:right-6 sm:w-[356px]">
  {#if found}
    <div role="status" class="notice">
      New version available<button class="button is-sm ml-auto" onclick={() => window.location.reload()}>Reload</button>
    </div>
  {/if}
  {#each notices as notice (notice.id)}
    <div role={notice.error ? "alert" : "status"} class="notice">
      <span aria-hidden="true">{notice.error ? "!" : "✓"}</span>
      {notice.message}
    </div>
  {/each}
</div>

<style>
  .notice {
    display: flex;
    align-items: center;
    gap: 8px;
    background: var(--ui-menu-bg);
    color: var(--ui-fg);
    border: 1px solid var(--ui-menu-border);
    padding: 16px;
    border-radius: 8px;
    font-size: 13px;
    font-weight: 500;
    overflow-wrap: anywhere;
    box-shadow: 0 4px 12px rgb(0 0 0 / 10%);
  }
</style>

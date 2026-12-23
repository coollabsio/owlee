<script lang="ts">
  import { useAccess } from "@/svelte/lib/workspace.svelte";
  import { shouldShowSponsorReminder } from "@/lib/sponsor-reminder";
  import { STORAGE_KEY, SPONSOR_URL, OTHER_WAYS_URL, readDismissedAt } from "./helpers.svelte";
  import Heart from "reicon-svelte/icons/Heart";
  import X from "reicon-svelte/icons/X";

  const { admin } = $derived(useAccess());
  let open = $state((() => shouldShowSponsorReminder(readDismissedAt(), new Date()))());

  const dismiss = () => {
    try {
      localStorage.setItem(STORAGE_KEY, String(Date.now()));
    } catch {
      // Private mode: the reminder only closes for this page load.
    }
    open = false;
  };
</script>

{#if !open || !admin}{:else}
  <section aria-label="Support Owlee" class="sponsor-reminder">
    <button type="button" class="icon-button modal-close" aria-label="Dismiss sponsor reminder" onclick={dismiss}>
      <X class="size-4"></X>
    </button>
    <div class="flex items-start gap-3 pr-7">
      <span
        class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-[color-mix(in_oklab,var(--ui-accent)_14%,transparent)] text-[var(--ui-accent-light)]"
      >
        <Heart class="size-5"></Heart>
      </span>
      <div class="min-w-0">
        <h2 class="text-sm font-semibold">Enjoy Owlee? Support our work.</h2>
        <p class="mt-1 text-xs leading-5 text-[var(--ui-fg-dim)]">
          Owlee will be free forever. To support our work, please consider sponsoring us.
        </p>
      </div>
    </div>
    <div class="mt-4 flex items-center gap-2">
      <a
        href={SPONSOR_URL}
        target="_blank"
        rel="noopener noreferrer"
        onclick={dismiss}
        class="button button-highlighted is-sm"
      >
        GitHub Sponsors
      </a><a href={OTHER_WAYS_URL} target="_blank" rel="noopener noreferrer" onclick={dismiss} class="button is-sm">
        Other ways
      </a><button
        type="button"
        onclick={dismiss}
        class="ml-auto px-1 text-xs font-medium whitespace-nowrap text-[var(--ui-fg-dim)] transition-colors hover:text-[var(--ui-fg)]"
      >
        Maybe next time
      </button>
    </div>
  </section>
{/if}

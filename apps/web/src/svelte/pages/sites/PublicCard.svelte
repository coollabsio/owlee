<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "@/svelte/Notifications.svelte";
  import { api } from "@/lib/api";
  import type { InsightSite } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  let { site }: { site: InsightSite } = $props();
  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  let enabled = $state(untrack(() => site.public_enabled));

  const save = createMutation(() => ({
    mutationFn: () =>
      api(`/api/sites/${site.id}/public`, {
        method: "PUT",
        body: JSON.stringify({
          enabled,
          slug: site.public_slug,
          threshold: site.public_threshold,
          sections: site.public_sections,
        }),
      }),
    onSuccess: () => {
      toast.success("Sharing saved");
      return client.invalidateQueries({ queryKey: ["sites"] });
    },
  }));
</script>

<LayerCard title="Public dashboard" info="Share aggregate numbers without a login.">
  <form
    class="space-y-4"
    onsubmit={(event: Event) => {
      event.preventDefault();
      save.mutate();
    }}
  >
    <label class="flex items-center gap-2 text-[0.8125rem] font-medium text-[var(--ui-fg-dim)]">
      <input
        type="checkbox"
        class="accent-[var(--ui-accent)]"
        disabled={!canEdit}
        checked={enabled}
        oninput={(event) => (enabled = event.currentTarget.checked)}
      />Public page enabled
    </label>{#if site.public_enabled}<p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
        Share path <a
          data-route
          class="auth-text-link font-mono text-[0.75rem]"
          href={`/share/sites/${site.public_slug}`}
        >
          /share/sites/{site.public_slug}
        </a>
      </p>
    {/if}
    <ErrorText error={save.error} />
    {#if canEdit}
      <Button type="submit" variant="primary" disabled={save.isPending}>Save sharing</Button>
    {/if}
  </form>
</LayerCard>

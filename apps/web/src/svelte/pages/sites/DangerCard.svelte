<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { InsightSite } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { navigate } from "@/svelte/lib/router.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  let { site }: { site: InsightSite } = $props();
  const client = useQueryClient();

  const canEdit = $derived(useCanEdit());
  let confirming = $state<"reset" | "delete" | null>(null);

  const reset = createMutation(() => ({
    mutationFn: () => api(`/api/sites/${site.id}/analytics`, { method: "DELETE" }),
    onSuccess: async () => {
      confirming = null;
      await client.invalidateQueries({ predicate: (query) => String(query.queryKey[0]).startsWith("site") });
    },
  }));
  const remove = createMutation(() => ({
    mutationFn: () => api(`/api/sites/${site.id}`, { method: "DELETE" }),
    onSuccess: async () => {
      navigate("/analytics");
      await client.invalidateQueries({ queryKey: ["sites"] });
    },
  }));
</script>

{#if canEdit}
  <LayerCard title="Danger zone" info="Neither can be undone.">
    <div class="flex flex-wrap gap-3">
      <Button variant="danger" onclick={() => (confirming = "reset")}>Reset data</Button><Button
        variant="danger"
        onclick={() => (confirming = "delete")}
      >
        Delete site
      </Button>
    </div>
    <ConfirmDialog
      open={confirming === "reset"}
      title="Reset data?"
      description={`Every page view, event, and visitor of ${site.name} is deleted. The site and its tracker keep working. This cannot be undone.`}
      confirmLabel="Reset data"
      pending={reset.isPending}
      error={reset.error}
      onConfirm={() => reset.mutate()}
      onClose={() => (confirming = null)}
    /><ConfirmDialog
      open={confirming === "delete"}
      title="Delete site?"
      description={`${site.name} and all its data are deleted. The tracker on ${site.domain} is rejected. This cannot be undone.`}
      confirmLabel="Delete site"
      pending={remove.isPending}
      error={remove.error}
      onConfirm={() => remove.mutate()}
      onClose={() => (confirming = null)}
    />
  </LayerCard>
{/if}

<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { InsightLink } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { navigate } from "@/svelte/lib/router.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  let { link }: { link: InsightLink } = $props();
  const client = useQueryClient();

  const canEdit = $derived(useCanEdit());
  let confirming = $state(false);

  const remove = createMutation(() => ({
    mutationFn: () => api(`/api/links/${link.id}`, { method: "DELETE" }),
    onSuccess: async () => {
      navigate("/links");
      await client.invalidateQueries({ queryKey: ["links"] });
    },
  }));
</script>

{#if canEdit}
  <LayerCard title="Danger zone" info="This cannot be undone.">
    <div class="flex flex-wrap gap-3">
      <Button
        variant="danger"
        onclick={() => {
          remove.reset();
          confirming = true;
        }}
      >
        Delete link
      </Button>
    </div>
    <ConfirmDialog
      open={confirming}
      title="Delete link?"
      description={`/${link.slug} and its click history are deleted. Visitors who open it get a 404. This cannot be undone.`}
      confirmLabel="Delete link"
      pending={remove.isPending}
      error={remove.error}
      onConfirm={() => remove.mutate()}
      onClose={() => (confirming = false)}
    />
  </LayerCard>
{/if}

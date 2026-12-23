<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "@/svelte/Notifications.svelte";
  import { api } from "@/lib/api";
  import type { InsightSite } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  let { site }: { site: InsightSite } = $props();
  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  let name = $state(untrack(() => site.name));

  const save = createMutation(() => ({
    mutationFn: () =>
      api<InsightSite>(`/api/sites/${site.id}`, {
        method: "PUT",
        body: JSON.stringify({ name, domain: site.domain, color: site.color }),
      }),
    onSuccess: () => {
      toast.success("Site renamed");
      return client.invalidateQueries({ queryKey: ["sites"] });
    },
  }));
</script>

<LayerCard title="Site" description={`Tracks ${site.domain}.`}>
  <form
    class="flex flex-col gap-3 sm:flex-row sm:items-end"
    onsubmit={(event) => {
      event.preventDefault();
      save.mutate();
    }}
  >
    <div class="sm:flex-1">
      <Field label="Name">
        <Input required disabled={!canEdit} value={name} oninput={(event) => (name = event.currentTarget.value)} />
      </Field>
    </div>
    {#if canEdit}
      <Button variant="primary" type="submit" disabled={save.isPending || name.trim() === site.name}>Rename</Button>
    {/if}
  </form>
  <ErrorText error={save.error} />
</LayerCard>

<script lang="ts">
  import { untrack } from "svelte";
  import type { Incident } from "@/lib/api";
  import { useSaveIncident } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import Textarea from "@/svelte/components/ui/Textarea.svelte";
  let { incidentId, update, onDone }: { incidentId: string; update: Incident["updates"][number]; onDone: () => void } =
    $props();
  let message = $state(untrack(() => update.message));

  const edit = useSaveIncident(
    () => `/api/incidents/${incidentId}/updates/${update.id}`,
    () => onDone(),
  );
  const save = edit.save;
  const fields = $derived(edit.fields);
  function submit(event: Event) {
    event.preventDefault();
    save.mutate({ message });
  }
</script>

<form class="space-y-3" onsubmit={submit}>
  <Field label="Message" error={fields.message}>
    <Textarea value={message} oninput={(event) => (message = event.currentTarget.value)} required />
  </Field><ErrorText error={save.error} />
  <div class="flex justify-end pt-1">
    <Button type="submit" variant="primary" disabled={save.isPending || message.trim().length === 0}>
      {#if save.isPending}
        <Spinner />Saving…{:else}{"Save"}{/if}
    </Button>
  </div>
</form>

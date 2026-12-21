<script lang="ts">
  import { untrack } from "svelte";
  import type { Incident } from "@/lib/api";
  import { impacts, useSaveIncident } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let { incident, onDone }: { incident: Incident; onDone: () => void } = $props();
  let title = $state(untrack(() => incident.title));

  let impact = $state<string>(untrack(() => incident.impact));
  function setImpact(next: typeof impact) {
    impact = next;
  }
  const edit = useSaveIncident(
    () => `/api/incidents/${incident.id}`,
    () => onDone(),
  );
  const save = edit.save;
  const fields = $derived(edit.fields);
  function submit(event: Event) {
    event.preventDefault();
    save.mutate({ title, impact });
  }
</script>

<form class="space-y-3" onsubmit={submit}>
  <Field label="Title" error={fields.title}>
    <Input value={title} oninput={(event) => (title = event.currentTarget.value)} required />
  </Field><Field label="Impact">
    <Select value={impact} options={impacts} onChange={setImpact} aria-label="Impact" />
  </Field><ErrorText error={save.error} />
  <div class="flex justify-end pt-1">
    <Button type="submit" variant="primary" disabled={save.isPending}>
      {#if save.isPending}
        <Spinner />Saving…{:else}{"Save"}{/if}
    </Button>
  </div>
</form>

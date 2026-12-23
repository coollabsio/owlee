<script lang="ts">
  import { untrack } from "svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import QueryHelp from "./QueryHelp.svelte";
  let {
    q,
    error,
    label,
    placeholder,
    help,
    onSubmit,
  }: {
    q: string;
    error?: string;
    label: string;
    placeholder: string;
    help: [string, string][];
    onSubmit: (q: string) => void;
  } = $props();
  let draft = $state(untrack(() => q));

  function submit(event: Event) {
    event.preventDefault();
    onSubmit(draft.trim());
  }
</script>

<form class="flex min-w-0 flex-[1_1_20rem] flex-col gap-1" onsubmit={submit} role="search">
  <div class="flex gap-2">
    <Input
      class="font-mono text-[0.8125rem]"
      aria-label={label}
      aria-invalid={error ? true : undefined}
      {placeholder}
      value={draft}
      oninput={(event) => (draft = event.currentTarget.value)}
    /><Button type="button" popovertarget="query-help" aria-label="Search syntax">?</Button><Button
      type="submit"
      variant="highlighted"
    >
      Search
    </Button>
  </div>
  {#if error}<p class="field-error">{error}</p>
  {/if}
  <QueryHelp {help} />
</form>

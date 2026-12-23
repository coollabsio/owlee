<script lang="ts">
  import { untrack } from "svelte";
  import { customRangeError, LOG_RANGES, resolveRange } from "@/lib/logs";
  import type { RangeOptions, RangeSpec } from "@/lib/logs";
  import { toLocalInput } from "@/lib/utils";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  let {
    range,
    error,
    options = LOG_RANGES,
    onChange,
  }: {
    range: RangeSpec;
    error?: string;
    options?: RangeOptions;
    onChange: (range: RangeSpec) => void;
  } = $props();
  let custom = $state(untrack(() => range.kind === "custom"));

  let initial = $state((() => resolveRange(range, Date.now(), options))());
  let from = $state((() => toLocalInput(new Date(initial.from).toISOString()))());

  let to = $state((() => toLocalInput(new Date(initial.to).toISOString()))());

  const fromMs = $derived(new Date(from).getTime());
  const toMs = $derived(new Date(to).getTime());
  const invalid = $derived(customRangeError(fromMs, toMs, options));
</script>

<div class="flex min-w-0 flex-col gap-1 max-sm:w-full">
  <div class="flex flex-wrap items-center gap-2">
    <Select
      className="sm:w-36!"
      aria-label="Time range"
      value={custom ? "custom" : range.kind === "preset" ? range.preset : "custom"}
      options={[
        ...options.presets.map((item) => ({ value: item.id, label: item.label })),
        { value: "custom", label: "Custom range" },
      ]}
      onChange={(value) => {
        if (value === "custom") return (custom = true);
        custom = false;
        onChange({ kind: "preset", preset: value });
      }}
    />
    {#if custom}
      <Input
        type="datetime-local"
        aria-label="From"
        class="sm:w-52!"
        value={from}
        oninput={(event) => (from = event.currentTarget.value)}
      /><Input
        type="datetime-local"
        aria-label="To"
        class="sm:w-52!"
        value={to}
        oninput={(event) => (to = event.currentTarget.value)}
      /><Button disabled={invalid !== null} onclick={() => onChange({ kind: "custom", from: fromMs, to: toMs })}>
        Apply
      </Button>
    {/if}
  </div>
  {#if custom && invalid}<p class="field-error">{invalid}</p>
  {:else}{#if error}<p class="field-error">
        {error}
      </p>
    {/if}
  {/if}
</div>

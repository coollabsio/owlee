<script lang="ts" generics="T extends string">
  import Choice from "./Choice.svelte";
  let {
    value,
    onChange,
    options,
    preview,
  }: {
    value: T;
    onChange: (value: T) => void;
    options: { value: T; label: string; description: string }[];
    preview: import("svelte").Snippet<[T]>;
  } = $props();
</script>

<div class="grid gap-3 sm:grid-cols-2">
  {#each options as option}{#key option.value}{#snippet sample()}{@render preview(option.value)}{/snippet}
      <Choice
        label={option.label}
        description={option.description}
        selected={value === option.value}
        onSelect={() => onChange(option.value)}
        preview={sample}
      />{/key}{/each}
</div>

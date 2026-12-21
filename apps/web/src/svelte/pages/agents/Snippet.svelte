<script lang="ts">
  import CopyButton from "@/svelte/components/ui/CopyButton.svelte";
  let { label, value }: { label: string; value: string } = $props();
</script>

<div>
  <div class="field-label">{label}</div>
  <div class="relative">
    <code
      class="block select-all whitespace-pre-wrap break-all rounded-lg border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] py-2 pl-2.5 pr-9 font-mono text-[0.75rem] text-[var(--ui-fg)]"
    >
      {value}
    </code><CopyButton text={value} label={`Copy ${label.toLowerCase()}`} />
  </div>
</div>

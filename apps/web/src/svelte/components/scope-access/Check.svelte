<script lang="ts">
  import { tick, type Snippet } from "svelte";
  let {
    checked,
    disabled,
    onChange,
    children,
  }: { checked: boolean; disabled?: boolean; onChange: (checked: boolean) => void; children: Snippet } = $props();
  async function change(input: HTMLInputElement) {
    onChange(input.checked);
    // The parent can keep the old value, and then the browser's own toggle must not stay.
    await tick();
    input.checked = checked;
  }
</script>

<label class="flex items-center gap-2 text-[0.8125rem] text-[var(--ui-fg)] has-disabled:text-[var(--ui-fg-dim)]">
  <input
    type="checkbox"
    class="size-4 shrink-0"
    {checked}
    {disabled}
    oninput={(event) => change(event.currentTarget)}
  /><span class="min-w-0 truncate">{@render children?.()}</span>
</label>

<script lang="ts">
  import { cn } from "@/lib/utils";
  let {
    checked,
    disabled,
    onCheckedChange,
    "aria-label": ariaLabel,
  }: {
    checked: boolean;
    disabled?: boolean;
    onCheckedChange: (checked: boolean) => void;
    "aria-label": string;
  } = $props();
</script>

<button
  type="button"
  role="switch"
  aria-label={ariaLabel}
  aria-checked={checked}
  {disabled}
  class={cn("switch", checked && "is-on")}
  onclick={() => onCheckedChange(!checked)}
></button>

<script lang="ts">
  import type { HTMLButtonAttributes } from "svelte/elements";
  import type { ButtonVariant } from "./helpers.svelte";
  import { cn } from "@/lib/utils";
  let {
    class: classes,
    variant = "default",
    size,
    children,
    ...rest
  }: HTMLButtonAttributes & { variant?: ButtonVariant; size?: "default" | "sm" } = $props();
</script>

<button
  class={cn(
    variant === "ghost" ? "icon-button" : "button",
    (variant === "primary" || variant === "highlighted") && "button-highlighted",
    (variant === "danger" || variant === "error") && "button-error",
    size === "sm" && variant !== "ghost" && "is-sm",
    classes,
  )}
  {...rest}
>
  {@render children?.()}
</button>

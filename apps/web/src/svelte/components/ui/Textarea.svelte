<script lang="ts">
  import type { HTMLTextareaAttributes } from "svelte/elements";
  import { cn } from "@/lib/utils";
  let { class: classes, ...rest }: HTMLTextareaAttributes = $props();
</script>

<textarea class={cn("input", classes)} {...rest}></textarea>

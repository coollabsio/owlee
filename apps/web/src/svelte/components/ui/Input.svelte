<script lang="ts">
  import type { HTMLInputAttributes } from "svelte/elements";
  import { cn } from "@/lib/utils";
  let { class: classes, ...rest }: HTMLInputAttributes = $props();
</script>

<input class={cn("input", classes)} {...rest} />

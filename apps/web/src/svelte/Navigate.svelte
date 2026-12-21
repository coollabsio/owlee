<script lang="ts">
  import { navigate } from "./lib/router.svelte";
  let { to, replace = false }: { to: string; replace?: boolean } = $props();
  $effect(() => navigate(to, { replace }));
</script>

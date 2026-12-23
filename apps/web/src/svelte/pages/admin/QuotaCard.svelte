<script lang="ts">
  import type { InstanceSettings } from "@/lib/api";
  import QuotaForm from "./QuotaForm.svelte";
  let { settings }: { settings?: InstanceSettings } = $props();
  const key = $derived(settings ? `${settings.error_daily_quota}:${settings.analytics_daily_quota}` : "loading");
</script>

{#key key}<QuotaForm {settings} />{/key}

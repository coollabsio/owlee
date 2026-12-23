<script lang="ts">
  import type { InstanceSettings } from "@/lib/api";
  import EmailForm from "./EmailForm.svelte";
  let { settings }: { settings?: InstanceSettings } = $props();
  const smtpKey = $derived(
    settings?.smtp
      ? `${settings.smtp.source}:${settings.smtp.host}:${settings.smtp.port}:${settings.smtp.from}`
      : "none",
  );
</script>

{#key smtpKey}<EmailForm {settings} />{/key}

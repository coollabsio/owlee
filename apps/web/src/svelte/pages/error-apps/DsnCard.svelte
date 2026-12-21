<script lang="ts">
  import CopyInput from "@/svelte/components/ui/CopyInput.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  let { dsn }: { dsn: string } = $props();
</script>

<LayerCard
  title="Sentry DSN"
  info="Use this with any official Sentry SDK. The public key identifies the app. It is not a secret, which is why browser SDKs can ship it."
>
  <CopyInput value={dsn} label="Copy DSN" className="text-[0.8125rem]" />
</LayerCard>

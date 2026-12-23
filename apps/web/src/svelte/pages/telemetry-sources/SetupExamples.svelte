<script lang="ts">
  import { collectorConfig, sdkGuides } from "@/lib/otel-guides";
  import CodeBlock from "@/svelte/components/setup-guide/CodeBlock.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  let { origin, token }: { origin: string; token: string } = $props();
  let choice = $state("collector");
  function setChoice(next: typeof choice) {
    choice = next;
  }
  const guide = $derived(sdkGuides.find((item) => item.id === choice));
</script>

<LayerCard
  title="Send data"
  info="Each SDK reads the endpoint and token from the variables above. A Collector takes them in its config."
>
  {#if guide}
    <div class="flex flex-col gap-4">
      <CodeBlock file="Install" code={guide.install.code} /><CodeBlock {...guide.code} />
    </div>
  {:else}
    <CodeBlock file="otel-collector.yaml" code={collectorConfig(origin, token)} />
  {/if}
  {#snippet actions()}
    <div class="w-40">
      <Select
        aria-label="Example"
        value={choice}
        onChange={setChoice}
        options={[
          { value: "collector", label: "Collector" },
          ...sdkGuides.map((item) => ({ value: item.id, label: item.label })),
        ]}
      />
    </div>
    <a
      class="button"
      href={guide?.docs ?? "https://opentelemetry.io/docs/collector/configuration/"}
      target="_blank"
      rel="noreferrer"
    >
      Docs
    </a>{/snippet}
</LayerCard>

<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "@/svelte/Notifications.svelte";
  import { ApiError, createFlag, updateFlag } from "@/lib/api";
  import type { Flag, FlagInput } from "@/lib/api";
  import {
    operatorOptions,
    valueless,
    listed,
    numeric,
    emptyCondition,
    emptyDraft,
    draftFrom,
    parseDraft,
    variantSum,
    isUnder,
    fieldsUnder,
    formFields,
  } from "./helpers.svelte";
  import type { PropertyDraft, ConditionDraft, VariantDraft, Draft } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import Switch from "@/svelte/components/ui/Switch.svelte";
  import Textarea from "@/svelte/components/ui/Textarea.svelte";
  import FieldMessage from "./FieldMessage.svelte";
  let { siteId, flag, onDone }: { siteId: string; flag?: Flag; onDone: () => void } = $props();
  const client = useQueryClient();
  let draft = $state<Draft>(untrack(() => (flag ? draftFrom(flag) : emptyDraft)));

  let fields = $state<Record<string, string>>({});

  const save = createMutation(() => ({
    mutationFn: (input: FlagInput) => (flag ? updateFlag(siteId, flag.id, input) : createFlag(siteId, input)),
    onSuccess: async (saved) => {
      toast.success(flag ? `${saved.key} saved` : `${saved.key} created`);
      await client.invalidateQueries({ queryKey: ["site-flags", siteId] });
      onDone();
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  const update = (patch: Partial<Draft>) => (draft = { ...draft, ...patch });
  const setCondition = (index: number, patch: Partial<ConditionDraft>) =>
    update({
      conditions: draft.conditions.map((condition, at) => (at === index ? { ...condition, ...patch } : condition)),
    });
  const setVariant = (index: number, patch: Partial<VariantDraft>) =>
    update({ variants: draft.variants.map((variant, at) => (at === index ? { ...variant, ...patch } : variant)) });
  function submit(event: Event) {
    event.preventDefault();
    const parsed = parseDraft(draft);
    if ("errors" in parsed) {
      fields = parsed.errors;
      return;
    }
    fields = {};
    save.mutate(parsed.input);
  }
  const variantOptions = $derived([
    { value: "", label: "By variant split" },
    ...draft.variants
      .filter((variant) => variant.key.trim() !== "")
      .map((variant) => ({ value: variant.key.trim(), label: variant.key.trim() })),
  ]);
  const sum = $derived(variantSum(draft.variants));
  const otherFields = $derived(
    Object.entries(fields).filter(([key]) => !formFields.some((name) => isUnder(key, name))),
  );
</script>

<form class="space-y-5" onsubmit={submit}>
  <div class="grid gap-3 sm:grid-cols-2">
    <Field label="Key" hint="A-Z a-z 0-9 _ -" error={fields.key}>
      <Input
        required
        class="font-mono"
        value={draft.key}
        oninput={(event) => update({ key: event.currentTarget.value })}
        placeholder="new-checkout"
        maxlength={200}
      />
    </Field><Field label="Description" error={fields.description}>
      <Input
        value={draft.description}
        oninput={(event) => update({ description: event.currentTarget.value })}
        placeholder="Optional"
      />
    </Field>
  </div>
  <div class="flex items-center gap-2 text-[0.8125rem] font-medium text-[var(--ui-fg-dim)]">
    <Switch aria-label="Active" checked={draft.active} onCheckedChange={(active) => update({ active })} />{draft.active
      ? "Active: SDKs get the flag"
      : "Inactive: SDKs do not get the flag"}
  </div>
  <section class="space-y-2">
    <h3 class="field-label">
      <span>Release conditions</span><span class="ml-auto text-[0.6875rem] font-normal">
        A user gets the flag from the first condition that matches
      </span>
    </h3>
    {#each draft.conditions as condition, index}
      <div class="space-y-3 rounded-md border border-[var(--ui-divider)] p-3">
        <div class="flex flex-wrap items-end gap-3">
          <span class="pb-1.5 text-[0.75rem] font-medium text-[var(--ui-fg-faint)]">Condition {index + 1}</span>
          <div class="w-32">
            <Field label="Rollout" hint="%">
              <Input
                inputmode="decimal"
                value={condition.rollout}
                oninput={(event) => setCondition(index, { rollout: event.currentTarget.value })}
                placeholder="100"
              />
            </Field>
          </div>
          {#if draft.variants.length > 0}
            <div class="w-52">
              <Field label="Variant">
                <Select
                  aria-label="Variant"
                  value={condition.variant}
                  options={variantOptions}
                  onChange={(variant) => setCondition(index, { variant })}
                />
              </Field>
            </div>
          {/if}
          {#if draft.conditions.length > 1}
            <Button
              type="button"
              class="ml-auto"
              onclick={() => update({ conditions: draft.conditions.filter((_, at) => at !== index) })}
            >
              Remove condition
            </Button>
          {/if}
        </div>
        {#if condition.properties.length === 0}<p class="text-[0.75rem] text-[var(--ui-fg-faint)]">
            No properties: every user inside the rollout matches.
          </p>
        {:else}
          <div class="space-y-2">
            {#each condition.properties as property, at}{const setProperty = $derived((patch: Partial<PropertyDraft>) =>
                setCondition(index, {
                  properties: condition.properties.map((item, other) => (other === at ? { ...item, ...patch } : item)),
                }))}
              <div class="grid gap-2 sm:grid-cols-[minmax(0,1fr)_11rem_minmax(0,1fr)_auto]">
                <Input
                  class="font-mono"
                  value={property.key}
                  oninput={(event) => setProperty({ key: event.currentTarget.value })}
                  placeholder="plan"
                  aria-label="Property"
                  required
                /><Select
                  aria-label="Operator"
                  value={property.operator}
                  options={operatorOptions}
                  onChange={(operator) => setProperty({ operator })}
                />
                {#if valueless(property.operator)}<span class="hidden sm:block"></span>{:else}
                  <Input
                    value={property.value}
                    oninput={(event) => setProperty({ value: event.currentTarget.value })}
                    placeholder={listed(property.operator) ? "pro, team" : numeric(property.operator) ? "10" : "Value"}
                    aria-label="Value"
                  />
                {/if}
                <Button
                  type="button"
                  onclick={() =>
                    setCondition(index, { properties: condition.properties.filter((_, other) => other !== at) })}
                >
                  Remove
                </Button>
              </div>
            {/each}
            {#if condition.properties.some((property) => listed(property.operator))}<p
                class="text-[0.75rem] text-[var(--ui-fg-faint)]"
              >
                Equals and does not equal take a comma-separated list.
              </p>
            {/if}
          </div>
        {/if}
        <Button
          type="button"
          size="sm"
          onclick={() =>
            setCondition(index, { properties: [...condition.properties, { key: "", operator: "exact", value: "" }] })}
        >
          Add property
        </Button>
      </div>
    {/each}
    <Button type="button" size="sm" onclick={() => update({ conditions: [...draft.conditions, emptyCondition] })}>
      Add condition
    </Button><FieldMessage message={fieldsUnder(fields, "conditions")} />
  </section>
  <section class="space-y-2">
    <h3 class="field-label">
      <span>Variants</span>{#if draft.variants.length > 0}<span
          class={sum === 100
            ? "ml-auto text-[0.6875rem] font-normal"
            : "ml-auto text-[0.6875rem] font-normal text-[var(--ui-error)]"}
        >
          Sum {sum}% of 100%
        </span>{:else}<span class="ml-auto text-[0.6875rem] font-normal">None: the flag is true or false</span>{/if}
    </h3>
    {#each draft.variants as variant, index}
      <div class="space-y-2 rounded-md border border-[var(--ui-divider)] p-3">
        <div class="grid grid-cols-[minmax(0,1fr)_6rem_auto] gap-2">
          <Input
            class="font-mono"
            value={variant.key}
            oninput={(event) => setVariant(index, { key: event.currentTarget.value })}
            placeholder="control"
            aria-label="Variant key"
            required
          /><Input
            inputmode="decimal"
            value={variant.rollout}
            oninput={(event) => setVariant(index, { rollout: event.currentTarget.value })}
            aria-label="Variant percentage"
            placeholder="%"
          /><Button
            type="button"
            onclick={() => {
              const variants = draft.variants.filter((_, at) => at !== index);
              const conditions = draft.conditions.map((condition) =>
                condition.variant === variant.key.trim() ? { ...condition, variant: "" } : condition,
              );
              update({ variants, conditions });
            }}
          >
            Remove
          </Button>
        </div>
        <Textarea
          class="font-mono text-[0.75rem]"
          rows={2}
          value={variant.payload}
          oninput={(event) => setVariant(index, { payload: event.currentTarget.value })}
          placeholder={'Payload, optional JSON: {"color": "green"}'}
          aria-label={`Payload of ${variant.key || "the variant"}`}
        />
      </div>
    {/each}
    <Button
      type="button"
      size="sm"
      onclick={() =>
        update({
          // A flag has no variants or at least two, so the first click adds a pair.
          variants:
            draft.variants.length === 0
              ? [
                  { key: "control", rollout: "50", payload: "" },
                  { key: "test", rollout: "50", payload: "" },
                ]
              : [...draft.variants, { key: "", rollout: "0", payload: "" }],
        })}
    >
      Add variant
    </Button><FieldMessage message={fieldsUnder(fields, "variants")} />
  </section>
  {#if draft.variants.length === 0}
    <Field label="Payload" hint="Optional JSON, sent when the flag is true">
      <Textarea
        class="font-mono text-[0.75rem]"
        rows={3}
        value={draft.payload}
        oninput={(event) => update({ payload: event.currentTarget.value })}
        placeholder={'{"color": "green"}'}
      />
    </Field>
  {/if}
  <FieldMessage message={fieldsUnder(fields, "payloads")} />
  {#each otherFields as [key, message]}<p class="field-error">
      {key}: {message}
    </p>
  {/each}
  <ErrorText error={Object.keys(fields).length > 0 ? null : save.error} />
  <div class="flex justify-end gap-2 pt-2">
    <Button type="button" onclick={onDone}>Cancel</Button><Button
      type="submit"
      variant="primary"
      disabled={save.isPending}
    >
      {#if save.isPending}
        <Spinner />Saving…{:else}{flag ? "Save flag" : "Create flag"}{/if}
    </Button>
  </div>
</form>

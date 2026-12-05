import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { Link } from "react-router";
import { toast } from "sonner";
import { type Column, DataTable } from "@/components/data-table";
import { Button, CardText, ConfirmDialog, Dialog, ErrorText, Field, Input, LayerCard, RowActions, Select, Spinner, Switch, Textarea } from "@/components/ui";
import {
  ApiError,
  type Flag,
  type FlagCondition,
  type FlagInput,
  FLAG_OPERATORS,
  type FlagOperator,
  type FlagProperty,
  type InsightSite,
  createFlag,
  deleteFlag,
  listFlags,
  updateFlag,
} from "@/lib/api";
import { useCanEdit } from "@/lib/me";
import { epochIso, fullTime, timeAgo } from "@/lib/utils";

const operatorLabels: Record<FlagOperator, string> = {
  exact: "equals",
  is_not: "does not equal",
  icontains: "contains",
  not_icontains: "does not contain",
  regex: "matches regex",
  not_regex: "does not match regex",
  gt: "greater than",
  gte: "at least",
  lt: "less than",
  lte: "at most",
  is_set: "is set",
  is_not_set: "is not set",
};
const operatorOptions = FLAG_OPERATORS.map((operator) => ({ value: operator, label: operatorLabels[operator] }));
const valueless = (operator: FlagOperator) => operator === "is_set" || operator === "is_not_set";
const listed = (operator: FlagOperator) => operator === "exact" || operator === "is_not";
const numeric = (operator: FlagOperator) => operator === "gt" || operator === "gte" || operator === "lt" || operator === "lte";

/** The form keeps what the user typed. `parseDraft` turns it into the API body. */
type PropertyDraft = { key: string; operator: FlagOperator; value: string };
type ConditionDraft = { rollout: string; variant: string; properties: PropertyDraft[] };
type VariantDraft = { key: string; rollout: string; payload: string };
type Draft = {
  key: string;
  description: string;
  active: boolean;
  conditions: ConditionDraft[];
  variants: VariantDraft[];
  /** The payload of `true`, for a flag without variants. */
  payload: string;
};

const emptyCondition: ConditionDraft = { rollout: "100", variant: "", properties: [] };
const emptyDraft: Draft = { key: "", description: "", active: true, conditions: [emptyCondition], variants: [], payload: "" };

function payloadText(payloads: Record<string, unknown>, value: string) {
  return value in payloads ? JSON.stringify(payloads[value], null, 2) : "";
}

function draftFrom(flag: Flag): Draft {
  return {
    key: flag.key,
    description: flag.description,
    active: flag.active,
    conditions: flag.conditions.map((condition) => ({
      rollout: condition.rollout_percentage == null ? "" : String(condition.rollout_percentage),
      variant: condition.variant ?? "",
      properties: condition.properties.map((property) => ({
        key: property.key,
        operator: property.operator,
        value: Array.isArray(property.value) ? property.value.join(", ") : property.value == null ? "" : String(property.value),
      })),
    })),
    variants: flag.variants.map((variant) => ({ key: variant.key, rollout: String(variant.rollout_percentage), payload: payloadText(flag.payloads, variant.key) })),
    payload: flag.variants.length === 0 ? payloadText(flag.payloads, "true") : "",
  };
}

function propertyFrom(draft: PropertyDraft): FlagProperty {
  const key = draft.key.trim();
  if (valueless(draft.operator)) return { key, operator: draft.operator };
  const value = draft.value.trim();
  if (listed(draft.operator)) return { key, operator: draft.operator, value: value.split(",").map((part) => part.trim()).filter(Boolean) };
  if (numeric(draft.operator) && value !== "" && Number.isFinite(Number(value))) return { key, operator: draft.operator, value: Number(value) };
  return { key, operator: draft.operator, value: draft.value };
}

function percent(text: string) {
  const value = Number(text.trim());
  return text.trim() !== "" && Number.isFinite(value) && value >= 0 && value <= 100 ? value : null;
}

/** Returns the body, or errors keyed by the server's field names, for what the form can check before it sends. */
function parseDraft(draft: Draft): { input: FlagInput } | { errors: Record<string, string> } {
  const errors: Record<string, string> = {};
  const variantKeys = draft.variants.map((variant) => variant.key.trim());
  const conditions: FlagCondition[] = draft.conditions.map((condition, index) => {
    const rollout = condition.rollout.trim() === "" ? null : percent(condition.rollout);
    if (condition.rollout.trim() !== "" && rollout == null) errors.conditions = `Condition ${index + 1}: rollout must be a number from 0 to 100.`;
    if (condition.variant && !variantKeys.includes(condition.variant)) errors.conditions = `Condition ${index + 1}: the variant ${condition.variant} no longer exists.`;
    return { properties: condition.properties.map(propertyFrom), rollout_percentage: rollout, variant: condition.variant || null };
  });
  const variants = draft.variants.map((variant) => ({ key: variant.key.trim(), rollout_percentage: percent(variant.rollout) ?? Number.NaN }));
  if (variants.some((variant) => Number.isNaN(variant.rollout_percentage))) errors.variants = "Each variant needs a percentage from 0 to 100.";
  else if (variants.length > 0 && variantSum(draft.variants) !== 100) errors.variants = "The variant percentages must sum to 100.";
  const payloads: Record<string, unknown> = {};
  const texts = draft.variants.length > 0 ? draft.variants.map((variant) => [variant.key.trim(), variant.payload]) : [["true", draft.payload]];
  for (const [value, text] of texts) {
    if (text.trim() === "") continue;
    try {
      payloads[value] = JSON.parse(text);
    } catch {
      errors.payloads = `The payload of ${value || "a variant"} is not valid JSON.`;
    }
  }
  if (Object.keys(errors).length > 0) return { errors };
  return { input: { key: draft.key.trim(), description: draft.description.trim(), active: draft.active, conditions, variants, payloads } };
}

function variantSum(variants: VariantDraft[]) {
  return variants.reduce((sum, variant) => sum + (Number(variant.rollout) || 0), 0);
}

/** Whether a server field name is `name` or under it, such as `conditions[0].properties[1].value` under `conditions`. */
const isUnder = (key: string, name: string) => key === name || key.startsWith(`${name}.`) || key.startsWith(`${name}[`);

function fieldsUnder(fields: Record<string, string>, name: string) {
  const messages = Object.entries(fields)
    .filter(([key]) => isUnder(key, name))
    .map(([, message]) => message);
  return messages.length > 0 ? messages.join(" ") : undefined;
}

const formFields = ["key", "description", "active", "conditions", "variants", "payloads"];

function FieldMessage({ message }: { message?: string }) {
  return message ? <p className="field-error">{message}</p> : null;
}

const asInput = (flag: Flag): FlagInput => ({
  key: flag.key,
  description: flag.description,
  active: flag.active,
  conditions: flag.conditions,
  variants: flag.variants,
  payloads: flag.payloads,
});

export function FeatureFlagsCard({ site }: { site: InsightSite }) {
  const client = useQueryClient();
  const canEdit = useCanEdit();
  const queryKey = ["site-flags", site.id];
  const flags = useQuery({ queryKey, queryFn: () => listFlags(site.id) });
  const [editing, setEditing] = useState<Flag | "new" | null>(null);
  const [deleting, setDeleting] = useState<Flag | null>(null);
  const toggle = useMutation({
    mutationFn: (flag: Flag) => updateFlag(site.id, flag.id, { ...asInput(flag), active: !flag.active }),
    onSuccess: (flag) => {
      toast.success(`${flag.key} ${flag.active ? "turned on" : "turned off"}`);
      return client.invalidateQueries({ queryKey });
    },
    onError: (error) => toast.error(error.message),
  });
  const remove = useMutation({
    mutationFn: (flag: Flag) => deleteFlag(site.id, flag.id),
    onSuccess: async () => {
      setDeleting(null);
      await client.invalidateQueries({ queryKey });
    },
  });
  const columns: Column<Flag>[] = [
    {
      key: "key",
      header: "Key",
      sort: (flag) => flag.key,
      cell: (flag) => (
        <div className="min-w-0">
          {canEdit ? (
            <button type="button" className="row-link font-mono text-[0.75rem]" onClick={() => setEditing(flag)}>{flag.key}</button>
          ) : (
            <span className="font-mono text-[0.75rem] text-[var(--ui-fg)]">{flag.key}</span>
          )}
          {flag.description ? <p className="truncate text-[0.75rem] text-[var(--ui-fg-faint)]">{flag.description}</p> : null}
        </div>
      ),
    },
    {
      key: "active",
      header: "Active",
      sort: (flag) => (flag.active ? 1 : 0),
      stopRowClick: true,
      cell: (flag) => (
        <Switch
          aria-label={`${flag.key} active`}
          checked={flag.active}
          disabled={!canEdit || (toggle.isPending && toggle.variables?.id === flag.id)}
          onCheckedChange={() => toggle.mutate(flag)}
        />
      ),
    },
    {
      key: "read",
      header: "Last read",
      className: "hidden sm:table-cell",
      sort: (flag) => flag.last_called_at,
      cell: (flag) => (flag.last_called_at == null ? "never" : <time dateTime={epochIso(flag.last_called_at)} title={fullTime(epochIso(flag.last_called_at))}>{timeAgo(epochIso(flag.last_called_at))}</time>),
    },
    {
      key: "calls",
      header: "Calls",
      className: "hidden md:table-cell",
      sort: (flag) => flag.calls.reduce((sum, call) => sum + call.count, 0),
      cell: (flag) =>
        flag.calls.length === 0 ? (
          "-"
        ) : (
          <span className="flex flex-wrap gap-x-3 gap-y-0.5 font-mono text-[0.75rem]">
            {flag.calls.map((call) => (
              <span key={call.value}>
                <span className="text-[var(--ui-fg-faint)]">{call.value}</span> {call.count.toLocaleString()}
              </span>
            ))}
          </span>
        ),
    },
  ];
  const actionsColumn: Column<Flag> = {
    key: "actions",
    header: "Actions",
    className: "text-right",
    stopRowClick: true,
    cell: (flag) => (
      <RowActions label={flag.key} actions={[
        { label: "Edit", onSelect: () => setEditing(flag) },
        { label: "Delete", danger: true, onSelect: () => setDeleting(flag) },
      ]} />
    ),
  };
  const rows = flags.data ?? [];
  return (
    <LayerCard
      className="lg:col-span-2"
      title="Feature flags"
      description="PostHog SDKs read these flags with the site's public id. Inactive flags are left out of the answer."
      actions={canEdit ? <Button variant="primary" onClick={() => setEditing("new")}>New flag</Button> : null}
      flush
    >
      {flags.error ? <div className="px-4 pt-3"><ErrorText error={flags.error} /></div> : null}
      {rows.length === 0 && !flags.isLoading ? (
        <CardText title="No feature flags" body="Add a flag to roll a feature out to a share of users, or to turn it off without a deploy." />
      ) : (
        <DataTable columns={canEdit ? [...columns, actionsColumn] : columns} rows={rows} rowKey={(flag) => flag.id} loading={flags.isLoading} />
      )}
      <p className="border-t border-[var(--ui-divider)] px-4 py-3 text-[0.75rem] text-[var(--ui-fg-faint)]">
        Server SDKs can evaluate flags in process with a <Link className="row-link" to="/api-tokens?scope=flags:read">token with Feature flags read</Link> as
        the personal API key.
      </p>
      <Dialog
        open={canEdit && editing !== null}
        wide
        title={editing === "new" ? "New feature flag" : `Edit ${editing?.key ?? "flag"}`}
        description="A user gets the flag when every property of a condition matches and the user falls inside its rollout."
        onClose={() => setEditing(null)}
      >
        {editing ? <FlagForm key={editing === "new" ? "new" : editing.id} siteId={site.id} flag={editing === "new" ? undefined : editing} onDone={() => setEditing(null)} /> : null}
      </Dialog>
      <ConfirmDialog
        open={deleting !== null}
        title="Delete feature flag?"
        description={`${deleting?.key ?? "This flag"} and its usage counts are deleted. SDKs that still ask for it get no value.`}
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => deleting && remove.mutate(deleting)}
        onClose={() => {
          setDeleting(null);
          remove.reset();
        }}
      />
    </LayerCard>
  );
}

function FlagForm({ siteId, flag, onDone }: { siteId: string; flag?: Flag; onDone: () => void }) {
  const client = useQueryClient();
  const [draft, setDraft] = useState<Draft>(flag ? draftFrom(flag) : emptyDraft);
  const [fields, setFields] = useState<Record<string, string>>({});
  const save = useMutation({
    mutationFn: (input: FlagInput) => (flag ? updateFlag(siteId, flag.id, input) : createFlag(siteId, input)),
    onSuccess: async (saved) => {
      toast.success(flag ? `${saved.key} saved` : `${saved.key} created`);
      await client.invalidateQueries({ queryKey: ["site-flags", siteId] });
      onDone();
    },
    onError: (error) => setFields(error instanceof ApiError ? error.fields ?? {} : {}),
  });
  const update = (patch: Partial<Draft>) => setDraft((current) => ({ ...current, ...patch }));
  const setCondition = (index: number, patch: Partial<ConditionDraft>) =>
    update({ conditions: draft.conditions.map((condition, at) => (at === index ? { ...condition, ...patch } : condition)) });
  const setVariant = (index: number, patch: Partial<VariantDraft>) =>
    update({ variants: draft.variants.map((variant, at) => (at === index ? { ...variant, ...patch } : variant)) });

  function submit(event: FormEvent) {
    event.preventDefault();
    const parsed = parseDraft(draft);
    if ("errors" in parsed) {
      setFields(parsed.errors);
      return;
    }
    setFields({});
    save.mutate(parsed.input);
  }

  const variantOptions = [
    { value: "", label: "By variant split" },
    ...draft.variants.filter((variant) => variant.key.trim() !== "").map((variant) => ({ value: variant.key.trim(), label: variant.key.trim() })),
  ];
  const sum = variantSum(draft.variants);
  const otherFields = Object.entries(fields).filter(([key]) => !formFields.some((name) => isUnder(key, name)));
  return (
    <form className="space-y-5" onSubmit={submit}>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Key" hint="A-Z a-z 0-9 _ -" error={fields.key}>
          <Input required className="font-mono" value={draft.key} onChange={(event) => update({ key: event.target.value })} placeholder="new-checkout" maxLength={200} />
        </Field>
        <Field label="Description" error={fields.description}>
          <Input value={draft.description} onChange={(event) => update({ description: event.target.value })} placeholder="Optional" />
        </Field>
      </div>
      <div className="flex items-center gap-2 text-[0.8125rem] font-medium text-[var(--ui-fg-dim)]">
        <Switch aria-label="Active" checked={draft.active} onCheckedChange={(active) => update({ active })} />
        {draft.active ? "Active: SDKs get the flag" : "Inactive: SDKs do not get the flag"}
      </div>

      <section className="space-y-2">
        <h3 className="field-label"><span>Release conditions</span><span className="ml-auto text-[0.6875rem] font-normal">A user gets the flag from the first condition that matches</span></h3>
        {draft.conditions.map((condition, index) => (
          <div key={index} className="space-y-3 rounded-md border border-[var(--ui-divider)] p-3">
            <div className="flex flex-wrap items-end gap-3">
              <span className="pb-1.5 text-[0.75rem] font-medium text-[var(--ui-fg-faint)]">Condition {index + 1}</span>
              <div className="w-32">
                <Field label="Rollout" hint="%">
                  <Input inputMode="decimal" value={condition.rollout} onChange={(event) => setCondition(index, { rollout: event.target.value })} placeholder="100" />
                </Field>
              </div>
              {draft.variants.length > 0 ? (
                <div className="w-52">
                  <Field label="Variant">
                    <Select aria-label="Variant" value={condition.variant} options={variantOptions} onChange={(variant) => setCondition(index, { variant })} />
                  </Field>
                </div>
              ) : null}
              {draft.conditions.length > 1 ? (
                <Button type="button" className="ml-auto" onClick={() => update({ conditions: draft.conditions.filter((_, at) => at !== index) })}>Remove condition</Button>
              ) : null}
            </div>
            {condition.properties.length === 0 ? (
              <p className="text-[0.75rem] text-[var(--ui-fg-faint)]">No properties: every user inside the rollout matches.</p>
            ) : (
              <div className="space-y-2">
                {condition.properties.map((property, at) => {
                  const setProperty = (patch: Partial<PropertyDraft>) =>
                    setCondition(index, { properties: condition.properties.map((item, other) => (other === at ? { ...item, ...patch } : item)) });
                  return (
                    <div key={at} className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_11rem_minmax(0,1fr)_auto]">
                      <Input className="font-mono" value={property.key} onChange={(event) => setProperty({ key: event.target.value })} placeholder="plan" aria-label="Property" required />
                      <Select aria-label="Operator" value={property.operator} options={operatorOptions} onChange={(operator) => setProperty({ operator })} />
                      {valueless(property.operator) ? (
                        <span className="hidden sm:block" />
                      ) : (
                        <Input
                          value={property.value}
                          onChange={(event) => setProperty({ value: event.target.value })}
                          placeholder={listed(property.operator) ? "pro, team" : numeric(property.operator) ? "10" : "Value"}
                          aria-label="Value"
                        />
                      )}
                      <Button type="button" onClick={() => setCondition(index, { properties: condition.properties.filter((_, other) => other !== at) })}>Remove</Button>
                    </div>
                  );
                })}
                {condition.properties.some((property) => listed(property.operator)) ? (
                  <p className="text-[0.75rem] text-[var(--ui-fg-faint)]">Equals and does not equal take a comma-separated list.</p>
                ) : null}
              </div>
            )}
            <Button type="button" size="sm" onClick={() => setCondition(index, { properties: [...condition.properties, { key: "", operator: "exact", value: "" }] })}>
              Add property
            </Button>
          </div>
        ))}
        <Button type="button" size="sm" onClick={() => update({ conditions: [...draft.conditions, emptyCondition] })}>Add condition</Button>
        <FieldMessage message={fieldsUnder(fields, "conditions")} />
      </section>

      <section className="space-y-2">
        <h3 className="field-label">
          <span>Variants</span>
          {draft.variants.length > 0 ? (
            <span className={sum === 100 ? "ml-auto text-[0.6875rem] font-normal" : "ml-auto text-[0.6875rem] font-normal text-[var(--ui-error)]"}>Sum {sum}% of 100%</span>
          ) : (
            <span className="ml-auto text-[0.6875rem] font-normal">None: the flag is true or false</span>
          )}
        </h3>
        {draft.variants.map((variant, index) => (
          <div key={index} className="space-y-2 rounded-md border border-[var(--ui-divider)] p-3">
            <div className="grid grid-cols-[minmax(0,1fr)_6rem_auto] gap-2">
              <Input className="font-mono" value={variant.key} onChange={(event) => setVariant(index, { key: event.target.value })} placeholder="control" aria-label="Variant key" required />
              <Input inputMode="decimal" value={variant.rollout} onChange={(event) => setVariant(index, { rollout: event.target.value })} aria-label="Variant percentage" placeholder="%" />
              <Button
                type="button"
                onClick={() => {
                  const variants = draft.variants.filter((_, at) => at !== index);
                  const conditions = draft.conditions.map((condition) => (condition.variant === variant.key.trim() ? { ...condition, variant: "" } : condition));
                  update({ variants, conditions });
                }}
              >
                Remove
              </Button>
            </div>
            <Textarea
              className="font-mono text-[0.75rem]"
              rows={2}
              value={variant.payload}
              onChange={(event) => setVariant(index, { payload: event.target.value })}
              placeholder='Payload, optional JSON: {"color": "green"}'
              aria-label={`Payload of ${variant.key || "the variant"}`}
            />
          </div>
        ))}
        <Button
          type="button"
          size="sm"
          onClick={() =>
            update({
              // A flag has no variants or at least two, so the first click adds a pair.
              variants: draft.variants.length === 0
                ? [{ key: "control", rollout: "50", payload: "" }, { key: "test", rollout: "50", payload: "" }]
                : [...draft.variants, { key: "", rollout: "0", payload: "" }],
            })
          }
        >
          Add variant
        </Button>
        <FieldMessage message={fieldsUnder(fields, "variants")} />
      </section>

      {draft.variants.length === 0 ? (
        <Field label="Payload" hint="Optional JSON, sent when the flag is true">
          <Textarea className="font-mono text-[0.75rem]" rows={3} value={draft.payload} onChange={(event) => update({ payload: event.target.value })} placeholder='{"color": "green"}' />
        </Field>
      ) : null}
      <FieldMessage message={fieldsUnder(fields, "payloads")} />
      {otherFields.map(([key, message]) => <p key={key} className="field-error">{key}: {message}</p>)}
      <ErrorText error={Object.keys(fields).length > 0 ? null : save.error} />
      <div className="flex justify-end gap-2 pt-2">
        <Button type="button" onClick={onDone}>Cancel</Button>
        <Button type="submit" variant="primary" disabled={save.isPending}>{save.isPending ? <><Spinner />Saving…</> : flag ? "Save flag" : "Create flag"}</Button>
      </div>
    </form>
  );
}

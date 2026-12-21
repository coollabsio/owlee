import type { Flag } from "@/lib/api";
import type { FlagCondition } from "@/lib/api";
import type { FlagInput } from "@/lib/api";
import { FLAG_OPERATORS } from "@/lib/api";
import type { FlagOperator } from "@/lib/api";
import type { FlagProperty } from "@/lib/api";
export const operatorLabels: Record<FlagOperator, string> = {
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
export const operatorOptions = FLAG_OPERATORS.map((operator) => ({ value: operator, label: operatorLabels[operator] }));
export const valueless = (operator: FlagOperator) => operator === "is_set" || operator === "is_not_set";
export const listed = (operator: FlagOperator) => operator === "exact" || operator === "is_not";
export const numeric = (operator: FlagOperator) =>
  operator === "gt" || operator === "gte" || operator === "lt" || operator === "lte";
export type PropertyDraft = { key: string; operator: FlagOperator; value: string };
export type ConditionDraft = { rollout: string; variant: string; properties: PropertyDraft[] };
export type VariantDraft = { key: string; rollout: string; payload: string };
export type Draft = {
  key: string;
  description: string;
  active: boolean;
  conditions: ConditionDraft[];
  variants: VariantDraft[];
  /** The payload of `true`, for a flag without variants. */
  payload: string;
};
export const emptyCondition: ConditionDraft = { rollout: "100", variant: "", properties: [] };
export const emptyDraft: Draft = {
  key: "",
  description: "",
  active: true,
  conditions: [emptyCondition],
  variants: [],
  payload: "",
};
export function payloadText(payloads: Record<string, unknown>, value: string) {
  return value in payloads ? JSON.stringify(payloads[value], null, 2) : "";
}
export function draftFrom(flag: Flag): Draft {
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
        value: Array.isArray(property.value)
          ? property.value.join(", ")
          : property.value == null
            ? ""
            : String(property.value),
      })),
    })),
    variants: flag.variants.map((variant) => ({
      key: variant.key,
      rollout: String(variant.rollout_percentage),
      payload: payloadText(flag.payloads, variant.key),
    })),
    payload: flag.variants.length === 0 ? payloadText(flag.payloads, "true") : "",
  };
}
export function propertyFrom(draft: PropertyDraft): FlagProperty {
  const key = draft.key.trim();
  if (valueless(draft.operator)) return { key, operator: draft.operator };
  const value = draft.value.trim();
  if (listed(draft.operator))
    return {
      key,
      operator: draft.operator,
      value: value
        .split(",")
        .map((part) => part.trim())
        .filter(Boolean),
    };
  if (numeric(draft.operator) && value !== "" && Number.isFinite(Number(value)))
    return { key, operator: draft.operator, value: Number(value) };
  return { key, operator: draft.operator, value: draft.value };
}
export function percent(text: string) {
  const value = Number(text.trim());
  return text.trim() !== "" && Number.isFinite(value) && value >= 0 && value <= 100 ? value : null;
}
export function parseDraft(draft: Draft): { input: FlagInput } | { errors: Record<string, string> } {
  const errors: Record<string, string> = {};
  const variantKeys = draft.variants.map((variant) => variant.key.trim());
  const conditions: FlagCondition[] = draft.conditions.map((condition, index) => {
    const rollout = condition.rollout.trim() === "" ? null : percent(condition.rollout);
    if (condition.rollout.trim() !== "" && rollout == null)
      errors.conditions = `Condition ${index + 1}: rollout must be a number from 0 to 100.`;
    if (condition.variant && !variantKeys.includes(condition.variant))
      errors.conditions = `Condition ${index + 1}: the variant ${condition.variant} no longer exists.`;
    return {
      properties: condition.properties.map(propertyFrom),
      rollout_percentage: rollout,
      variant: condition.variant || null,
    };
  });
  const variants = draft.variants.map((variant) => ({
    key: variant.key.trim(),
    rollout_percentage: percent(variant.rollout) ?? Number.NaN,
  }));
  if (variants.some((variant) => Number.isNaN(variant.rollout_percentage)))
    errors.variants = "Each variant needs a percentage from 0 to 100.";
  else if (variants.length > 0 && variantSum(draft.variants) !== 100)
    errors.variants = "The variant percentages must sum to 100.";
  const payloads: Record<string, unknown> = {};
  const texts =
    draft.variants.length > 0
      ? draft.variants.map((variant) => [variant.key.trim(), variant.payload])
      : [["true", draft.payload]];
  for (const [value, text] of texts) {
    if (text.trim() === "") continue;
    try {
      payloads[value] = JSON.parse(text);
    } catch {
      errors.payloads = `The payload of ${value || "a variant"} is not valid JSON.`;
    }
  }
  if (Object.keys(errors).length > 0) return { errors };
  return {
    input: {
      key: draft.key.trim(),
      description: draft.description.trim(),
      active: draft.active,
      conditions,
      variants,
      payloads,
    },
  };
}
export function variantSum(variants: VariantDraft[]) {
  return variants.reduce((sum, variant) => sum + (Number(variant.rollout) || 0), 0);
}
export const isUnder = (key: string, name: string) =>
  key === name || key.startsWith(`${name}.`) || key.startsWith(`${name}[`);
export function fieldsUnder(fields: Record<string, string>, name: string) {
  const messages = Object.entries(fields)
    .filter(([key]) => isUnder(key, name))
    .map(([, message]) => message);
  return messages.length > 0 ? messages.join(" ") : undefined;
}
export const formFields = ["key", "description", "active", "conditions", "variants", "payloads"];
export const asInput = (flag: Flag): FlagInput => ({
  key: flag.key,
  description: flag.description,
  active: flag.active,
  conditions: flag.conditions,
  variants: flag.variants,
  payloads: flag.payloads,
});

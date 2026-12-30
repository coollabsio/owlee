import { API_PRODUCTS, type ApiScope, SCOPE_ACCESSES, type ScopeAccess, type ScopeGroup } from "./api";

export type TokenTemplate = "read" | "write" | "full" | "sourcemaps";

export const TOKEN_TEMPLATES: { value: TokenTemplate; label: string; description: string; editorOnly?: boolean }[] = [
  { value: "read", label: "Read only", description: "See data, change nothing" },
  { value: "write", label: "Read and write", description: "Create and change, no deletes", editorOnly: true },
  { value: "full", label: "Full access", description: "All your role can do", editorOnly: true },
  { value: "sourcemaps", label: "CI: source maps", description: "Only upload source maps", editorOnly: true },
];

const HIGHEST_ACCESS: Record<Exclude<TokenTemplate, "sourcemaps">, ScopeAccess> = { read: "read", write: "write", full: "admin" };

type ProductRow = (typeof API_PRODUCTS)[number];
export type TokenFeature = "all" | ScopeGroup;

/** The product groups a template can be narrowed to. */
const FEATURE_GROUPS = [...new Set(API_PRODUCTS.map((row) => row.group))].filter((group) => group !== "Instance");
export const TOKEN_FEATURES: { value: TokenFeature; label: string }[] = [
  { value: "all", label: "All" },
  ...FEATURE_GROUPS.map((group) => ({ value: group, label: group })),
];

/** Adds or removes a feature. The last one stays, so that a click never widens the token back to every feature. */
export function toggleFeature(features: readonly TokenFeature[], feature: TokenFeature): TokenFeature[] {
  if (feature === "all") return ["all"];
  if (!features.includes(feature)) return [...features.filter((other) => other !== "all"), feature];
  return features.length === 1 ? [...features] : features.filter((other) => other !== feature);
}

/**
 * The scopes a template grants on the `rows` of `features`. The token stores these scopes, not the template, so a later
 * product never widens it. Instance admin is never in a template: only a customized token grants it.
 */
export function templateScopes(template: TokenTemplate, rows: readonly ProductRow[], features: readonly TokenFeature[]): ApiScope[] {
  if (template === "sourcemaps") return ["sourcemaps:write"];
  const highest = SCOPE_ACCESSES.indexOf(HIGHEST_ACCESS[template]);
  return rows
    .filter((row) => row.product !== "admin" && (features.includes("all") || features.includes(row.group)))
    .flatMap((row) => row.accesses.filter((access) => SCOPE_ACCESSES.indexOf(access) <= highest).map((access): ApiScope => `${row.product}:${access}`));
}

const ACCESS_VERBS: Record<ScopeAccess, string> = { read: "Can read", write: "Can change", delete: "Can delete", admin: "Can administer" };

const DELETE_RISKS: Partial<Record<ApiScope, string>> = {
  "projects:delete": "projects",
  "members:delete": "members",
  "workspace:delete": "this workspace",
  "admin:delete": "accounts of this instance",
};

/** What the scopes allow, in words: the products of each access, and the grants that do the most harm in wrong hands. */
export function describeScopes(scopes: readonly ApiScope[]) {
  const lines = SCOPE_ACCESSES.flatMap((access) => {
    const possible = API_PRODUCTS.filter((row) => row.product !== "admin" && row.accesses.includes(access));
    const granted = possible.filter((row) => scopes.includes(`${row.product}:${access}`));
    // Few products have admin, so "all products" would say too much there.
    const products = access !== "admin" && granted.length === possible.length ? ["all products"] : granted.map((row) => row.label);
    if (scopes.includes(`admin:${access}`)) products.push("Instance admin");
    return products.length > 0 ? [{ label: ACCESS_VERBS[access], products: products.join(", ") }] : [];
  });
  const deletes = (Object.keys(DELETE_RISKS) as ApiScope[]).filter((scope) => scopes.includes(scope)).map((scope) => DELETE_RISKS[scope]!);
  const warnings = [
    ...(deletes.length > 0 ? [`Can delete ${new Intl.ListFormat("en").format(deletes)}.`] : []),
    ...(scopes.includes("members:write") ? ["Can invite people and change their roles."] : []),
  ];
  return { lines, warnings, readOnly: scopes.length > 0 && scopes.every((scope) => scope.endsWith(":read")) };
}

/**
 * A short name for the scopes of a stored token: its template and features, or the products of a customized token.
 * `limited` is a token limited to projects or apps. It still matches a template without the scopes that the role or the
 * limit of its creator left out.
 */
export function scopesLabel(scopes: readonly ApiScope[], limited: boolean): string {
  const rows = API_PRODUCTS.filter((row) => scopes.some((scope) => scope.startsWith(`${row.product}:`)));
  const groups = FEATURE_GROUPS.filter((group) => rows.some((row) => row.group === group));
  const template = TOKEN_TEMPLATES.find(({ value }) => {
    const granted = templateScopes(value, API_PRODUCTS, groups);
    return scopes.every((scope) => granted.includes(scope)) && granted.every((scope) => scopes.includes(scope) || canBeLeftOut(scope, limited));
  });
  if (!template) return `Custom: ${rows.length > 3 ? `${rows.length} products` : rows.map((row) => row.label).join(", ")}`;
  if (template.value === "sourcemaps" || groups.length === FEATURE_GROUPS.length) return template.label;
  return `${template.label}: ${groups.join(", ")}`;
}

function canBeLeftOut(scope: ApiScope, limited: boolean) {
  const [product, access] = scope.split(":") as [ProductRow["product"], ScopeAccess];
  const row = API_PRODUCTS.find((candidate) => candidate.product === product)!;
  return row.editorOnly === true || row.ownerOnly?.includes(access) === true || (limited && row.workspaceWide?.includes(access) === true);
}

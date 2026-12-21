import type { ApiScope } from "@/lib/api";
import { SCOPE_ACCESSES } from "@/lib/api";
import type { ScopeAccess } from "@/lib/api";
import type { ScopeGroup } from "@/lib/api";
import type { ScopeProduct } from "@/lib/api";
import type { TokenResources } from "@/lib/api";
export type AccessLevel = "none" | ScopeAccess;
export const LEVEL_LABELS: Record<AccessLevel, string> = {
  none: "No access",
  read: "Read",
  write: "Write",
  delete: "Delete",
  admin: "Admin",
};
export function levelSummary(row: AccessRow, level: AccessLevel): string {
  if (level === "none") return "No access.";
  const granted = row.accesses.filter((access) => SCOPE_ACCESSES.indexOf(access) <= SCOPE_ACCESSES.indexOf(level));
  const verbs = granted.map((access) => (access === "admin" ? "administer" : access));
  const list = verbs.length < 3 ? verbs.join(" and ") : `${verbs.slice(0, -1).join(", ")}, and ${verbs.at(-1)}`;
  return verbs.length > 1 && granted.length === row.accesses.length ? `Full access: can ${list}.` : `Can ${list}.`;
}
export function accessLevel(scopes: readonly ApiScope[], product: ScopeProduct): AccessLevel {
  return [...SCOPE_ACCESSES].reverse().find((access) => scopes.includes(`${product}:${access}`)) ?? "none";
}
export function withAccessLevel(scopes: readonly ApiScope[], row: AccessRow, level: AccessLevel): ApiScope[] {
  const granted =
    level === "none"
      ? []
      : row.accesses.filter((access) => SCOPE_ACCESSES.indexOf(access) <= SCOPE_ACCESSES.indexOf(level));
  return [
    ...scopes.filter((scope) => !scope.startsWith(`${row.product}:`)),
    ...granted.map((access): ApiScope => `${row.product}:${access}`),
  ];
}
export type AccessRow = {
  product: ScopeProduct;
  group: ScopeGroup;
  label: string;
  hint: string;
  accesses: readonly ScopeAccess[];
  editorOnly?: boolean;
  workspaceWide?: readonly ScopeAccess[];
  ownerOnly?: readonly ScopeAccess[];
};
export type AccessHolder = { member: boolean; owner: boolean; limited: boolean };
export function lockedReason(row: AccessRow, access: ScopeAccess, holder: AccessHolder): string | undefined {
  if (holder.member && row.editorOnly) return "Only workspace owners and admins can see this.";
  if (holder.member && access !== "read") return "Only workspace owners and admins can grant write, delete, or admin.";
  if (!holder.owner && row.ownerOnly?.includes(access)) return "Only the workspace owner can grant this.";
  if (holder.limited && row.workspaceWide?.includes(access))
    return "This covers the whole workspace. Choose all projects and apps to grant it.";
  return undefined;
}
export function usableScopes(
  scopes: readonly ApiScope[],
  rows: readonly AccessRow[],
  holder: AccessHolder,
): ApiScope[] {
  return scopes.filter((scope) => {
    const [product, access] = scope.split(":") as [ScopeProduct, ScopeAccess];
    const row = rows.find((candidate) => candidate.product === product);
    return row !== undefined && lockedReason(row, access, holder) === undefined;
  });
}
export type ResourceSelection = { all: boolean; projects: string[]; error_apps: string[] };
export const ALL_RESOURCES: ResourceSelection = { all: true, projects: [], error_apps: [] };
export function toTokenResources(selection: ResourceSelection): TokenResources {
  return selection.all ? null : { projects: selection.projects, error_apps: selection.error_apps };
}
export function isResourceSelectionEmpty(selection: ResourceSelection) {
  return !selection.all && selection.projects.length === 0 && selection.error_apps.length === 0;
}
export const toggle = (ids: string[], id: string, on: boolean) =>
  on ? [...ids, id] : ids.filter((other) => other !== id);

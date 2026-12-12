import { type ReactNode, useState } from "react";
import { InfoCircle } from "reicon-react";
import { Segmented } from "@/components/ui";
import { type ApiScope, type ErrorApp, type Project, SCOPE_ACCESSES, type ScopeAccess, type ScopeGroup, type ScopeProduct, type TokenResources } from "@/lib/api";

export type AccessLevel = "none" | ScopeAccess;

const LEVEL_LABELS: Record<AccessLevel, string> = { none: "No access", read: "Read", write: "Write", delete: "Delete", admin: "Admin" };

/** Names only the accesses the row grants, so a write-only row such as source maps does not say "read". */
function levelSummary(row: AccessRow, level: AccessLevel): string {
  if (level === "none") return "No access.";
  const granted = row.accesses.filter((access) => SCOPE_ACCESSES.indexOf(access) <= SCOPE_ACCESSES.indexOf(level));
  const verbs = granted.map((access) => (access === "admin" ? "administer" : access));
  const list = verbs.length < 3 ? verbs.join(" and ") : `${verbs.slice(0, -1).join(", ")}, and ${verbs.at(-1)}`;
  return verbs.length > 1 && granted.length === row.accesses.length ? `Full access: can ${list}.` : `Can ${list}.`;
}

/** The highest access the scopes grant on a product. Levels are hierarchical, so this is the whole picture. */
export function accessLevel(scopes: readonly ApiScope[], product: ScopeProduct): AccessLevel {
  return [...SCOPE_ACCESSES].reverse().find((access) => scopes.includes(`${product}:${access}`)) ?? "none";
}

/** Grants the row's accesses up to `level`. A product without read, such as source maps, gets only its own. */
function withAccessLevel(scopes: readonly ApiScope[], row: AccessRow, level: AccessLevel): ApiScope[] {
  const granted = level === "none" ? [] : row.accesses.filter((access) => SCOPE_ACCESSES.indexOf(access) <= SCOPE_ACCESSES.indexOf(level));
  return [...scopes.filter((scope) => !scope.startsWith(`${row.product}:`)), ...granted.map((access): ApiScope => `${row.product}:${access}`)];
}

/** A hint icon. The global icon tooltip shows the hint on hover; a tap or click opens it under the row, as touch screens have no hover. */
function InfoTip({ text, open, onToggle }: { text: string; open: boolean; onToggle: () => void }) {
  return (
    <button type="button" className="icon-button size-5!" aria-label={text} aria-expanded={open} onClick={onToggle}>
      <InfoCircle className="size-3.5" aria-hidden="true" />
    </button>
  );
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

/**
 * Who the token is for: `member` without write, delete, or editor-only products; `owner` with the owner-only accesses;
 * `limited` without workspace-wide accesses.
 */
export type AccessHolder = { member: boolean; owner: boolean; limited: boolean };

/** Why the holder cannot choose this access, or `undefined` when it can. The server rejects the same choices. */
export function lockedReason(row: AccessRow, access: ScopeAccess, holder: AccessHolder): string | undefined {
  if (holder.member && row.editorOnly) return "Only workspace owners and admins can see this.";
  if (holder.member && access !== "read") return "Only workspace owners and admins can grant write, delete, or admin.";
  if (!holder.owner && row.ownerOnly?.includes(access)) return "Only the workspace owner can grant this.";
  if (holder.limited && row.workspaceWide?.includes(access)) return "This covers the whole workspace. Choose all projects and apps to grant it.";
  return undefined;
}

/** The scopes without the ones the holder cannot use, for when the role or the resource limit changes. */
export function usableScopes(scopes: readonly ApiScope[], rows: readonly AccessRow[], holder: AccessHolder): ApiScope[] {
  return scopes.filter((scope) => {
    const [product, access] = scope.split(":") as [ScopeProduct, ScopeAccess];
    const row = rows.find((candidate) => candidate.product === product);
    return row !== undefined && lockedReason(row, access, holder) === undefined;
  });
}

/** One row per product with a No access / Read / Write / Delete / Admin choice, under a heading per group. Accesses the holder cannot use are disabled. */
export function AccessPicker({ rows, scopes, onChange, holder }: { rows: AccessRow[]; scopes: ApiScope[]; onChange: (scopes: ApiScope[]) => void; holder: AccessHolder }) {
  const groups = [...new Set(rows.map((row) => row.group))];
  return (
    <div className="flex flex-col gap-4">
      {groups.map((group) => (
        <div key={group} role="group" aria-label={group} className="flex flex-col gap-3">
          <span className="border-b border-[var(--ui-divider)] pb-1 text-[0.75rem] font-medium text-[var(--ui-fg-dim)]">{group}</span>
          {rows.filter((row) => row.group === group).map((row) => <AccessRowPicker key={row.product} row={row} scopes={scopes} onChange={onChange} holder={holder} />)}
        </div>
      ))}
    </div>
  );
}

function AccessRowPicker({ row, scopes, onChange, holder }: { row: AccessRow; scopes: ApiScope[]; onChange: (scopes: ApiScope[]) => void; holder: AccessHolder }) {
  const level = accessLevel(scopes, row.product);
  const [hintOpen, setHintOpen] = useState(false);
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span className="inline-flex items-center gap-1 text-[0.8125rem] font-medium text-[var(--ui-fg)]">
          {row.label}
          <InfoTip text={row.hint} open={hintOpen} onToggle={() => setHintOpen(!hintOpen)} />
        </span>
        <div className="ml-auto">
          <Segmented
            aria-label={`${row.label} access`}
            value={level}
            onChange={(next) => onChange(withAccessLevel(scopes, row, next))}
            options={(["none", ...row.accesses] as const).map((option) => {
              const locked = option === "none" ? undefined : lockedReason(row, option, holder);
              const included = option !== "none" && level !== "none" && SCOPE_ACCESSES.indexOf(option) < SCOPE_ACCESSES.indexOf(level);
              return { value: option, label: LEVEL_LABELS[option], disabled: locked !== undefined, included, title: locked };
            })}
          />
        </div>
      </div>
      {hintOpen ? <p className="-mt-1 text-[0.75rem] text-[var(--ui-fg-dim)]">{row.hint}</p> : null}
      <p className="-mt-2 text-right text-[0.75rem] text-[var(--ui-fg-faint)]">{levelSummary(row, level)}</p>
    </div>
  );
}

/** The form state of a resource limit. `all` keeps the lists, so clearing and re-checking it restores the selection. */
export type ResourceSelection = { all: boolean; projects: string[]; error_apps: string[] };

export const ALL_RESOURCES: ResourceSelection = { all: true, projects: [], error_apps: [] };

export function toTokenResources(selection: ResourceSelection): TokenResources {
  return selection.all ? null : { projects: selection.projects, error_apps: selection.error_apps };
}

export function isResourceSelectionEmpty(selection: ResourceSelection) {
  return !selection.all && selection.projects.length === 0 && selection.error_apps.length === 0;
}

function Check({ checked, disabled, onChange, children }: { checked: boolean; disabled?: boolean; onChange: (checked: boolean) => void; children: ReactNode }) {
  return (
    <label className="flex items-center gap-2 text-[0.8125rem] text-[var(--ui-fg)] has-disabled:text-[var(--ui-fg-dim)]">
      <input type="checkbox" className="size-4 shrink-0" checked={checked} disabled={disabled} onChange={(event) => onChange(event.target.checked)} />
      <span className="min-w-0 truncate">{children}</span>
    </label>
  );
}

const toggle = (ids: string[], id: string, on: boolean) => (on ? [...ids, id] : ids.filter((other) => other !== id));

/** Projects with their error apps nested under them. A checked project covers its apps, so they show checked and locked. */
export function ResourcePicker({
  projects,
  apps,
  value,
  onChange,
  loading,
}: {
  projects: Project[];
  apps: ErrorApp[];
  value: ResourceSelection;
  onChange: (value: ResourceSelection) => void;
  loading?: boolean;
}) {
  function setProject(project: string, on: boolean) {
    // The project now covers its apps, so their own entries would only linger as hidden picks.
    const ownApps = new Set(apps.filter((app) => app.projectId === project).map((app) => app.id));
    onChange({ ...value, projects: toggle(value.projects, project, on), error_apps: on ? value.error_apps.filter((id) => !ownApps.has(id)) : value.error_apps });
  }
  return (
    <div role="group" aria-label="Resources" className="flex flex-col gap-3">
      <Check checked={value.all} onChange={(all) => onChange({ ...value, all })}>All projects and apps, including future ones</Check>
      {value.all ? null : loading ? (
        <p className="text-[0.75rem] text-[var(--ui-fg-faint)]">Loading projects…</p>
      ) : (
        <div className="-mx-1 flex max-h-72 flex-col gap-3 overflow-y-auto px-1">
          {projects.map((project) => {
            const covered = value.projects.includes(project.id);
            const projectApps = apps.filter((app) => app.projectId === project.id);
            return (
              <div key={project.id} className="flex flex-col gap-2">
                <Check checked={covered} onChange={(on) => setProject(project.id, on)}>{project.name}</Check>
                {projectApps.length ? (
                  <div className="flex flex-col gap-2 pl-6">
                    {projectApps.map((app) => (
                      <Check
                        key={app.id}
                        checked={covered || value.error_apps.includes(app.id)}
                        disabled={covered}
                        onChange={(on) => onChange({ ...value, error_apps: toggle(value.error_apps, app.id, on) })}
                      >
                        {app.name}
                      </Check>
                    ))}
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

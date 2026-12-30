import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { Key } from "reicon-react";
import { useSearchParams } from "react-router";
import { ALL_RESOURCES, AccessPicker, Check, ResourcePicker, type ResourceSelection, isResourceSelectionEmpty, toTokenResources, usableScopes } from "@/components/scope-access";
import { SettingsView } from "@/components/settings-view";
import { CodeBlock } from "@/components/setup-guide";
import { Button, ConfirmDialog, CopyInput, Dialog, ErrorText, Field, Input, LayerCard, RowActions, Select, Spinner, StatusBadge } from "@/components/ui";
import {
  API_PRODUCTS,
  type ApiScope,
  type ApiToken,
  ApiError,
  api,
  createApiToken,
  type ErrorApp,
  listApiTokens,
  revokeApiToken,
  rotateApiToken,
  setApiTokenPaused,
  type TokenExpiry,
  type TokenResources,
} from "@/lib/api";
import { useAccess } from "@/app/me";
import { TOKEN_FEATURES, TOKEN_TEMPLATES, describeScopes, scopesLabel, templateScopes, toggleFeature, type TokenFeature, type TokenTemplate } from "@/lib/token-templates";
import { cn, timeAgo } from "@/lib/utils";
import { useListScope, useWorkspace } from "@/app/workspace";

const EXPIRY_OPTIONS: { value: string; label: string; days: TokenExpiry }[] = [
  { value: "7", label: "7 days", days: 7 },
  { value: "30", label: "30 days", days: 30 },
  { value: "90", label: "90 days", days: 90 },
  { value: "365", label: "1 year", days: 365 },
  { value: "never", label: "Never", days: null },
];

function formatDate(iso: string) {
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium" }).format(new Date(iso));
}

/** The plaintext of a token just created or rotated. */
type Issued = { name: string; token: string };

const isExpired = (token: ApiToken) => token.expires_at !== null && Date.parse(token.expires_at) <= Date.now();

/** Every project and error app in the workspace, whatever project the switcher shows. */
function useWorkspaceResources() {
  const { projects } = useWorkspace();
  const scope = useListScope({ allProjects: true });
  const apps = useQuery({ queryKey: scope.key("apps"), queryFn: () => api<ErrorApp[]>(scope.path("/api/error-apps")) });
  return { projects, apps: apps.data ?? [], loading: apps.isPending };
}

export function ApiTokensPage() {
  const origin = window.location.origin;
  const [params] = useSearchParams();
  // `?scope=sourcemaps:write` opens the form with that access chosen, for links from setup guides.
  const preset = API_PRODUCTS.flatMap(({ product, accesses }) => accesses.map((access): ApiScope => `${product}:${access}`)).find(
    (scope) => scope === params.get("scope"),
  );
  const [creating, setCreating] = useState(preset !== undefined);
  const [issued, setIssued] = useState<Issued | null>(null);
  return (
    <SettingsView title="API & MCP">
      <LayerCard title="MCP endpoint" info="Add this URL to your AI tool as a remote MCP server, with a token in the Authorization header.">
        <div className="flex flex-col gap-3">
          <CopyInput value={`${origin}/api/mcp`} label="Copy MCP endpoint" />
          <div className="flex flex-col gap-1">
            <span className="text-[0.75rem] text-[var(--ui-fg-dim)]">OpenAPI document of the token API, readable without a token</span>
            <CopyInput value={`${origin}/api/v1/openapi.json`} label="Copy OpenAPI URL" />
          </div>
          <p className="text-[0.75rem] text-[var(--ui-fg-faint)]">
            A token acts as you, with your current role in this workspace. Its access can narrow that, never widen it. If your role changes or you leave the workspace, the token follows.
          </p>
        </div>
      </LayerCard>
      <TokenList onCreate={() => setCreating(true)} onIssued={setIssued} />
      <CreateTokenDialog
        open={creating}
        defaultScope={preset}
        onClose={() => setCreating(false)}
        onIssued={(token) => {
          setCreating(false);
          setIssued(token);
        }}
      />
      <Dialog
        open={issued !== null}
        wide
        title={issued ? `${issued.name} is ready` : "Token"}
        description="Copy this token now. Owlee stores only its hash and cannot show it again."
        onClose={() => setIssued(null)}
        footer={<Button type="button" variant="highlighted" onClick={() => setIssued(null)}>Done</Button>}
      >
        {issued ? <IssuedToken token={issued.token} origin={origin} /> : null}
      </Dialog>
    </SettingsView>
  );
}

function CreateTokenDialog({
  open,
  defaultScope,
  onClose,
  onIssued,
}: {
  open: boolean;
  defaultScope?: ApiScope;
  onClose: () => void;
  onIssued: (issued: Issued) => void;
}) {
  const client = useQueryClient();
  const access = useAccess();
  const canGrantAll = access.editor;
  // Only an installation admin can grant the instance products, so the others never see them.
  const rows = API_PRODUCTS.filter((row) => access.admin || !row.installationAdminOnly);
  const resources = useWorkspaceResources();
  const [name, setName] = useState("");
  const [expiry, setExpiry] = useState("90");
  const [template, setTemplate] = useState<TokenTemplate>(defaultScope === "sourcemaps:write" ? "sourcemaps" : "read");
  const [features, setFeatures] = useState<TokenFeature[]>(["all"]);
  // The edited access. It takes the place of the template until the user chooses a card again.
  const [custom, setCustom] = useState<ApiScope[] | null>(defaultScope && defaultScope !== "sourcemaps:write" ? [defaultScope] : null);
  // The edits that a card replaced, so the user can get them back.
  const [replaced, setReplaced] = useState<ApiScope[] | null>(null);
  const [picking, setPicking] = useState(custom !== null);
  const [limit, setLimit] = useState<ResourceSelection>(ALL_RESOURCES);
  const holder = { member: !canGrantAll, owner: access.owner, limited: !limit.all };
  // A limited token cannot hold workspace-wide accesses, so they drop out here and the picker disables their levels.
  const chosen = custom ?? templateScopes(template, rows, features);
  const scopes = usableScopes(chosen, rows, holder);
  const leftOut = custom === null && usableScopes(chosen, rows, { ...holder, limited: false }).length > scopes.length;
  const summary = describeScopes(scopes);
  function chooseTemplate(next: TokenTemplate) {
    setReplaced(custom ?? replaced);
    setCustom(null);
    setTemplate(next);
  }
  function restoreEdits() {
    setCustom(replaced);
    setReplaced(null);
    setPicking(true);
  }
  const [fields, setFields] = useState<Record<string, string>>({});
  const save = useMutation({
    mutationFn: () =>
      createApiToken({
        name: name.trim(),
        scopes,
        expires_in_days: EXPIRY_OPTIONS.find((option) => option.value === expiry)!.days,
        resources: scopes.length === 0 ? null : toTokenResources(limit),
      }),
    onSuccess: async (token) => {
      onIssued({ name: token.name, token: token.token });
      setName("");
      setTemplate("read");
      setFeatures(["all"]);
      setCustom(null);
      setReplaced(null);
      setPicking(false);
      setLimit(ALL_RESOURCES);
      await client.invalidateQueries({ queryKey: ["api-tokens"] });
    },
    onError: (error) => setFields(error instanceof ApiError ? error.fields ?? {} : {}),
  });

  // The user is fixing this field, so its message and the failed request behind it go.
  function clearError(field: string) {
    setFields(Object.fromEntries(Object.entries(fields).filter(([key]) => key !== field)));
    save.reset();
  }

  const noResources = isResourceSelectionEmpty(limit);

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const missing: Record<string, string> = {};
    if (name.trim() === "") missing.name = "Enter a name for the token.";
    if (noResources) missing.resources = "Choose at least one project or app.";
    setFields(missing);
    if (missing.name) event.currentTarget.querySelector("input")?.focus();
    if (scopes.length === 0 || Object.keys(missing).length > 0) return;
    save.mutate();
  }

  const fieldError = fields.name ?? fields.scopes ?? fields.expires_in_days ?? fields.resources;
  return (
    <Dialog
      open={open}
      wide
      title="Create API token"
      description="Pick what the token may do. It can never do more than your role allows. Owlee shows the token once."
      onClose={onClose}
      footer={
        <>
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button type="submit" form="create-api-token" variant="highlighted" disabled={save.isPending}>{save.isPending ? <><Spinner />Creating…</> : "Create token"}</Button>
        </>
      }
    >
      <form id="create-api-token" className="flex flex-col gap-4" onSubmit={submit}>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Name" error={fields.name}>
            <Input
              value={name}
              onChange={(event) => {
                setName(event.target.value);
                clearError("name");
              }}
              placeholder="Claude Code on my laptop"
              maxLength={100}
              aria-required="true"
            />
          </Field>
          <Field label="Expires" error={fields.expires_in_days}>
            <Select value={expiry} options={EXPIRY_OPTIONS} onChange={setExpiry} aria-label="Expires" />
          </Field>
        </div>
        <div>
          <div className="field-label">
            <span>Access</span>
            {canGrantAll ? null : <span className="ml-auto text-[0.6875rem] font-normal">Only workspace owners and admins can grant write, delete, or admin.</span>}
          </div>
          <div className="flex flex-col gap-4">
            <div role="group" aria-label="Access" className="grid grid-cols-2 gap-2 lg:grid-cols-4">
              {TOKEN_TEMPLATES.map((option) => {
                const selected = custom === null && option.value === template;
                return (
                  <button
                    key={option.value}
                    type="button"
                    className={cn("choice-card", selected && "is-selected")}
                    aria-pressed={selected}
                    disabled={option.editorOnly && !canGrantAll}
                    onClick={() => chooseTemplate(option.value)}
                  >
                    <span className="block px-3 py-2.5">
                      <span className="block text-[0.8125rem] font-medium text-[var(--ui-fg)]">{option.label}</span>
                      <span className="mt-0.5 block text-[0.75rem] text-[var(--ui-fg-faint)]">{option.description}</span>
                    </span>
                  </button>
                );
              })}
            </div>
            {custom !== null || template !== "sourcemaps" ? (
              <div>
                <div className="field-label">
                  <span>Features</span>
                </div>
                <div role="group" aria-label="Features" className="flex flex-wrap gap-x-5 gap-y-2">
                  {TOKEN_FEATURES.map((feature) => (
                    <Check
                      key={feature.value}
                      checked={custom === null && features.includes(feature.value)}
                      disabled={custom !== null}
                      onChange={() => setFeatures(toggleFeature(features, feature.value))}
                    >
                      {feature.label}
                    </Check>
                  ))}
                </div>
              </div>
            ) : null}
            <div
              className={cn(
                "flex flex-wrap items-center gap-3 rounded-lg border px-3 py-2.5 text-[0.75rem] text-[var(--ui-fg)]",
                summary.warnings.length > 0 ? "border-[color-mix(in_oklab,var(--ui-warning)_45%,transparent)]" : "border-[var(--ui-divider)]",
              )}
            >
              <div className="flex min-w-48 flex-1 flex-col gap-0.5" aria-live="polite">
                {custom !== null ? <p className="text-[var(--ui-fg-faint)]">Custom access. Choose a card to use a template again.</p> : null}
                {summary.lines.map((line) => (
                  <p key={line.label}>
                    <span className="text-[var(--ui-fg-dim)]">{line.label}:</span> {line.products}
                  </p>
                ))}
                {summary.readOnly ? <p className="text-[var(--ui-fg-dim)]">Cannot change or delete anything.</p> : null}
                {summary.warnings.map((warning) => <p key={warning} className="text-[var(--ui-warning)]">{warning}</p>)}
                {leftOut ? <p className="text-[var(--ui-fg-faint)]">Workspace-wide access is left out, because the token is limited to projects or apps.</p> : null}
              </div>
              {custom === null && replaced !== null ? <Button type="button" size="sm" onClick={restoreEdits}>Restore my changes</Button> : null}
              <Button type="button" size="sm" aria-expanded={picking} onClick={() => setPicking(!picking)}>{picking ? "Hide products" : "Customize"}</Button>
            </div>
            {picking ? <AccessPicker holder={holder} scopes={scopes} onChange={setCustom} rows={rows} /> : null}
          </div>
          {fields.scopes ? <p className="field-error">{fields.scopes}</p> : scopes.length === 0 ? <p className="field-error">Choose access for at least one product.</p> : null}
        </div>
        {/* The limit applies to every product the token reaches, source map uploads included. */}
        {scopes.length > 0 ? (
          <div>
            <div className="field-label">
              <span>Projects and apps</span>
            </div>
            <ResourcePicker
              projects={resources.projects}
              apps={resources.apps}
              loading={resources.loading}
              value={limit}
              onChange={(next) => {
                setLimit(next);
                clearError("resources");
              }}
            />
            {fields.resources ? <p className="field-error">{fields.resources}</p> : noResources ? <p className="text-[0.75rem] text-[var(--ui-fg-faint)]">Choose at least one project or app.</p> : null}
          </div>
        ) : null}
        <ErrorText error={fieldError ? null : save.error} />
      </form>
    </Dialog>
  );
}

function IssuedToken({ token, origin }: { token: string; origin: string }) {
  const mcp = `${origin}/api/mcp`;
  const cursor = JSON.stringify({ mcpServers: { owlee: { url: mcp, headers: { Authorization: `Bearer ${token}` } } } }, null, 2);
  return (
    <div role="status" className="flex flex-col gap-4">
      <Field label="Token">
        <CopyInput value={token} label="Copy token" />
      </Field>
      <CodeBlock file="Claude Code" code={`claude mcp add --transport http owlee ${mcp} --header "Authorization: Bearer ${token}"`} />
      <CodeBlock file="Cursor: ~/.cursor/mcp.json" code={cursor} />
      <CodeBlock file="curl" code={`curl -H "Authorization: Bearer ${token}" ${origin}/api/error-issues`} />
    </div>
  );
}

function resourceSummary(resources: TokenResources, projectNames: Map<string, string>, appNames: Map<string, string>) {
  if (resources === null) return "All resources";
  const names = [
    ...resources.projects.map((id) => projectNames.get(id) ?? "Deleted project"),
    ...resources.error_apps.map((id) => appNames.get(id) ?? "Deleted app"),
  ];
  return names.join(", ");
}

const CONFIRM = {
  rotate: {
    label: "Rotate",
    description: "The current secret stops working at once. Integrations that use it must get the new token.",
  },
  revoke: {
    label: "Revoke",
    description: "Integrations that use this token lose access at once. You cannot undo this.",
  },
} as const;

function TokenList({ onCreate, onIssued }: { onCreate: () => void; onIssued: (issued: Issued) => void }) {
  const client = useQueryClient();
  const query = useQuery({ queryKey: ["api-tokens"], queryFn: listApiTokens });
  const resources = useWorkspaceResources();
  const projectNames = new Map(resources.projects.map((project) => [project.id, project.name]));
  const appNames = new Map(resources.apps.map((app) => [app.id, app.name]));
  const [confirming, setConfirming] = useState<{ kind: keyof typeof CONFIRM; token: ApiToken } | null>(null);
  const [typed, setTyped] = useState("");
  const refresh = () => client.invalidateQueries({ queryKey: ["api-tokens"] });
  const close = () => {
    setConfirming(null);
    setTyped("");
    confirm.reset();
  };
  const confirm = useMutation({
    mutationFn: async ({ kind, token }: { kind: keyof typeof CONFIRM; token: ApiToken }) => {
      if (kind === "revoke") return revokeApiToken(token.id);
      const rotated = await rotateApiToken(token.id);
      onIssued({ name: rotated.name, token: rotated.token });
    },
    onSuccess: async () => {
      await refresh();
      close();
    },
  });
  const pause = useMutation({
    mutationFn: ({ token, paused }: { token: ApiToken; paused: boolean }) => setApiTokenPaused(token.id, paused),
    onSuccess: refresh,
  });
  const tokens = query.data ?? [];
  const ask = (kind: keyof typeof CONFIRM, token: ApiToken) => {
    pause.reset();
    setConfirming({ kind, token });
  };

  return (
    <LayerCard
      title="Active API tokens"
      info="Tokens you created in this workspace."
      actions={<Button type="button" variant="highlighted" onClick={onCreate}>Create token</Button>}
      flush
    >
      {query.isLoading ? <p className="px-4 py-3 text-[0.8125rem] text-[var(--ui-fg-faint)]">Loading API tokens…</p> : null}
      {query.error ? <div className="px-4 py-3"><ErrorText error={query.error} /></div> : null}
      {pause.error ? <div className="px-4 py-3"><ErrorText error={pause.error} /></div> : null}
      {query.isSuccess && tokens.length === 0 ? <p className="px-4 py-3 text-[0.8125rem] text-[var(--ui-fg-faint)]">No active API tokens.</p> : null}
      <ul className="divide-y divide-[var(--ui-divider)]">
        {tokens.map((token) => {
          const expired = isExpired(token);
          const paused = token.paused_at !== null;
          return (
            <li key={token.id} className="flex items-center gap-3 px-4 py-2.5">
              <div className={`flex min-w-0 flex-1 items-center gap-3${paused ? " opacity-60" : ""}`}>
                <span className="flex size-8 shrink-0 items-center justify-center rounded-md border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] text-[var(--ui-fg-dim)]">
                  <Key className="size-4" aria-hidden="true" />
                </span>
                <div className="flex min-w-0 flex-1 flex-col gap-2 sm:flex-row sm:items-center sm:gap-3">
                  <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span className="flex items-center gap-2 text-[0.8125rem] font-medium text-[var(--ui-fg)]">
                      <span className="truncate">{token.name}</span>
                      {paused ? <StatusBadge tone="warning">Paused</StatusBadge> : null}
                      {expired ? <StatusBadge tone="error">Expired</StatusBadge> : null}
                    </span>
                    <span className="text-xs text-[var(--ui-fg-faint)] [overflow-wrap:anywhere]">
                      <code className="font-mono">{token.prefix}…</code>
                      {` · ${resourceSummary(token.resources, projectNames, appNames)} · `}
                      {token.expires_at ? `${expired ? "expired" : "expires"} ${formatDate(token.expires_at)}` : "never expires"}
                      {` · created ${timeAgo(token.created_at)}`}
                      {token.last_used_at ? ` · used ${timeAgo(token.last_used_at)}` : null}
                    </span>
                  </div>
                  <details className="text-[0.75rem] text-[var(--ui-fg-dim)] sm:max-w-[50%]">
                    <summary className="cursor-pointer hover:text-[var(--ui-fg)]">{scopesLabel(token.scopes, token.resources !== null)}</summary>
                    <span className="mt-2 flex flex-wrap gap-1">
                      {token.scopes.map((item) => (
                        <span key={item} className="rounded border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] px-1.5 py-px font-mono text-[0.6875rem] text-[var(--ui-fg)]">{item}</span>
                      ))}
                    </span>
                  </details>
                </div>
              </div>
              <RowActions
                label={token.name}
                actions={[
                  { label: "Rotate", onSelect: () => ask("rotate", token) },
                  { label: paused ? "Resume" : "Pause", disabled: pause.isPending, onSelect: () => pause.mutate({ token, paused: !paused }) },
                  { label: "Revoke", danger: true, onSelect: () => ask("revoke", token) },
                ]}
              />
            </li>
          );
        })}
      </ul>
      <ConfirmDialog
        open={confirming !== null}
        title={`${confirming ? CONFIRM[confirming.kind].label : "Revoke"} ${confirming?.token.name ?? "token"}?`}
        description={confirming ? CONFIRM[confirming.kind].description : undefined}
        confirmLabel={confirming ? CONFIRM[confirming.kind].label : "Revoke"}
        confirmDisabled={typed !== confirming?.token.name}
        pending={confirm.isPending}
        error={confirm.error}
        onConfirm={() => confirming && typed === confirming.token.name && confirm.mutate(confirming)}
        onClose={close}
      >
        <Field
          label={
            <span>
              Type{" "}
              <code className="rounded border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] px-1.5 py-px font-mono font-semibold text-[var(--ui-fg)] select-all">{confirming?.token.name}</code>{" "}
              to confirm
            </span>
          }
        >
          <Input value={typed} onChange={(event) => setTyped(event.target.value)} autoComplete="off" spellCheck={false} />
        </Field>
      </ConfirmDialog>
    </LayerCard>
  );
}

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, Fragment, useState } from "react";
import { Link } from "react-router";
import { X } from "reicon-react";
import { type Column, DataTable } from "@/components/data-table";
import { Button, CopyButton, ConfirmDialog, Dialog, Empty, ErrorText, Field, FilterChips, FilterValue, Input, LayerCard, PageHeader, RowActions, Segmented, Select, Spinner, StatusBadge, Switch } from "@/components/ui";
import { ProjectField, ProjectTag } from "@/components/project";
import { type Agent, ApiError, api, createAgent, type CreatedAgent, deleteAgent, renameAgent, rotateAgentToken } from "@/lib/api";
import { type AgentCheckDraft, agentSnippet, CHECK_TYPES, type CheckType, type SetupFormat, usesPassword } from "@/lib/agent-setup";
import { useCanEdit } from "@/lib/me";
import { useListScope, useProjectChoice } from "@/lib/workspace";
import { timeAgo } from "@/lib/utils";

export function AgentsPage() {
  const client = useQueryClient();
  const canEdit = useCanEdit();
  const scope = useListScope();
  const query = useQuery({ queryKey: scope.key("agents"), queryFn: () => api<Agent[]>(scope.path("/api/agents")), refetchInterval: 10_000 });
  const [open, setOpen] = useState(false);
  const [created, setCreated] = useState<CreatedAgent | null>(null);
  const [search, setSearch] = useState("");
  const [onlineFilter, setOnlineFilter] = useState<boolean | null>(null);
  const [deleting, setDeleting] = useState<Agent | null>(null);
  const [viewing, setViewing] = useState<Agent | null>(null);
  const remove = useMutation({
    mutationFn: deleteAgent,
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["agents"] });
      setDeleting(null);
    },
  });

  const filtered = (query.data ?? []).filter(
    (agent) => agent.name.toLowerCase().includes(search.trim().toLowerCase()) && (onlineFilter === null || agent.online === onlineFilter),
  );
  const agentColumns: Column<Agent>[] = [
    {
      key: "name",
      header: "Name",
      sort: (agent) => agent.name,
      cellClassName: "font-medium text-[var(--ui-fg)]",
      cell: (agent) => <>{agent.name}<ProjectTag id={agent.project_id} /></>,
    },
    {
      key: "status",
      header: "Status",
      sort: (agent) => (agent.online ? "Online" : "Offline"),
      cell: (agent) => (
        <FilterValue active={onlineFilter === agent.online} label={agent.online ? "Online" : "Offline"} onToggle={() => setOnlineFilter(onlineFilter === agent.online ? null : agent.online)}>
          <StatusBadge tone={agent.online ? "success" : "neutral"}>{agent.online ? "Online" : "Offline"}</StatusBadge>
        </FilterValue>
      ),
    },
    { key: "monitors", header: "Monitors", className: "hidden sm:table-cell", sort: (agent) => agent.monitor_count, cell: (agent) => agent.monitor_count },
    {
      key: "seen",
      header: "Last seen",
      className: "hidden md:table-cell",
      sort: (agent) => (agent.last_seen_at ? Date.parse(agent.last_seen_at) : null),
      cell: (agent) => timeAgo(agent.last_seen_at),
    },
  ];
  const actionsColumn: Column<Agent> = {
    key: "actions",
    header: "Actions",
    className: "text-right",
    cell: (agent) => (
      <RowActions label={agent.name} actions={[
          { label: "Details", onSelect: () => setViewing(agent) },
          { label: "Delete", danger: true, onSelect: () => setDeleting(agent) },
        ]} />
    ),
  };
  const newAgent = <Button variant="primary" onClick={() => setOpen(true)}>New agent</Button>;
  function closeNew() {
    setOpen(false);
    setCreated(null);
  }
  const filters = onlineFilter === null ? [] : [{ key: "status", label: `Status: ${onlineFilter ? "Online" : "Offline"}`, onRemove: () => setOnlineFilter(null) }];

  return (
    <div className="flex flex-col gap-6">
      <PageHeader title="Agents" info="Agents run checks inside private networks. Each agent reads its checks from a config file on its host and reports results over outbound HTTPS, so nothing needs to be exposed." />
      {!query.isLoading && (query.data?.length ?? 0) === 0 ? (
        <Empty title="No agents" body="Add one, list the checks in its config file, and run it next to the services you want to check. Its checks show up under Monitors, in the agent's project." action={canEdit ? newAgent : undefined} />
      ) : (
        <LayerCard title="All agents" actions={canEdit ? newAgent : null} flush>
          <div className="flex items-center gap-2 border-b border-[var(--ui-divider)] p-2">
            <Input className="max-w-64" value={search} onChange={(event) => setSearch(event.target.value)} placeholder="Search agents" aria-label="Search agents" />
            <FilterChips filters={filters} onClear={() => setOnlineFilter(null)} />
          </div>
          <DataTable columns={canEdit ? [...agentColumns, actionsColumn] : agentColumns} rows={filtered} rowKey={(agent) => agent.id} loading={query.isLoading} />
          {!query.isLoading && filtered.length === 0 ? (
            <p className="flex h-12 items-center justify-center px-4 text-[0.8125rem] text-[var(--ui-fg-faint)]">No agents match your search or filters.</p>
          ) : null}
        </LayerCard>
      )}
      <Dialog
        open={canEdit && open}
        wide={created !== null}
        title={created ? `${created.name} is ready` : "New agent"}
        description={created ? "Copy the token now. Owlee stores only its hash and cannot show it again." : "The name is shown as the check region."}
        onClose={closeNew}
      >
        {created ? <AgentSetup token={created.token} connecting={created} onDone={closeNew} /> : open ? <NewAgentForm onCreated={setCreated} /> : null}
      </Dialog>
      <Dialog
        open={canEdit && viewing !== null}
        wide
        title={viewing?.name ?? "Agent"}
        description="Owlee stores only a hash of the token, so it cannot show it again. Regenerate the token to get a new one."
        onClose={() => setViewing(null)}
      >
        {viewing ? <AgentDetails key={viewing.id} agent={viewing} onRenamed={setViewing} onDone={() => setViewing(null)} /> : null}
      </Dialog>
      <ConfirmDialog
        open={deleting !== null}
        title="Delete agent?"
        description={`${deleting?.name ?? "This agent"} and its token will be deleted, so its host can no longer report checks. An agent that still has monitors cannot be deleted.`}
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => deleting && remove.mutate(deleting.id)}
        onClose={() => {
          setDeleting(null);
          remove.reset();
        }}
      />
    </div>
  );
}

function NewAgentForm({ onCreated }: { onCreated: (agent: CreatedAgent) => void }) {
  const client = useQueryClient();
  const [name, setName] = useState("");
  const [projectId, setProjectId] = useProjectChoice();
  const [fields, setFields] = useState<Record<string, string>>({});
  const save = useMutation({
    mutationFn: () => createAgent({ name, project_id: projectId }),
    onSuccess: async (agent) => {
      onCreated(agent);
      await client.invalidateQueries({ queryKey: ["agents"] });
    },
    onError: (error) => setFields(error instanceof ApiError ? error.fields ?? {} : {}),
  });

  function submit(event: FormEvent) {
    event.preventDefault();
    setFields({});
    save.mutate();
  }

  return (
    <form className="flex flex-col gap-4" onSubmit={submit}>
      <Field label="Name" error={fields.name}>
        <Input value={name} onChange={(event) => setName(event.target.value)} placeholder="office-vpc" required />
      </Field>
      <ProjectField value={projectId} onChange={setProjectId} error={fields.project_id} />
      <ErrorText error={fields.name ? null : save.error} />
      <div className="flex justify-end">
        <Button type="submit" variant="highlighted" disabled={save.isPending}>{save.isPending ? <><Spinner />Saving…</> : "Add agent"}</Button>
      </div>
    </form>
  );
}

function RenameAgentForm({ agent, onRenamed }: { agent: Agent; onRenamed: (agent: Agent) => void }) {
  const client = useQueryClient();
  const [name, setName] = useState(agent.name);
  const [fields, setFields] = useState<Record<string, string>>({});
  const save = useMutation({
    mutationFn: () => renameAgent(agent.id, name),
    onSuccess: async (renamed) => {
      onRenamed(renamed);
      setName(renamed.name);
      await client.invalidateQueries({ queryKey: ["agents"] });
    },
    onError: (error) => setFields(error instanceof ApiError ? error.fields ?? {} : {}),
  });

  function submit(event: FormEvent) {
    event.preventDefault();
    setFields({});
    save.mutate();
  }

  return (
    <form className="flex flex-col gap-2" onSubmit={submit}>
      <Field label="Name" hint="New checks use the new name as their region. Old checks keep the old name." error={fields.name}>
        <div className="flex gap-2">
          <Input value={name} onChange={(event) => setName(event.target.value)} maxLength={60} required />
          <Button type="submit" disabled={save.isPending || name.trim() === agent.name || name.trim() === ""}>{save.isPending ? <><Spinner />Saving…</> : "Rename"}</Button>
        </div>
      </Field>
      <ErrorText error={fields.name ? null : save.error} />
    </form>
  );
}

function AgentDetails({ agent, onRenamed, onDone }: { agent: Agent; onRenamed: (agent: Agent) => void; onDone: () => void }) {
  const [confirming, setConfirming] = useState(false);
  const rotate = useMutation({ mutationFn: () => rotateAgentToken(agent.id), onSuccess: () => setConfirming(false) });
  const token = rotate.data?.token ?? null;
  return (
    <div className="flex flex-col gap-4">
      <RenameAgentForm agent={agent} onRenamed={onRenamed} />
      <dl className="grid grid-cols-3 gap-2 text-[0.8125rem]">
        <div><dt className="field-label">Status</dt><dd><StatusBadge tone={agent.online ? "success" : "neutral"}>{agent.online ? "Online" : "Offline"}</StatusBadge></dd></div>
        <div><dt className="field-label">Monitors</dt><dd>{agent.monitor_count}</dd></div>
        <div><dt className="field-label">Last seen</dt><dd>{timeAgo(agent.last_seen_at)}</dd></div>
      </dl>
      {token ? (
        <p className="text-[0.75rem] text-[var(--ui-fg-faint)]">Copy the new token now. The old token no longer works, so update the agent host.</p>
      ) : confirming ? (
        <div className="flex flex-wrap items-center gap-2 rounded-lg border border-[var(--ui-control-border)] p-2.5 text-[0.75rem]">
          <span className="mr-auto">The current token stops working at once. The agent cannot report until you give it the new token.</span>
          <Button onClick={() => setConfirming(false)}>Cancel</Button>
          <Button variant="danger" disabled={rotate.isPending} onClick={() => rotate.mutate()}>{rotate.isPending ? <><Spinner />Regenerating…</> : "Regenerate"}</Button>
        </div>
      ) : (
        <div>
          <Button onClick={() => setConfirming(true)}>Regenerate token</Button>
        </div>
      )}
      <ErrorText error={rotate.error} />
      <AgentSetup token={token} onDone={onDone} />
    </div>
  );
}

const FORMATS: { value: SetupFormat; label: string }[] = [
  { value: "docker", label: "Docker" },
  { value: "compose", label: "Compose" },
  { value: "systemd", label: "Linux (systemd)" },
];

const FORMAT_HINTS: Record<SetupFormat, string> = {
  docker: "Replace <network> with the Docker network of the targets, and use their container names as targets.",
  compose: "Paste it under services: of the compose file that runs the targets, and use their service names as targets.",
  systemd: "Run it as root on the host.",
};

const TYPE_OPTIONS = (Object.keys(CHECK_TYPES) as CheckType[]).map((type) => ({ value: type, label: CHECK_TYPES[type].label }));

function AgentSetup({ token, connecting, onDone }: { token: string | null; connecting?: Agent; onDone: () => void }) {
  const [checks, setChecks] = useState<AgentCheckDraft[]>([{ name: "Main DB", type: "postgres", target: "localhost:5432", user: "status", database: "app", password: true }]);
  const [format, setFormat] = useState<SetupFormat>("docker");
  const snippet = agentSnippet(format, { server: window.location.origin, token: token ?? "<token>", checks });
  const hasPassword = checks.some(usesPassword);

  function update(index: number, change: Partial<AgentCheckDraft>) {
    setChecks(checks.map((check, i) => (i === index ? { ...check, ...change } : check)));
  }
  function changeType(index: number, type: CheckType) {
    const check = checks[index];
    const spec = CHECK_TYPES[type];
    update(index, {
      type,
      ...(check.target === CHECK_TYPES[check.type].target ? { target: spec.target } : {}),
      ...(spec.user === "optional" ? { user: "" } : {}),
    });
  }

  return (
    <div className="flex flex-col gap-4">
      {token ? <Snippet label="Token" value={token} /> : null}
      <div>
        <div className="grid grid-cols-1 items-center gap-2 sm:grid-cols-[9rem_9rem_minmax(0,1fr)_7rem_7rem_2rem]">
          {["Name", "Type", "Target", "User", "Database", ""].map((label) => (
            <div key={label} className="field-label mb-0 hidden sm:block">{label}</div>
          ))}
          {checks.map((check, index) => {
            const spec = CHECK_TYPES[check.type];
            return (
              <Fragment key={index}>
                <Input value={check.name} onChange={(event) => update(index, { name: event.target.value })} placeholder="Name" aria-label={`Check ${index + 1} name`} />
                <Select value={check.type} options={TYPE_OPTIONS} onChange={(type) => changeType(index, type)} aria-label={`Check ${index + 1} type`} />
                <Input value={check.target} onChange={(event) => update(index, { target: event.target.value })} placeholder={spec.target} aria-label={`Check ${index + 1} target`} />
                {spec.user ? (
                  <Input value={check.user} onChange={(event) => update(index, { user: event.target.value })} placeholder={spec.user === "required" ? "User" : "Optional"} aria-label={`Check ${index + 1} user`} />
                ) : <div className="hidden sm:block" />}
                {spec.database ? (
                  <Input value={check.database} onChange={(event) => update(index, { database: event.target.value })} placeholder="Database" aria-label={`Check ${index + 1} database`} />
                ) : spec.password === "optional" ? (
                  <label className="flex items-center gap-2 text-[0.75rem] text-[var(--ui-fg-dim)]">
                    <Switch checked={check.password} onCheckedChange={(password) => update(index, { password })} aria-label={`Check ${index + 1} uses a password`} />
                    Password
                  </label>
                ) : <div className="hidden sm:block" />}
                {checks.length > 1 ? (
                  <Button variant="ghost" aria-label={`Remove check ${index + 1}`} onClick={() => setChecks(checks.filter((_, i) => i !== index))}>
                    <X className="size-3.5" />
                  </Button>
                ) : <div className="hidden sm:block" />}
              </Fragment>
            );
          })}
        </div>
        <Button size="sm" className="mt-2" onClick={() => setChecks([...checks, { name: "", type: "http", target: CHECK_TYPES.http.target, user: "", database: "", password: true }])}>Add check</Button>
      </div>
      <div className="flex flex-col gap-2">
        <div>
          <Segmented aria-label="Setup method" value={format} options={FORMATS} onChange={setFormat} />
        </div>
        <Snippet label="Setup" value={snippet} />
        <p className="text-[0.75rem] text-[var(--ui-fg-faint)]">
          {hasPassword ? "Replace <password> on the host, so passwords never leave it. " : ""}
          {FORMAT_HINTS[format]}
        </p>
      </div>
      {connecting ? <ConnectStatus agent={connecting} /> : null}
      <div className="flex justify-end">
        <Button variant="highlighted" onClick={onDone}>Done</Button>
      </div>
    </div>
  );
}

function ConnectStatus({ agent }: { agent: Agent }) {
  const query = useQuery({
    queryKey: ["agents", "connect", agent.id],
    queryFn: () => api<Agent[]>("/api/agents"),
    // Polls until the first monitors exist too, because the heartbeat can arrive before the agent has sent its checks.
    refetchInterval: (state) => {
      const current = state.state.data?.find((item) => item.id === agent.id);
      return current?.online && current.monitor_count > 0 ? false : 3000;
    },
  });
  const current = query.data?.find((item) => item.id === agent.id);
  return (
    <div className="flex items-center gap-2 rounded-lg border border-[var(--ui-control-border)] p-2.5 text-[0.8125rem]" aria-live="polite">
      {current?.online ? (
        <>
          <StatusBadge tone="success">Connected · {current.monitor_count} {current.monitor_count === 1 ? "monitor" : "monitors"}</StatusBadge>
          <Link className="ml-auto text-[var(--ui-accent-light)]" to="/monitors">View monitors</Link>
        </>
      ) : (
        <>
          <Spinner />
          <span className="text-[var(--ui-fg-dim)]">Waiting for {agent.name} to connect…</span>
        </>
      )}
    </div>
  );
}

function Snippet({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <div className="field-label">{label}</div>
      <div className="relative">
        <code className="block select-all whitespace-pre-wrap break-all rounded-lg border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] py-2 pl-2.5 pr-9 font-mono text-[0.75rem] text-[var(--ui-fg)]">
          {value}
        </code>
        <CopyButton text={value} label={`Copy ${label.toLowerCase()}`} />
      </div>
    </div>
  );
}

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, type ReactNode, useId, useState } from "react";
import { Link, useLocation, useNavigate, useNavigationType, useParams, useSearchParams } from "react-router";
import { Search4 as Search } from "reicon-react";
import { LatencyChart, UptimeBars } from "@/components/charts";
import { type Column, DataTable, nextSort, type SortState, sortRows } from "@/components/data-table";
import { Button, CardText, Collapsible, ConfirmDialog, CopyInput, Dialog, Empty, ErrorText, Field, Input, LayerCard, NotFound, PageHeader, Select, Skeleton, Spinner, StatusBadge, Switch, Textarea } from "@/components/ui";
import { ProjectField, ProjectTag } from "@/components/project";
import { CodeBlock } from "@/components/setup-guide";
import { ApiError, type Agent, api, type Assertion, type CheckOutcome, type Monitor, type Check, type MonitorDetail } from "@/lib/api";
import { crontabLine, heartbeatDetails, heartbeatKey, intervalOptions, timeZones, typeDefaults, waitsForFirstPing } from "@/lib/heartbeat";
import { useCanEdit } from "@/app/me";
import { checkNumbers, hostOf, inferType, type JobType, normalizeTarget } from "@/lib/monitor-target";
import { useListScope, useProjectChoice } from "@/app/workspace";
import { cn, failureCount, fullTime, oneOf, percent, providerLabel, span, stateLabel, timeAgo } from "@/lib/utils";
import { statusTone as incidentTone } from "@/pages/incidents";

type Draft = {
  name: string;
  /** Until the user types a name, it follows the host. */
  name_edited: boolean;
  description: string;
  job_type: JobType;
  /** Until the user picks a type, it follows the URL. */
  type_edited: boolean;
  url: string;
  method: string;
  interval_seconds: string;
  timeout_seconds: string;
  expected_status: string;
  degraded_after_ms: string;
  failure_threshold: string;
  grace_seconds: string;
  slug: string;
  environment: string;
  schedule: "interval" | "crontab";
  crontab: string;
  timezone: string;
  max_runtime_seconds: string;
  body_contains: string;
  /** Days before the TLS certificate expires at which the check fails. Blank = no check. */
  certificate_days: string;
  /** `saved` rows have a value on the server. A blank value keeps it. */
  headers: { name: string; value: string; saved: boolean }[];
  /** Blank keeps the saved body unless `clear_body` is set. */
  body: string;
  clear_body: boolean;
  active: boolean;
};

const emptyDraft: Draft = {
  name: "",
  name_edited: false,
  description: "",
  job_type: "http",
  type_edited: false,
  url: "",
  method: "GET",
  interval_seconds: "60",
  timeout_seconds: "30",
  expected_status: "",
  degraded_after_ms: "",
  failure_threshold: "3",
  grace_seconds: "300",
  slug: "",
  environment: "production",
  schedule: "interval",
  crontab: "",
  timezone: "UTC",
  max_runtime_seconds: "1800",
  body_contains: "",
  certificate_days: "",
  headers: [],
  body: "",
  clear_body: false,
  active: true,
};

function draftFrom(monitor: Monitor): Draft {
  const body = monitor.assertions.find((assertion) => assertion.type === "body" && assertion.compare === "contains");
  const certificate = monitor.assertions.find((assertion) => assertion.type === "certificate" && assertion.compare === "gte");
  return {
    name: monitor.name,
    name_edited: true,
    description: monitor.description,
    job_type: monitor.job_type,
    type_edited: true,
    url: monitor.url,
    method: monitor.method,
    interval_seconds: String(monitor.interval_seconds),
    timeout_seconds: String(Math.round(monitor.timeout_ms / 1000)),
    expected_status: monitor.expected_status == null ? "" : String(monitor.expected_status),
    degraded_after_ms: monitor.degraded_after_ms == null ? "" : String(monitor.degraded_after_ms),
    failure_threshold: String(monitor.failure_threshold),
    grace_seconds: String(monitor.grace_seconds ?? 300),
    slug: monitor.slug ?? "",
    environment: monitor.environment ?? "production",
    schedule: monitor.crontab ? "crontab" : "interval",
    crontab: monitor.crontab ?? "",
    timezone: monitor.timezone || "UTC",
    max_runtime_seconds: String(monitor.max_runtime_seconds ?? 1800),
    body_contains: typeof body?.target === "string" ? body.target : "",
    certificate_days: typeof certificate?.target === "number" ? String(certificate.target) : "",
    headers: monitor.headers.map((header) => ({ name: header.name, value: "", saved: header.has_value })),
    body: "",
    clear_body: false,
    active: monitor.active,
  };
}

/** What the draft checks once the type, target, and name are filled in from the URL. */
function resolved(draft: Draft) {
  const job_type = draft.type_edited || draft.job_type === "heartbeat" ? draft.job_type : inferType(draft.url);
  const url = normalizeTarget(job_type, draft.url);
  const name = draft.name_edited || job_type === "heartbeat" ? draft.name : hostOf(job_type, url);
  return { job_type, url, name };
}

function heartbeatPayload(draft: Draft) {
  const numbers = {
    grace_seconds: Number(draft.grace_seconds),
    max_runtime_seconds: Number(draft.max_runtime_seconds),
  };
  checkNumbers({ ...numbers, failure_threshold: Number(draft.failure_threshold) });
  return {
    ...numbers,
    slug: draft.slug,
    environment: draft.environment,
    crontab: draft.schedule === "crontab" ? draft.crontab : "",
    timezone: draft.timezone,
  };
}

function payload(draft: Draft) {
  const { job_type, url, name } = resolved(draft);
  const http = job_type === "http";
  const certificate_days = http && url.startsWith("https://") && draft.certificate_days.trim() ? Number(draft.certificate_days) : null;
  const numbers = {
    timeout_ms: Number(draft.timeout_seconds) * 1000,
    expected_status: draft.expected_status ? Number(draft.expected_status) : null,
    degraded_after_ms: draft.degraded_after_ms ? Number(draft.degraded_after_ms) : null,
    failure_threshold: Number(draft.failure_threshold),
  };
  // The form hides the expected status of a TCP monitor.
  checkNumbers({ ...numbers, expected_status: http ? numbers.expected_status : null, certificate_days });
  const assertions: Assertion[] = [];
  if (http && draft.body_contains.trim()) {
    assertions.push({ type: "body", compare: "contains", target: draft.body_contains.trim() });
  }
  if (certificate_days !== null) {
    assertions.push({ type: "certificate", compare: "gte", target: certificate_days });
  }
  return {
    name,
    description: draft.description,
    job_type,
    url,
    method: draft.method,
    interval_seconds: Number(draft.interval_seconds),
    ...numbers,
    assertions,
    follow_redirects: true,
    active: draft.active,
    headers: draft.headers.filter((header) => header.name.trim()).map(({ name, value }) => ({ name, value })),
    body: draft.body,
    clear_body: draft.clear_body,
    ...(job_type === "heartbeat" ? heartbeatPayload(draft) : {}),
  };
}

type ShownState = Monitor["state"] | "paused";
type Tone = "neutral" | "success" | "warning" | "error";

/** A paused monitor keeps its last state, but the list shows it as paused. */
function shownState(monitor: Monitor): ShownState {
  return monitor.active ? monitor.state : "paused";
}

const stateRank: Record<ShownState, number> = { down: 0, degraded: 1, pending: 2, up: 3, paused: 4 };
const stateTone: Record<ShownState, Tone> = { down: "error", degraded: "warning", pending: "neutral", up: "success", paused: "neutral" };
const checkTone: Record<string, Tone | "info"> = { success: "success", failure: "error", degraded: "warning" };

function Ago({ at }: { at: string | null }) {
  return at ? <time dateTime={at} title={fullTime(at)}>{timeAgo(at)}</time> : <>never</>;
}

function epoch(value: string | null) {
  return value ? Date.parse(value) : null;
}

const tabs = [
  { id: "all", label: "All" },
  { id: "down", label: "Down" },
  { id: "degraded", label: "Degraded" },
  { id: "up", label: "Up" },
  { id: "paused", label: "Paused" },
] as const;
type Tab = (typeof tabs)[number]["id"];
const sortKeys = ["name", "state", "today", "month", "checked"] as const;
type SortKey = (typeof sortKeys)[number];
const defaultSort = { key: "state", direction: "asc" } as const;

/** `sort` is a column, with a leading `-` for descending. Down and degraded first is the default and is left out. */
function parseSort(value: string | null): NonNullable<SortState<SortKey>> {
  const desc = value?.startsWith("-") ?? false;
  const key = oneOf(desc ? value!.slice(1) : value, sortKeys, defaultSort.key);
  return { key, direction: desc ? "desc" : "asc" };
}

type ListView = { q: string; state: Tab; sort: NonNullable<SortState<SortKey>> };

function parseView(params: URLSearchParams): ListView {
  return { q: params.get("q") ?? "", state: oneOf(params.get("state"), tabs.map((tab) => tab.id), "all"), sort: parseSort(params.get("sort")) };
}

function listSearch(view: ListView) {
  const search = new URLSearchParams();
  if (view.q) search.set("q", view.q);
  if (view.state !== "all") search.set("state", view.state);
  if (view.sort.key !== defaultSort.key || view.sort.direction !== defaultSort.direction) {
    search.set("sort", `${view.sort.direction === "desc" ? "-" : ""}${view.sort.key}`);
  }
  return search;
}

export function MonitorsPage() {
  const scope = useListScope();
  const query = useQuery({ queryKey: scope.key("monitors"), queryFn: () => api<Monitor[]>(scope.path("/api/monitors")), refetchInterval: 10_000 });
  const label = useMonitorLabel();
  const canEdit = useCanEdit();
  const [open, setOpen] = useState(false);
  const [params, setParams] = useSearchParams();
  const view = parseView(params);
  // The input keeps its own text, because the URL lags behind fast typing. Back and forward reset it.
  const [draft, setDraft] = useState(view.q);
  const { key } = useLocation();
  const navigationType = useNavigationType();
  const [seenKey, setSeenKey] = useState(key);
  if (key !== seenKey) {
    setSeenKey(key);
    if (navigationType === "POP") setDraft(view.q);
  }
  // Reads the live URL: setSearchParams(fn) does not queue, so a keystroke right after a tab click would
  // otherwise start from the old URL and undo the click. Typing replaces the entry, so back skips keystrokes.
  const setView = (patch: Partial<ListView>, replace = false) =>
    setParams(listSearch({ ...parseView(new URLSearchParams(window.location.search)), ...patch }), { replace });
  const all = query.data ?? [];
  const needle = draft.trim().toLowerCase();
  const matching = all
    .filter((monitor) => !needle || monitor.name.toLowerCase().includes(needle) || monitor.url.toLowerCase().includes(needle))
    .sort((a, b) => Number(b.active) - Number(a.active));
  const counts = Object.fromEntries(tabs.map((tab) => [tab.id, tab.id === "all" ? matching.length : matching.filter((monitor) => shownState(monitor) === tab.id).length])) as Record<Tab, number>;
  const rows = view.state === "all" ? matching : matching.filter((monitor) => shownState(monitor) === view.state);
  const columns: Column<Monitor, SortKey>[] = [
    {
      key: "name",
      header: "Name",
      sort: (monitor) => monitor.name,
      cell: (monitor) => (
        <>
          <Link className="row-link" to={`/monitors/${monitor.id}`}>{monitor.name}</Link>
          <ProjectTag id={monitor.project_id} />
          <div className="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">{label(monitor)}</div>
        </>
      ),
    },
    {
      key: "state",
      header: "State",
      sort: (monitor) => stateRank[shownState(monitor)],
      cell: (monitor) => <StatusBadge tone={stateTone[shownState(monitor)]}>{stateLabel[shownState(monitor)]}</StatusBadge>,
    },
    { key: "today", header: "Today", className: "hidden md:table-cell", sort: (monitor) => monitor.uptime_24h, cell: (monitor) => percent(monitor.uptime_24h) },
    {
      key: "month",
      header: "30 days",
      className: "hidden sm:table-cell",
      sort: (monitor) => monitor.uptime_30d,
      cell: (monitor) => (
        <div className="flex items-center gap-3">
          <UptimeBars bars={monitor.bars} className="hidden h-5 w-32 lg:flex" />
          <span className="tabular-nums">{percent(monitor.uptime_30d)}</span>
        </div>
      ),
    },
    { key: "checked", header: "Last check", sort: (monitor) => epoch(monitor.last_checked_at), cellClassName: "whitespace-nowrap", cell: (monitor) => <Ago at={monitor.last_checked_at} /> },
  ];
  const toggle = (key: SortKey) => setView({ sort: nextSort(view.sort, key) ?? defaultSort });
  return (
    <div className="flex flex-col gap-6">
      <PageHeader
        title="Monitors"
        info="HTTP and TCP checks from this server. Heartbeat monitors wait for a ping. Agents add checks from their own config files."
      />
      {all.length === 0 && !query.isLoading ? (
        <Empty title="No monitors" body="Paste a URL or a host:port, or create a heartbeat monitor that waits for a ping." action={canEdit ? <Button variant="primary" onClick={() => setOpen(true)}>New monitor</Button> : undefined} />
      ) : (
        <LayerCard
          title="All monitors"
          description={query.data ? `${all.length} total` : undefined}
          actions={canEdit ? <Button variant="primary" onClick={() => setOpen(true)}>New monitor</Button> : null}
          flush
        >
          <div className="min-w-0 border-b border-[var(--ui-divider)] px-3">
            <nav className="-mb-px flex gap-1 overflow-x-auto overflow-y-hidden" aria-label="Monitor state">
              {tabs.map((tab) => (
                <button
                  key={tab.id}
                  type="button"
                  aria-current={tab.id === view.state ? "page" : undefined}
                  className={cn(
                    "h-10 shrink-0 border-b-2 px-2.5 text-[0.8125rem] font-medium transition-colors",
                    tab.id === view.state ? "border-[var(--ui-accent)] text-[var(--ui-fg)]" : "border-transparent text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]",
                  )}
                  onClick={() => setView({ state: tab.id })}
                >
                  {tab.label}
                  {query.data ? <span className="ml-1.5 font-normal tabular-nums text-[var(--ui-fg-faint)]">{counts[tab.id]}</span> : null}
                </button>
              ))}
            </nav>
          </div>
          <div className="flex flex-wrap items-center gap-2 border-b border-[var(--ui-divider)] p-2">
            <div className="relative w-full sm:w-72">
              <Search className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-[var(--ui-fg-faint)]" aria-hidden="true" />
              <Input style={{ paddingLeft: 36 }} placeholder="Search by name or URL" value={draft} onChange={(event) => { setDraft(event.target.value); setView({ q: event.target.value }, true); }} aria-label="Search monitors" />
            </div>
          </div>
          {!query.isLoading && rows.length === 0 ? (
            <CardText title="No matching monitors" body={view.state === "all" ? "Try a different name or URL." : `No ${tabs.find((tab) => tab.id === view.state)?.label.toLowerCase()} monitors${needle ? " match the search" : ""}.`} />
          ) : (
            <DataTable
              columns={columns}
              rows={rows}
              rowKey={(monitor) => monitor.id}
              rowLink={(monitor) => `/monitors/${monitor.id}`}
              loading={query.isLoading}
              sort={view.sort}
              onSort={toggle}
            />
          )}
        </LayerCard>
      )}
      {canEdit ? <MonitorDialog open={open} onClose={() => setOpen(false)} /> : null}
    </div>
  );
}

export function MonitorDetailPage() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const canEdit = useCanEdit();
  const client = useQueryClient();
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [checksPage, setChecksPage] = useState(0);
  const [failuresOnly, setFailuresOnly] = useState(false);
  const [checksSort, setChecksSort] = useState<SortState<string>>(null);
  const query = useQuery({
    queryKey: ["monitor", id],
    queryFn: () => api<MonitorDetail>(`/api/monitors/${id}`),
    refetchInterval: 10_000,
  });
  const label = useMonitorLabel();
  const run = useMutation({
    mutationFn: () => api<MonitorDetail>(`/api/monitors/${id}/checks`, { method: "POST" }),
    onSuccess: (monitor) => client.setQueryData(["monitor", id], monitor),
  });
  const pause = useMutation({
    mutationFn: (active: boolean) =>
      api<MonitorDetail>(`/api/monitors/${id}/active`, { method: "POST", body: JSON.stringify({ active }) }),
    onSuccess: (monitor) => client.setQueryData(["monitor", id], monitor),
  });
  const remove = useMutation({
    mutationFn: () => api(`/api/monitors/${id}`, { method: "DELETE" }),
    onSuccess: () => navigate("/monitors"),
  });
  const monitor = query.data;
  if (query.isLoading) {
    return (
      <div className="flex flex-col gap-6" aria-busy="true">
        <div className="space-y-2">
          <Skeleton className="h-6 w-48" />
          <Skeleton className="h-3 w-72" />
        </div>
        <LayerCard><Skeleton className="h-24 w-full" /></LayerCard>
        <LayerCard><Skeleton className="h-40 w-full" /></LayerCard>
      </div>
    );
  }
  if (!monitor) {
    return <NotFound error={query.error} title="Monitor not found" body="This monitor was deleted, or it belongs to a workspace you are not in." back={{ to: "/monitors", label: "All monitors" }} />;
  }
  const heartbeat = monitor.job_type === "heartbeat";
  const columns = heartbeat ? pingColumns : checkColumns;
  // Sorts every check before paging, so a sort spans all pages.
  const checks = sortRows((monitor.recent ?? []).filter((check) => !failuresOnly || isProblem(check.status)), columns, checksSort);
  const pages = Math.ceil(checks.length / checksPerPage);
  const pageIndex = Math.min(checksPage, Math.max(0, pages - 1));
  const shown = checks.slice(pageIndex * checksPerPage, (pageIndex + 1) * checksPerPage);
  const state = shownState(monitor);
  const problem = state === "down" || state === "degraded";
  return (
    <div className="flex flex-col gap-6">
      <PageHeader
        title={monitor.name}
        keepTitle
        description={
          <>
            {label(monitor)}
            <span className="mt-1 block font-medium text-[var(--ui-fg-dim)]">
              {waitsForFirstPing(monitor) ? (
                "Waiting for the first ping"
              ) : (
                <>{statePhrase[state]} for <time dateTime={monitor.state_changed_at} title={fullTime(monitor.state_changed_at)}>{span(monitor.state_changed_at)}</time></>
              )}
            </span>
          </>
        }
        actions={
          <>
            <StatusBadge tone={stateTone[state]}>{stateLabel[state]}</StatusBadge>
            {canEdit ? (
              <>
                {monitor.agent_id || heartbeat ? null : <Button variant="primary" onClick={() => run.mutate()} disabled={run.isPending}>{run.isPending ? <><Spinner />Checking…</> : "Run check"}</Button>}
                <Button onClick={() => pause.mutate(!monitor.active)}>{monitor.active ? "Pause" : "Resume"}</Button>
                {monitor.agent_id ? null : <Button onClick={() => setEditing(true)}>Edit</Button>}
                <Button variant="danger" onClick={() => setDeleting(true)}>Delete</Button>
              </>
            ) : null}
          </>
        }
      />
      <ErrorText error={run.error || pause.error} />
      {problem ? <ProblemBanner monitor={monitor} /> : null}
      {monitor.agent_id ? (
        <LayerCard title="Managed by an agent">
          <p className="text-[0.8125rem] text-[var(--ui-fg-dim)]">This check is defined in the agent's config file. Change it there and restart the agent.</p>
        </LayerCard>
      ) : null}
      {heartbeat ? <HeartbeatCard monitor={monitor} canEdit={canEdit} /> : null}
      <SetupCard monitor={monitor} canEdit={canEdit} bannerShown={problem} />
      <LayerCard title="Uptime" description="Last 90 days">
        <div className={cn("grid grid-cols-3 gap-4", !heartbeat && "sm:grid-cols-6")}>
          <Stat label="Today" value={percent(monitor.uptime_24h)} />
          <Stat label="30 days" value={percent(monitor.uptime_30d)} />
          <Stat label="90 days" value={percent(monitor.uptime_90d)} />
          {heartbeat ? null : (
            <>
              <Stat label="p50 latency, 24h" value={ms(monitor.latency_24h?.p50)} />
              <Stat label="p95 latency, 24h" value={ms(monitor.latency_24h?.p95)} />
              <Stat label="Max latency, 24h" value={ms(monitor.latency_24h?.max)} />
            </>
          )}
        </div>
        <UptimeBars bars={monitor.bars} className="mt-4" />
      </LayerCard>
      {heartbeat ? null : (
        <LayerCard title="Latency">
          <LatencyChart checks={monitor.recent ?? []} />
        </LayerCard>
      )}
      <LayerCard
        title="Recent checks"
        flush
        actions={
          <label className="flex items-center gap-2 text-[0.8125rem] text-[var(--ui-fg-dim)]">
            Failures only
            <Switch checked={failuresOnly} onCheckedChange={(on) => { setFailuresOnly(on); setChecksPage(0); }} aria-label="Failures only" />
          </label>
        }
      >
        {checks.length === 0 ? (
          failuresOnly ? (
            <CardText title="No failed checks" body={`None of the last ${monitor.recent?.length ?? 0} checks failed or was degraded.`} />
          ) : (
            <CardText title="No checks yet" body={heartbeat ? (monitor.active ? "The first ping appears here." : canEdit ? "Resume the monitor to accept pings." : "An editor can resume the monitor to accept pings.") : monitor.active ? "The first result appears here in a few seconds." : canEdit ? "Resume the monitor to run checks." : "An editor can resume the monitor to run checks."} />
          )
        ) : (
          <DataTable
            columns={columns}
            rows={shown}
            rowKey={(check) => check.id}
            sort={checksSort}
            onSort={(key) => {
              setChecksSort((current) => nextSort(current, key));
              setChecksPage(0);
            }}
          />
        )}
        {pages > 1 ? (
          <div className="flex items-center justify-between gap-3 border-t border-[var(--ui-divider)] px-4 py-2 text-[0.8125rem] text-[var(--ui-fg-faint)]">
            <span>
              Showing {pageIndex * checksPerPage + 1}-{pageIndex * checksPerPage + shown.length} of {checks.length}
            </span>
            <div className="flex gap-2">
              <Button size="sm" onClick={() => setChecksPage(pageIndex - 1)} disabled={pageIndex === 0}>Previous</Button>
              <Button size="sm" onClick={() => setChecksPage(pageIndex + 1)} disabled={pageIndex >= pages - 1}>Next</Button>
            </div>
          </div>
        ) : null}
      </LayerCard>
      <IncidentsCard incidents={monitor.incidents} />
      {monitor.agent_id || !canEdit ? null : <MonitorDialog open={editing} onClose={() => setEditing(false)} monitor={monitor} />}
      <ConfirmDialog
        open={deleting}
        title="Delete monitor?"
        description={`${monitor.name} and its check history will be deleted.`}
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => remove.mutate()}
        onClose={() => setDeleting(false)}
      />
    </div>
  );
}

const checksPerPage = 20;

const checkColumns: Column<Check>[] = [
  {
    key: "result",
    header: "Result",
    sort: (check) => stateLabel[check.status] ?? check.status,
    cell: (check) => <StatusBadge tone={checkTone[check.status] ?? "info"}>{stateLabel[check.status] ?? check.status}</StatusBadge>,
  },
  { key: "status", header: "Status", sort: (check) => check.status_code, cell: (check) => check.status_code ?? "-" },
  {
    key: "latency",
    header: "Latency",
    sort: (check) => (check.status === "failure" ? null : check.latency_ms),
    cellClassName: "whitespace-nowrap",
    cell: (check) => (check.status === "failure" ? "-" : `${check.latency_ms} ms`),
  },
  { key: "error", header: "Error", sort: (check) => check.error, cell: (check) => check.error || "-" },
  { key: "from", header: "From", sort: regionLabel, cell: regionLabel },
  { key: "when", header: "When", sort: (check) => epoch(check.checked_at), cellClassName: "whitespace-nowrap", cell: (check) => <Ago at={check.checked_at} /> },
];

/** A ping has no status code, latency, or region. */
const pingColumns = checkColumns.filter((column) => !["status", "latency", "from"].includes(column.key));

function regionLabel(check: Check) {
  return check.region === "local" ? "This server" : check.region;
}

type MonitorIncident = MonitorDetail["incidents"][number];

const incidentColumns: Column<MonitorIncident>[] = [
  {
    key: "title",
    header: "Incident",
    sort: (incident) => incident.title,
    cell: (incident) => <Link className="row-link" to={`/incidents/${incident.id}`}>{incident.title}</Link>,
  },
  {
    key: "status",
    header: "Status",
    sort: (incident) => stateLabel[incident.status],
    cell: (incident) => <StatusBadge tone={incidentTone(incident.status)}>{stateLabel[incident.status]}</StatusBadge>,
  },
  { key: "started", header: "Started", sort: (incident) => Date.parse(incident.started_at), cellClassName: "whitespace-nowrap", cell: (incident) => <Ago at={incident.started_at} /> },
  {
    key: "duration",
    header: "Duration",
    sort: (incident) => (incident.resolved_at ? Date.parse(incident.resolved_at) : Date.now()) - Date.parse(incident.started_at),
    cellClassName: "whitespace-nowrap",
    cell: (incident) => (incident.resolved_at ? span(incident.started_at, incident.resolved_at) : `${span(incident.started_at)} so far`),
  },
];

const statePhrase: Record<ShownState, string> = { up: "Up", down: "Down", degraded: "Degraded", pending: "Pending", paused: "Paused" };

function isProblem(status: string) {
  return status === "failure" || status === "degraded";
}

function ms(value: number | undefined) {
  return value == null ? "-" : `${value} ms`;
}

function ProblemBanner({ monitor }: { monitor: MonitorDetail }) {
  const down = monitor.state === "down";
  const error = monitor.last_error;
  return (
    <div
      role="alert"
      className={cn(
        "flex flex-wrap items-start gap-3 rounded-lg border px-4 py-3 text-[0.8125rem]",
        down
          ? "border-[color-mix(in_oklab,var(--ui-error)_45%,transparent)] bg-[color-mix(in_oklab,var(--ui-error)_8%,transparent)]"
          : "border-[color-mix(in_oklab,var(--ui-warning)_45%,transparent)] bg-[color-mix(in_oklab,var(--ui-warning)_8%,transparent)]",
      )}
    >
      <div className="min-w-0 flex-1 space-y-1">
        {monitor.agent_offline ? (
          <>
            <p className="font-medium text-[var(--ui-fg)]">The agent is offline.</p>
            <p className="text-[var(--ui-fg-dim)]">Nothing checks this monitor until the agent reports again, so its real state is unknown. No check failed.</p>
          </>
        ) : (
          <>
            <p className="font-medium text-[var(--ui-fg)]">{error?.error ?? (down ? "The checks are failing." : "The checks are slow.")}</p>
            <p className="text-[var(--ui-fg-dim)]">
              {failureCount(monitor)}
              {error ? <> Last error <Ago at={error.checked_at} />.</> : null}
            </p>
          </>
        )}
      </div>
      {monitor.open_incident_id ? <Link className={smallButton} to={`/incidents/${monitor.open_incident_id}`}>View incident</Link> : null}
    </div>
  );
}

function IncidentsCard({ incidents }: { incidents: MonitorDetail["incidents"] }) {
  return (
    <LayerCard title="Incidents" description="The last 10 for this monitor." flush>
      {incidents.length === 0 ? (
        <CardText title="No incidents" body="An incident opens when the checks fail enough times in a row." />
      ) : (
        <DataTable columns={incidentColumns} rows={incidents} rowKey={(incident) => incident.id} rowLink={(incident) => `/incidents/${incident.id}`} />
      )}
    </LayerCard>
  );
}

const linkClass = "font-medium text-[var(--ui-fg)] underline-offset-2 hover:underline";
const smallButton = "button h-7 px-2 text-xs";

/** What this monitor is connected to. Editors get a link to fix each missing part. */
function SetupCard({ monitor, canEdit, bannerShown }: { monitor: MonitorDetail; canEdit: boolean; bannerShown: boolean }) {
  const channels = monitor.alert_channel_count;
  const pages = monitor.status_pages;
  return (
    <LayerCard title="Setup" info="Who hears about a failure, and where it shows.">
      <ul className="flex flex-col gap-4">
        <SetupItem
          tone={channels > 0 ? "success" : "neutral"}
          label={channels > 0 ? "On" : "Off"}
          title="Alerts"
          action={canEdit && channels === 0 ? <Link className={smallButton} to="/notifications">Add a channel</Link> : null}
        >
          {channels === 0
            ? "No alert channel. A failure opens an incident, but nobody is told."
            : canEdit
              ? `Sent to ${monitor.alert_channels.map((channel) => `${channel.name} (${providerLabel[channel.provider]})`).join(", ")}.`
              : `Sent to ${channels} alert ${channels === 1 ? "channel" : "channels"}.`}
        </SetupItem>
        <SetupItem
          tone={pages.length > 0 ? "success" : "neutral"}
          label={pages.length > 0 ? "On" : "Off"}
          title="Status pages"
          action={canEdit && pages.length === 0 ? <Link className={smallButton} to="/pages">Add to a page</Link> : null}
        >
          {pages.length === 0 ? (
            "Not shown on a status page."
          ) : (
            <>
              Shown on{" "}
              {pages.map((page, index) => (
                <span key={page.id}>
                  {index > 0 ? ", " : null}
                  {canEdit ? <Link className={linkClass} to={`/pages/${page.id}`}>{page.title}</Link> : page.title}
                </span>
              ))}
              .
            </>
          )}
        </SetupItem>
        <SetupItem
          tone={monitor.open_incident_id ? "error" : "success"}
          label={monitor.open_incident_id ? "Open" : "None"}
          title="Incident"
          action={monitor.open_incident_id && !bannerShown ? <Link className={smallButton} to={`/incidents/${monitor.open_incident_id}`}>View incident</Link> : null}
        >
          {monitor.open_incident_id ? "An incident is open for this monitor." : "No open incident."}
        </SetupItem>
      </ul>
    </LayerCard>
  );
}

function SetupItem({ tone, label, title, action, children }: { tone: Tone; label: string; title: string; action: ReactNode; children: ReactNode }) {
  return (
    <li className="flex flex-wrap items-center gap-3">
      <span className="w-16 shrink-0"><StatusBadge tone={tone}>{label}</StatusBadge></span>
      <div className="min-w-0 flex-1">
        <p className="text-[0.8125rem] font-medium text-[var(--ui-fg)]">{title}</p>
        <p className="text-[0.8125rem] text-[var(--ui-fg-dim)]">{children}</p>
      </div>
      {action}
    </li>
  );
}

function HeartbeatCard({ monitor, canEdit }: { monitor: MonitorDetail; canEdit: boolean }) {
  const client = useQueryClient();
  const [confirming, setConfirming] = useState(false);
  const rotate = useMutation({
    mutationFn: () => api<MonitorDetail>(`/api/monitors/${monitor.id}/heartbeat-token`, { method: "POST" }),
    onSuccess: (saved) => {
      client.setQueryData(["monitor", saved.id], saved);
      setConfirming(false);
    },
  });
  return (
    <>
      <LayerCard
        title="Ping"
        info="The job calls this URL when it finishes. A late or failed ping opens an incident."
        actions={canEdit ? <Button onClick={() => setConfirming(true)}>Rotate URL</Button> : null}
      >
        <div className="flex flex-col gap-3">
          {monitor.ping_url ? (
            <>
              <CopyInput value={monitor.ping_url} label="Copy ping URL" />
              <CodeBlock file="Crontab" code={crontabLine(monitor)} />
            </>
          ) : (
            <p className="text-[0.8125rem] text-[var(--ui-fg-dim)]">The ping URL is shown to editors.</p>
          )}
          <dl className="grid grid-cols-2 gap-3 text-[0.8125rem] sm:grid-cols-4">
            {heartbeatDetails(monitor).map((detail) => (
              <div key={detail.label} className="min-w-0">
                <dt className="text-[0.75rem] text-[var(--ui-fg-faint)]">{detail.label}</dt>
                <dd className="mt-0.5 text-[var(--ui-fg)]" title={detail.title}>{detail.value}</dd>
              </div>
            ))}
          </dl>
          <p className="text-[0.8125rem] text-[var(--ui-fg-dim)]">
            Sentry check-ins use slug <span className="font-mono">{monitor.slug}</span> and environment <span className="font-mono">{monitor.environment}</span>.
          </p>
        </div>
      </LayerCard>
      <ConfirmDialog
        open={confirming}
        title={`Rotate the ping URL of ${monitor.name}?`}
        description="The current URL stops working at once. The job must use the new one."
        confirmLabel="Rotate URL"
        pending={rotate.isPending}
        error={rotate.error}
        onConfirm={() => rotate.mutate()}
        onClose={() => {
          setConfirming(false);
          rotate.reset();
        }}
      />
    </>
  );
}

function useMonitorLabel() {
  const scope = useListScope({ allProjects: true });
  const agents = useQuery({ queryKey: scope.key("agents"), queryFn: () => api<Agent[]>(scope.path("/api/agents")) });
  return (monitor: Monitor) => {
    const base = monitor.job_type === "heartbeat" ? `HEARTBEAT · ${heartbeatKey(monitor)}` : `${monitor.check_type.toUpperCase()} · ${monitor.url}`;
    if (!monitor.agent_id) return base;
    const agent = agents.data?.find((agent) => agent.id === monitor.agent_id)?.name ?? "unknown";
    return `${base} · agent ${agent}`;
  };
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <div className="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)]">{label}</div>
      <div className="mt-1 text-xl font-semibold text-[var(--ui-fg)]">{value}</div>
    </div>
  );
}

const probeTypes: { value: JobType; label: string }[] = [{ value: "http", label: "HTTP" }, { value: "tcp", label: "TCP" }];
const schedules: { value: Draft["schedule"]; label: string }[] = [{ value: "interval", label: "Interval" }, { value: "crontab", label: "Crontab" }];
const methods = ["GET", "POST", "HEAD", "PUT", "PATCH", "DELETE"].map((method) => ({ value: method, label: method }));

const advancedFields = ["method", "headers", "body", "expected_status", "timeout_ms", "degraded_after_ms", "failure_threshold", "slug", "environment", "max_runtime_seconds", "assertions", "certificate_days", "description"];

function MonitorDialog({ open, onClose, monitor }: { open: boolean; onClose: () => void; monitor?: MonitorDetail }) {
  const client = useQueryClient();
  const navigate = useNavigate();
  const [projectId, setProjectId] = useProjectChoice();
  const [draft, setDraft] = useState<Draft>(monitor ? draftFrom(monitor) : emptyDraft);
  const [advanced, setAdvanced] = useState(Boolean(monitor));
  const [fields, setFields] = useState<Record<string, string>>({});
  const timeZonesId = useId();
  const target = resolved(draft);
  const heartbeat = target.job_type === "heartbeat";
  const body = () => JSON.stringify({ ...payload(draft), project_id: monitor?.project_id ?? projectId });
  // Test fills blank header values and body from the saved monitor.
  const testBody = () => JSON.stringify({ ...payload(draft), project_id: monitor?.project_id ?? projectId, monitor_id: monitor?.id });
  const keepsBody = Boolean(monitor?.has_body) && !draft.clear_body;
  function setHeader(index: number, patch: Partial<Draft["headers"][number]>) {
    update({ headers: draft.headers.map((header, at) => (at === index ? { ...header, ...patch } : header)) });
  }
  function showFields(error: Error) {
    const next = error instanceof ApiError ? error.fields ?? {} : {};
    setFields(next);
    if (advancedFields.some((field) => next[field])) setAdvanced(true);
  }
  const test = useMutation({
    mutationFn: () => api<CheckOutcome>("/api/monitors/test", { method: "POST", body: testBody() }),
    onError: showFields,
  });
  const save = useMutation({
    mutationFn: () =>
      api<MonitorDetail>(monitor ? `/api/monitors/${monitor.id}` : "/api/monitors", {
        method: monitor ? "PUT" : "POST",
        body: body(),
      }),
    onSuccess: async (saved) => {
      client.setQueryData(["monitor", saved.id], saved);
      await client.invalidateQueries({ queryKey: ["monitors"] });
      await client.invalidateQueries({ queryKey: ["overview"] });
      close();
      if (!monitor) navigate(`/monitors/${saved.id}`);
    },
    onError: showFields,
  });

  function update(patch: Partial<Draft>) {
    setDraft((current) => ({ ...current, ...patch }));
    test.reset();
  }

  function close() {
    setDraft(monitor ? draftFrom(monitor) : emptyDraft);
    setAdvanced(Boolean(monitor));
    setFields({});
    test.reset();
    save.reset();
    onClose();
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    setFields({});
    save.mutate();
  }

  const fieldError = Object.keys(fields).length > 0;
  return (
    <Dialog open={open} onClose={close} title={monitor ? "Edit monitor" : "New monitor"} description={heartbeat ? "A job pings a unique URL on a schedule." : "Paste what to check. Owlee fills in the rest."}>
      <form className="space-y-3" onSubmit={submit}>
        {heartbeat ? null : (
          <>
            <Field label="URL or host:port" error={fields.url}>
              <Input
                value={draft.url}
                onChange={(event) => update({ url: event.target.value })}
                placeholder="example.com or db.internal:5432"
                autoFocus={!monitor}
                required
              />
            </Field>
            {target.url && target.url !== draft.url.trim() ? (
              <p className="-mt-1 text-[0.75rem] text-[var(--ui-fg-faint)]">Checks {target.url}</p>
            ) : null}
          </>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Name" error={fields.name}>
            <Input value={target.name} onChange={(event) => update({ name: event.target.value, name_edited: true })} placeholder={heartbeat ? "Nightly backup" : "Taken from the URL"} required autoFocus={!monitor && heartbeat} />
          </Field>
          <Field label="Type">
            <Select
              value={target.job_type}
              options={monitor && !heartbeat ? probeTypes : [...probeTypes, { value: "heartbeat", label: "Heartbeat" }]}
              disabled={Boolean(monitor) && heartbeat}
              onChange={(job_type) => update({ ...typeDefaults(target.job_type, job_type), job_type, type_edited: true, url: job_type === "heartbeat" ? draft.url : normalizeTarget(job_type, draft.url), name_edited: job_type === "heartbeat" ? true : draft.name_edited })}
              aria-label="Type"
            />
          </Field>
        </div>
        <div className="grid gap-3 sm:grid-cols-2">
          {heartbeat ? (
            <Field label="Schedule">
              <Select value={draft.schedule} options={schedules} onChange={(schedule) => update({ schedule })} aria-label="Schedule" />
            </Field>
          ) : null}
          {heartbeat && draft.schedule === "crontab" ? (
            <>
              <Field label="Crontab" error={fields.crontab}>
                <Input className="font-mono" value={draft.crontab} onChange={(event) => update({ crontab: event.target.value })} placeholder="0 3 * * *" required />
              </Field>
              <Field label="Time zone" error={fields.timezone}>
                <Input value={draft.timezone} onChange={(event) => update({ timezone: event.target.value })} list={timeZonesId} placeholder="UTC" required />
                <datalist id={timeZonesId}>{timeZones.map((zone) => <option key={zone} value={zone} />)}</datalist>
              </Field>
            </>
          ) : (
            <Field label="Interval" error={fields.interval_seconds}>
              <Select value={draft.interval_seconds} options={intervalOptions(target.job_type, monitor?.interval_seconds)} onChange={(interval_seconds) => update({ interval_seconds })} aria-label="Interval" />
            </Field>
          )}
          {heartbeat ? (
            <Field label="Grace period" hint="seconds" error={fields.grace_seconds}>
              <Input value={draft.grace_seconds} onChange={(event) => update({ grace_seconds: event.target.value })} inputMode="numeric" required />
            </Field>
          ) : null}
          {monitor ? null : <ProjectField value={projectId} onChange={setProjectId} error={fields.project_id} />}
        </div>
        <Collapsible title="Advanced" open={advanced} onOpenChange={setAdvanced}>
          <div className="space-y-3">
            {target.job_type === "http" ? (
              <div className="grid gap-3 sm:grid-cols-2">
                <Field label="Method">
                  <Select value={draft.method} options={methods} onChange={(method) => update({ method })} aria-label="Method" />
                </Field>
                <Field label="Expected status" hint="blank = any 2xx" error={fields.expected_status}>
                  <Input value={draft.expected_status} onChange={(event) => update({ expected_status: event.target.value })} inputMode="numeric" />
                </Field>
              </div>
            ) : null}
            {heartbeat ? (
              <div className="grid gap-3 sm:grid-cols-2">
                <Field label="Slug" hint="Sentry monitor_slug" error={fields.slug}>
                  <Input value={draft.slug} onChange={(event) => update({ slug: event.target.value })} placeholder="Taken from the name" />
                </Field>
                <Field label="Environment" hint="Sentry environment" error={fields.environment}>
                  <Input value={draft.environment} onChange={(event) => update({ environment: event.target.value })} placeholder="production" />
                </Field>
              </div>
            ) : null}
            <div className={cn("grid gap-3", heartbeat ? "sm:grid-cols-2" : "sm:grid-cols-3")}>
              {heartbeat ? (
                <Field label="Maximum run time" hint="seconds, Sentry check-ins" error={fields.max_runtime_seconds}>
                  <Input value={draft.max_runtime_seconds} onChange={(event) => update({ max_runtime_seconds: event.target.value })} inputMode="numeric" />
                </Field>
              ) : (
                <>
                  <Field label="Timeout" hint="seconds" error={fields.timeout_ms}>
                    <Input value={draft.timeout_seconds} onChange={(event) => update({ timeout_seconds: event.target.value })} />
                  </Field>
                  <Field label="Degraded after" hint="ms" error={fields.degraded_after_ms}>
                    <Input value={draft.degraded_after_ms} onChange={(event) => update({ degraded_after_ms: event.target.value })} />
                  </Field>
                </>
              )}
              <Field label="Failures" hint="before down" error={fields.failure_threshold}>
                <Input value={draft.failure_threshold} onChange={(event) => update({ failure_threshold: event.target.value })} />
              </Field>
            </div>
            {target.job_type === "http" ? (
              <div className="space-y-3">
                {monitor?.request_unreadable ? (
                  <p className="field-error">The saved headers and body do not open with OWLEE_APP_KEY. Enter them again.</p>
                ) : null}
                <div>
                  <span className="field-label">
                    <span>Headers</span>
                    {draft.headers.some((header) => header.saved) ? <span className="ml-auto text-[0.6875rem] font-normal">Leave a value blank to keep it</span> : null}
                  </span>
                  <div className="space-y-2">
                    {draft.headers.map((header, index) => (
                      <div key={index} className="flex gap-2">
                        <Input className="flex-1" value={header.name} onChange={(event) => setHeader(index, { name: event.target.value })} placeholder="Authorization" aria-label="Header name" />
                        <Input
                          className="flex-1"
                          type="password"
                          autoComplete="new-password"
                          value={header.value}
                          onChange={(event) => setHeader(index, { value: event.target.value })}
                          placeholder={header.saved ? "Leave blank to keep" : "Value"}
                          aria-label="Header value"
                        />
                        <Button type="button" onClick={() => update({ headers: draft.headers.filter((_, at) => at !== index) })}>Remove</Button>
                      </div>
                    ))}
                    <Button type="button" size="sm" onClick={() => update({ headers: [...draft.headers, { name: "", value: "", saved: false }] })}>Add header</Button>
                  </div>
                  {fields.headers ? <p className="field-error">{fields.headers}</p> : null}
                </div>
                {["POST", "PUT", "PATCH"].includes(draft.method) || monitor?.has_body ? (
                  <Field label="Request body" hint={keepsBody ? "Leave blank to keep the saved body" : undefined} error={fields.body}>
                    <Textarea value={draft.body} onChange={(event) => update({ body: event.target.value, clear_body: false })} placeholder={keepsBody ? "Saved body hidden" : undefined} />
                  </Field>
                ) : null}
                {keepsBody ? (
                  <Button type="button" size="sm" onClick={() => update({ body: "", clear_body: true })}>Remove saved body</Button>
                ) : monitor?.has_body ? (
                  <p className="text-[0.75rem] text-[var(--ui-fg-faint)]">The saved body is removed on save.</p>
                ) : null}
              </div>
            ) : null}
            {target.job_type === "http" ? (
              <Field label="Body contains" error={fields.assertions}>
                <Input value={draft.body_contains} onChange={(event) => update({ body_contains: event.target.value })} placeholder="optional assertion" />
              </Field>
            ) : null}
            {target.job_type === "http" && target.url.startsWith("https://") ? (
              <Field label="Certificate expiry" hint="fail when fewer days are left" error={fields.certificate_days}>
                <Input value={draft.certificate_days} onChange={(event) => update({ certificate_days: event.target.value })} inputMode="numeric" placeholder="for example 14" />
              </Field>
            ) : null}
            <Field label="Description">
              <Textarea value={draft.description} onChange={(event) => update({ description: event.target.value })} />
            </Field>
          </div>
        </Collapsible>
        {test.data ? <TestResult outcome={test.data} /> : null}
        <ErrorText error={fieldError ? null : save.error || test.error} />
        <div className="flex justify-end gap-2 pt-2">
          <Button type="button" onClick={close}>Cancel</Button>
          {heartbeat ? null : (
            <Button type="button" onClick={() => { setFields({}); test.mutate(); }} disabled={!draft.url.trim() || test.isPending}>
              {test.isPending ? <><Spinner />Testing…</> : "Test"}
            </Button>
          )}
          <Button type="submit" variant="primary" disabled={save.isPending}>{save.isPending ? <><Spinner />Saving…</> : "Save monitor"}</Button>
        </div>
      </form>
    </Dialog>
  );
}

function TestResult({ outcome }: { outcome: CheckOutcome }) {
  const details = [outcome.status_code == null ? null : `HTTP ${outcome.status_code}`, `${outcome.latency_ms} ms`].filter(Boolean).join(" · ");
  return (
    <div role="status" className="rounded-md border border-[var(--ui-divider)] px-3 py-2 text-[0.8125rem]">
      <div className="flex items-center gap-2">
        <StatusBadge tone={checkTone[outcome.status] ?? "neutral"}>{stateLabel[outcome.status]}</StatusBadge>
        <span className="text-[var(--ui-fg-dim)]">{details}</span>
      </div>
      {outcome.error ? <p className="mt-1 text-[var(--ui-fg-dim)]">{outcome.error}</p> : null}
    </div>
  );
}

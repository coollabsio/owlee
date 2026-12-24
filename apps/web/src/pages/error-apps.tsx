import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { ChevronDown } from "reicon-react";
import { Link, useLocation, useNavigate, useParams } from "react-router";
import { Stat } from "@/components/charts";
import { type Column, DataTable } from "@/components/data-table";
import { Badge } from "@/components/issue-badge";
import { ProjectField, ProjectTag } from "@/components/project";
import { CodeBlock, GuideStep } from "@/components/setup-guide";
import { Button, ConfirmDialog, CopyInput, Dialog, ErrorText, Field, FilterChips, FilterValue, Input, LayerCard, LoadMore, NotFound, PageHeader, RowActions, Segmented, Select, Skeleton, Spinner, StatusBadge, Switch, Textarea, useCopy } from "@/components/ui";
import { api, ApiError, type ErrorApp, flattenPages, type SourceMapBundle, type SourceMapBundlePage, withCursor } from "@/lib/api";
import { useCanEdit } from "@/lib/me";
import { type GuideCode, guideFor, isPlatformId, type PlatformGuide, type PlatformId, platformGuides, platformIds, type SourceMapTool, sourceMapUploads } from "@/lib/platform-guides";
import { formatBytes } from "@/lib/replay";
import { cn, fullTime, intakeSummary, timeAgo } from "@/lib/utils";
import { useListScope, useProjectChoice } from "@/lib/workspace";
import { ReplaySettingsCard } from "@/pages/replays";

export function ErrorAppsPage() {
  const canEdit = useCanEdit();
  const scope = useListScope();
  const apps = useQuery({ queryKey: scope.key("apps"), queryFn: () => api<ErrorApp[]>(scope.path("/api/error-apps")) });
  const [open, setOpen] = useState(false);
  const [platformFilter, setPlatformFilter] = useState<string | null>(null);
  const rows = (apps.data ?? []).filter((app) => !platformFilter || app.platform === platformFilter);
  const columns: Column<ErrorApp>[] = [
    {
      key: "name",
      header: "Name",
      sort: (app) => app.name,
      cell: (app) => (
        <>
          <Link className="row-link" to={`/errors/apps/${app.id}`}>
            {app.name}
          </Link>
          <ProjectTag id={app.projectId} />
          {app.quotaExceeded ? (
            <StatusBadge tone="error">Daily quota reached ({app.usedToday}/{app.dailyQuota})</StatusBadge>
          ) : null}
        </>
      ),
    },
    {
      key: "platform",
      header: "Platform",
      sort: (app) => guideFor(app.platform).label,
      cell: (app) => (
        <FilterValue
          active={platformFilter === app.platform}
          label={guideFor(app.platform).label}
          onToggle={() => setPlatformFilter(platformFilter === app.platform ? null : app.platform)}
        >
          <Badge>{guideFor(app.platform).label}</Badge>
        </FilterValue>
      ),
    },
    {
      key: "status",
      header: "Status",
      sort: (app) => (app.lastEventAt ? Date.parse(app.lastEventAt) : null),
      cellClassName: "whitespace-nowrap",
      cell: (app) => (
        <span title={app.lastEventAt ? fullTime(app.lastEventAt) : undefined}>
          {app.lastEventAt ? <StatusBadge tone="success">Last event {timeAgo(app.lastEventAt)}</StatusBadge> : <StatusBadge>Waiting for events</StatusBadge>}
        </span>
      ),
    },
    {
      key: "issues",
      header: "Issues",
      className: "text-right",
      cellClassName: "tabular-nums",
      sort: (app) => app.issueCount,
      cell: (app) => app.issueCount.toLocaleString(),
    },
  ];

  return (
    <div className="flex flex-col gap-6">
      <PageHeader
        title="Apps"
        info="Each app has a Sentry DSN. Paste it into an official SDK and errors land in Issues."
      />
      <LayerCard
        title="All apps"
        actions={canEdit && apps.data?.length !== 0 ? <Button variant="highlighted" onClick={() => setOpen(true)}>New app</Button> : null}
        flush
      >
        {platformFilter ? (
          <div className="border-b border-[var(--ui-divider)] p-2">
            <FilterChips filters={[{ key: "platform", label: `Platform: ${guideFor(platformFilter).label}`, onRemove: () => setPlatformFilter(null) }]} onClear={() => setPlatformFilter(null)} />
          </div>
        ) : null}
        {apps.data && apps.data.length === 0 ? (
          <div className="flex min-h-40 flex-col items-center justify-center px-4 py-10 text-center">
            <h2 className="text-[0.875rem] font-medium text-[var(--ui-fg)]">No apps yet</h2>
            <p className="mx-auto mt-1 max-w-[28rem] text-[0.8125rem] text-[var(--ui-fg-faint)]">
              {canEdit
                ? "An app gives you a DSN and a setup guide. Most SDKs send their first error within a few minutes."
                : "An editor has to create an app before errors can be collected."}
            </p>
            {canEdit ? (
              <Button className="mt-4" variant="highlighted" onClick={() => setOpen(true)}>
                Create your first app
              </Button>
            ) : null}
          </div>
        ) : null}
        {apps.isLoading || (apps.data && apps.data.length > 0) ? (
          <DataTable
            columns={columns}
            rows={rows}
            rowKey={(app) => app.id}
            rowLink={(app) => `/errors/apps/${app.id}`}
            loading={apps.isLoading}
          />
        ) : null}
      </LayerCard>
      <Dialog open={canEdit && open} title="New app" description="Pick the platform you will install the SDK on. The setup guide follows it." onClose={() => setOpen(false)}>
        {open ? <NewAppForm /> : null}
      </Dialog>
    </div>
  );
}

function NewAppForm() {
  const navigate = useNavigate();
  const client = useQueryClient();
  const [name, setName] = useState("");
  const [platform, setPlatform] = useState<PlatformId>("php");
  const [projectId, setProjectId] = useProjectChoice();
  const create = useMutation({
    mutationFn: () =>
      api<ErrorApp>("/api/error-apps", { method: "POST", body: JSON.stringify({ name, platform, project_id: projectId }) }),
    onSuccess: async (app) => {
      client.setQueryData(["app", app.id], app);
      await client.invalidateQueries({ queryKey: ["apps"] });
      navigate(`/errors/apps/${app.id}`);
    },
  });
  return (
    <form
      className="flex flex-col gap-4"
      onSubmit={(event) => {
        event.preventDefault();
        create.mutate();
      }}
    >
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Name">
          <Input value={name} required placeholder={`${platformGuides[platform].label} app`} onChange={(event) => setName(event.target.value)} />
        </Field>
        <Field label="Platform">
          <Select
            aria-label="Platform"
            value={platform}
            options={platformIds.map((id) => ({ value: id, label: platformGuides[id].label }))}
            onChange={setPlatform}
          />
        </Field>
      </div>
      <ProjectField value={projectId} onChange={setProjectId} />
      <ErrorText error={create.error} />
      <div className="flex justify-end">
        <Button variant="highlighted" type="submit" disabled={create.isPending}>
          {create.isPending ? <><Spinner />Creating…</> : "Create app"}
        </Button>
      </div>
    </form>
  );
}

export function ErrorAppDetailPage() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const canEdit = useCanEdit();
  const client = useQueryClient();
  const app = useQuery({
    queryKey: ["app", id],
    queryFn: () => api<ErrorApp>(`/api/error-apps/${id}`),
    refetchInterval: (query) => (query.state.data && !query.state.data.lastEventAt ? 3000 : false),
  });
  // Remembers that this visit started before any event, so the page can celebrate the first one.
  const [sawWaiting, setSawWaiting] = useState(false);
  const [showGuide, setShowGuide] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const { hash } = useLocation();
  useEffect(() => {
    if (hash === `#${UPLOAD_STEP}`) setShowGuide(true);
  }, [hash]);
  const remove = useMutation({
    mutationFn: () => api(`/api/error-apps/${id}`, { method: "DELETE" }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["apps"] });
      navigate("/errors/apps");
    },
  });

  if (app.isLoading) {
    return (
      <div className="flex flex-col gap-6" aria-busy="true">
        <div className="space-y-2">
          <Skeleton className="h-3 w-32" />
          <Skeleton className="h-6 w-48" />
          <Skeleton className="h-3 w-72" />
        </div>
        <LayerCard><Skeleton className="h-16 w-full" /></LayerCard>
        <LayerCard><Skeleton className="h-40 w-full" /></LayerCard>
      </div>
    );
  }
  if (app.isError || !app.data) {
    return <NotFound error={app.error} title="App not found" body="This app was deleted, or it belongs to a workspace you are not in." back={{ to: "/errors/apps", label: "All apps" }} />;
  }
  const data = app.data;
  const receiving = data.lastEventAt != null;
  if (!receiving && !sawWaiting) setSawWaiting(true);

  return (
    <div className="flex flex-col gap-6">
      <div>
        <nav className="mb-2 flex items-center gap-2 text-[0.8125rem] text-[var(--ui-fg-faint)]">
          <Link to="/errors/apps">Apps</Link>
          <span>/</span>
          <span className="text-[var(--ui-fg-dim)]">{data.name}</span>
        </nav>
        <PageHeader
          title={data.name}
          keepTitle
          description={`App id ${data.id} · ${guideFor(data.platform).label}`}
          actions={
            canEdit ? (
              <Button variant="danger" onClick={() => setConfirming(true)}>
                Delete app
              </Button>
            ) : null
          }
        />
      </div>
      {receiving ? (
        <LayerCard
          title={sawWaiting ? "First event received" : "Activity"}
          description={sawWaiting ? "The SDK is connected. Errors from now on are grouped into issues." : undefined}
          actions={
            <Link className="button button-highlighted" to={`/errors?app=${data.id}`}>
              View issues
            </Link>
          }
        >
          <div className="grid grid-cols-2 gap-4 md:grid-cols-4">
            <Stat label="Issues" value={data.issueCount.toLocaleString()} />
            <Stat label="Events" value={data.eventCount.toLocaleString()} />
            <div title={fullTime(data.lastEventAt)}>
              <Stat label="Last event" value={timeAgo(data.lastEventAt)} />
            </div>
            <Stat label="Today" value={`${data.usedToday.toLocaleString()} / ${data.dailyQuota.toLocaleString()}`} />
          </div>
        </LayerCard>
      ) : (
        <LayerCard
          title="Waiting for the first event"
          info="Follow the steps below. This page checks for new events every few seconds."
          actions={<StatusBadge tone="info">Listening</StatusBadge>}
        >
          <p className="text-[0.8125rem] text-[var(--ui-fg-faint)]">
            Nothing received yet. If the test error does not show up within a minute, check that the DSN below matches the one in
            your app and that your app can reach this server.
          </p>
        </LayerCard>
      )}
      <SetupGuide app={data} open={!receiving || showGuide} onToggle={receiving ? () => setShowGuide((value) => !value) : undefined} />
      <SourceMapsCard app={data} />
      <DsnCard dsn={data.dsn} />
      <AppQuota key={String(data.quotaOverride ?? "inherit")} app={data} />
      <IngestProtection key={JSON.stringify([data.allowedDomains, data.inboundFilters, data.spikeProtection, data.acceptCheckIns])} app={data} />
      <ReplaySettingsCard key={JSON.stringify([data.replays.enabled, data.replays.dailyBytes, data.replays.hourlyLimit])} app={data} />
      <ConfirmDialog
        open={confirming}
        title="Delete app?"
        description={`${data.name}, its ${data.issueCount.toLocaleString()} issues, and every stored event are deleted. SDKs using this DSN are rejected. This cannot be undone.`}
        confirmLabel="Delete app"
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => remove.mutate()}
        onClose={() => setConfirming(false)}
      />
    </div>
  );
}

/* While the app has no events the guide stays open; after that it collapses like the issue page sections. */
function SetupGuide({ app, open, onToggle }: { app: ErrorApp; open: boolean; onToggle?: () => void }) {
  const [platform, setPlatform] = useState<PlatformId>(isPlatformId(app.platform) ? app.platform : "other");
  const guide = guideFor(platform);
  const { hash } = useLocation();
  useEffect(() => {
    if (hash === `#${UPLOAD_STEP}`) setPlatform((current) => (guideFor(current).sourceMaps ? current : "javascript"));
  }, [hash]);
  const { copied, copy } = useCopy();
  const heading = (
    <div className="min-w-0 py-0.5">
      <h2>Set up the SDK</h2>
      {open ? <p>{`Three steps for ${guide.label}${guide.sourceMaps ? ", and an optional fourth" : ""}. Full reference in the official docs.`}</p> : null}
    </div>
  );
  return (
    <section className="layer-card">
      <header className={open ? undefined : "!pb-1"}>
        {onToggle ? (
          <button type="button" className="flex items-start gap-1.5 text-left" onClick={onToggle} aria-expanded={open}>
            <ChevronDown className={cn("mt-1.5 size-3.5 shrink-0 text-[var(--ui-fg-faint)] transition-transform", !open && "-rotate-90")} aria-hidden="true" />
            {heading}
          </button>
        ) : (
          heading
        )}
        {open ? (
          <div className="flex flex-wrap items-center gap-2">
            <div className="w-44">
              <Select
                aria-label="Platform"
                value={platform}
                onChange={setPlatform}
                options={platformIds.map((id) => ({ value: id, label: platformGuides[id].label }))}
              />
            </div>
            <Button onClick={() => void copy(agentPrompt(app, guide))}>{copied ? "Copied" : "Copy AI prompt"}</Button>
            <a className="button" href={guide.docs} target="_blank" rel="noreferrer">
              Docs
            </a>
          </div>
        ) : null}
      </header>
      {open ? (
        <div className="layer-card-body">
          <ol className="flex flex-col gap-6">
            <GuideStep number={1} title={`Install ${guide.sdk}`}>
              <CodeBlock {...guide.install} />
            </GuideStep>
            <GuideStep number={2} title="Configure it with your DSN">
              {guide.configure(app.dsn).map((block) => (
                <CodeBlock key={block.code} {...block} />
              ))}
            </GuideStep>
            <GuideStep number={3} title="Send a test error">
              {guide.test ? <CodeBlock {...guide.test} /> : null}
              <CodeBlock file={guide.test ? "No SDK at hand? Send one with curl" : "Send one with curl"} code={curlTest(app)} />
            </GuideStep>
            {guide.sourceMaps ? <SourceMapStep app={app} /> : null}
          </ol>
        </div>
      ) : null}
    </section>
  );
}

function DsnCard({ dsn }: { dsn: string }) {
  return (
    <LayerCard
      title="Sentry DSN"
      info="Use this with any official Sentry SDK. The public key identifies the app. It is not a secret, which is why browser SDKs can ship it."
    >
      <CopyInput value={dsn} label="Copy DSN" className="text-[0.8125rem]" />
    </LayerCard>
  );
}

/** A prompt for an AI coding agent that sets up the SDK in the user's codebase. */
function agentPrompt(app: ErrorApp, guide: PlatformGuide) {
  const block = ({ file, code }: GuideCode) => `${file ? `${file}:\n` : ""}\`\`\`\n${code}\n\`\`\``;
  return [
    `Set up error tracking in this ${guide.label} project. Owlee is a Sentry-compatible server, so use the official Sentry SDK (${guide.sdk}) and point it at the DSN below.`,
    `DSN: ${app.dsn}`,
    `1. Install ${guide.sdk}:\n${block(guide.install)}`,
    `2. Configure it with the DSN. Follow the conventions of this codebase (for example, read the DSN from an environment variable or config file if the project does that):\n${guide.configure(app.dsn).map(block).join("\n\n")}`,
    `3. Tell me how to send a test error, so I can confirm that events arrive in Owlee:\n${block(guide.test ?? { file: "With curl", code: curlTest(app) })}`,
    `Do not change unrelated code. Official reference: ${guide.docs}`,
  ].join("\n\n");
}

const UPLOAD_STEP = "upload-source-maps";
const SOURCE_MAP_TOOLS: { value: SourceMapTool; label: string }[] = [
  { value: "vite", label: "Vite plugin" },
  { value: "cli", label: "sentry-cli" },
];

function SourceMapStep({ app }: { app: ErrorApp }) {
  const [tool, setTool] = useState<SourceMapTool>("vite");
  const { hash } = useLocation();
  useEffect(() => {
    if (hash === `#${UPLOAD_STEP}`) document.getElementById(UPLOAD_STEP)?.scrollIntoView({ behavior: "smooth", block: "start" });
  }, [hash]);
  return (
    <GuideStep id={UPLOAD_STEP} number={4} title="Upload source maps (optional)">
      <p className="text-[0.8125rem] text-[var(--ui-fg-dim)]">
        Minified stack traces are hard to read. Upload your source maps at each build, and Owlee shows the original files and lines.
        You need a token with Source maps write access.{" "}
        <Link className="text-[var(--ui-accent-light)]" to="/settings/api?scope=sourcemaps:write">
          Create a token
        </Link>
      </p>
      <div>
        <Segmented aria-label="Upload tool" value={tool} options={SOURCE_MAP_TOOLS} onChange={setTool} />
      </div>
      {sourceMapUploads(publicBase(app), app.slug)[tool].map((block) => (
        <CodeBlock key={block.code} {...block} />
      ))}
      <p className="text-[0.8125rem] text-[var(--ui-fg-dim)]">
        {tool === "vite"
          ? 'Set OWLEE_SOURCEMAPS_TOKEN in your build environment. With sourcemap "hidden", browsers do not load the maps.'
          : "Run these commands where the build has written ./dist."}{" "}
        After the upload, delete the .map files from the deploy output, so they are not public.
      </p>
    </GuideStep>
  );
}

/** Uploaded source map bundles of the app, newest first. */
function SourceMapsCard({ app }: { app: ErrorApp }) {
  const canEdit = useCanEdit();
  const client = useQueryClient();
  const [deleting, setDeleting] = useState<SourceMapBundle | null>(null);
  const { hash } = useLocation();
  const list = useInfiniteQuery({
    queryKey: ["sourcemaps", app.id],
    queryFn: ({ pageParam }) => api<SourceMapBundlePage>(withCursor(`/api/error-apps/${app.id}/sourcemaps`, pageParam)),
    initialPageParam: "",
    getNextPageParam: (page) => page.nextCursor ?? undefined,
  });
  // Again once the rows load, because the cards above can grow first.
  useEffect(() => {
    if (hash === "#source-maps") document.getElementById("source-maps")?.scrollIntoView({ behavior: "smooth", block: "start" });
  }, [hash, list.isSuccess]);
  const rows = flattenPages(list.data?.pages.map((page) => page.items));
  const remove = useMutation({
    mutationFn: (bundle: SourceMapBundle) => api(`/api/error-apps/${app.id}/sourcemaps/${bundle.id}`, { method: "DELETE" }),
    onSuccess: async () => {
      setDeleting(null);
      await client.invalidateQueries({ queryKey: ["sourcemaps", app.id] });
    },
  });
  const columns: Column<SourceMapBundle>[] = [
    {
      key: "uploaded",
      header: "Uploaded",
      cellClassName: "whitespace-nowrap",
      cell: (row) => <span title={fullTime(row.createdAt)}>{timeAgo(row.createdAt)}</span>,
    },
    {
      key: "kind",
      header: "Type",
      cellClassName: "whitespace-nowrap",
      cell: (row) =>
        row.kind === "proguard" ? <span title={row.debugId ? `UUID ${row.debugId}` : undefined}>ProGuard mapping</span> : "Source maps",
    },
    {
      key: "release",
      header: "Release",
      cellClassName: "break-all",
      cell: (row) => (row.release ? [row.release, row.dist].filter(Boolean).join(" · ") : <span className="text-[var(--ui-fg-faint)]">No release</span>),
    },
    { key: "files", header: "Files", className: "text-right", cellClassName: "tabular-nums", cell: (row) => row.fileCount.toLocaleString() },
    { key: "skipped", header: "Skipped", className: "text-right", cellClassName: "tabular-nums", cell: (row) => row.skippedCount.toLocaleString() },
    { key: "size", header: "Size", className: "text-right", cellClassName: "whitespace-nowrap tabular-nums", cell: (row) => formatBytes(row.size) },
    {
      key: "used",
      header: "Last used",
      cellClassName: "whitespace-nowrap",
      cell: (row) => (row.lastUsedAt ? <span title={fullTime(row.lastUsedAt)}>{timeAgo(row.lastUsedAt)}</span> : "Never"),
    },
    ...(canEdit
      ? [
          {
            key: "actions",
            header: "Actions",
            className: "text-right",
            cell: (row: SourceMapBundle) => <RowActions label={`Bundle uploaded ${timeAgo(row.createdAt)}`} actions={[{ label: "Delete", danger: true, onSelect: () => setDeleting(row) }]} />,
          },
        ]
      : []),
  ];
  return (
    <div id="source-maps" className="scroll-mt-20">
      <LayerCard title="Source maps" info="Source map bundles and ProGuard mappings uploaded from builds. Owlee uses them to show original files and lines in JavaScript and Android stack traces." flush>
        {list.isError ? (
          <div className="p-4"><ErrorText error={list.error} /></div>
        ) : !list.isLoading && rows.length === 0 ? (
          <p className="p-6 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
            No source maps yet.{" "}
            <Link className="text-[var(--ui-accent-light)]" to={`#${UPLOAD_STEP}`}>
              See how to upload them
            </Link>
          </p>
        ) : (
          <>
            <DataTable columns={columns} rows={rows} rowKey={(row) => row.id} loading={list.isLoading} />
            <LoadMore query={list} label="Load older bundles" />
          </>
        )}
      </LayerCard>
      <ConfirmDialog
        open={deleting !== null}
        title="Delete source maps?"
        description={`The ${deleting?.fileCount.toLocaleString() ?? ""} files of this bundle are deleted for this app. Stored events keep their resolved frames. New events from this build stay minified.`}
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => deleting && remove.mutate(deleting)}
        onClose={() => {
          setDeleting(null);
          remove.reset();
        }}
      />
    </div>
  );
}

/** The server's public origin, with any path prefix, as the DSN names it. */
function publicBase(app: ErrorApp) {
  const dsn = new URL(app.dsn);
  return `${dsn.protocol}//${dsn.host}${dsn.pathname.replace(/\/[^/]*$/, "")}`;
}

function curlTest(app: ErrorApp) {
  const base = publicBase(app);
  return [
    `curl -X POST '${base}/api/${app.id}/store/' \\`,
    `  -H 'Content-Type: application/json' \\`,
    `  -H 'X-Sentry-Auth: Sentry sentry_key=${app.publicKey}, sentry_version=7' \\`,
    `  -d '{"message":"Owlee test error","level":"error"}'`,
  ].join("\n");
}

function resetWhen(iso: string) {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "00:00 UTC";
  return `${date.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", timeZone: "UTC" })} UTC`;
}

function AppQuota({ app }: { app: ErrorApp }) {
  const client = useQueryClient();
  const canEdit = useCanEdit();
  const [value, setValue] = useState(app.quotaOverride == null ? "" : String(app.quotaOverride));
  const save = useMutation({
    mutationFn: (daily: number | null) =>
      api<ErrorApp>(`/api/error-apps/${app.id}/quota`, {
        method: "PUT",
        body: JSON.stringify({ daily_quota: daily }),
      }),
    onSuccess: (data) => {
      client.setQueryData(["app", app.id], data);
      setValue(data.quotaOverride == null ? "" : String(data.quotaOverride));
      void client.invalidateQueries({ queryKey: ["apps"] });
      void client.invalidateQueries({ queryKey: ["dashboard"] });
    },
  });
  const inherited = app.quotaOverride == null;
  return (
    <LayerCard
      title="Daily cap"
      description={inherited ? (canEdit ? "Empty inherits the number from Admin → Ingest quotas." : "This app uses the instance default cap.") : "This app uses its own cap instead of the instance default."}
      actions={app.quotaExceeded ? <StatusBadge tone="error">Cap reached</StatusBadge> : null}
    >
      <p className="mb-3 text-[0.8125rem] text-[var(--ui-fg-faint)]">
        {app.usedToday.toLocaleString()} of {app.dailyQuota.toLocaleString()} errors accepted today.
        {app.quotaExceeded ? " Further events are rejected until the counter resets." : ""} Resets {resetWhen(app.resetsAt)}.
      </p>
      <p className="mb-3 text-[13px] text-[var(--ui-fg-faint)]">{intakeSummary(app.intake)}</p>
      {canEdit ? <form
        className="flex flex-col gap-3 sm:flex-row sm:items-end"
        onSubmit={(event) => {
          event.preventDefault();
          const trimmed = value.trim();
          save.mutate(trimmed === "" ? null : Number(trimmed));
        }}
      >
        <div className="sm:w-56">
          <Field label="Errors per day">
            <Input inputMode="numeric" pattern="[0-9]*" title="A whole number" placeholder="Inherit" value={value} onChange={(event) => setValue(event.target.value)} />
          </Field>
        </div>
        <Button variant="highlighted" type="submit" disabled={save.isPending}>{save.isPending ? <><Spinner />Saving…</> : "Save cap"}</Button>
        {app.quotaOverride != null ? (
          <Button type="button" disabled={save.isPending} onClick={() => save.mutate(null)}>Inherit</Button>
        ) : null}
      </form> : null}
      {save.error ? <p className="field-error">{(save.error as Error).message}</p> : null}
    </LayerCard>
  );
}

function IngestProtection({ app }: { app: ErrorApp }) {
  const client = useQueryClient();
  const canEdit = useCanEdit();
  const [domains, setDomains] = useState(app.allowedDomains.join("\n"));
  const [filters, setFilters] = useState(app.inboundFilters);
  const [spike, setSpike] = useState(app.spikeProtection);
  const [checkIns, setCheckIns] = useState(app.acceptCheckIns);
  const save = useMutation({
    mutationFn: () =>
      api<ErrorApp>(`/api/error-apps/${app.id}/protection`, {
        method: "PUT",
        body: JSON.stringify({ allowedDomains: domains.split("\n"), inboundFilters: filters, spikeProtection: spike, acceptCheckIns: checkIns }),
      }),
    onSuccess: (data) => client.setQueryData(["app", app.id], data),
  });
  const fields = save.error instanceof ApiError ? (save.error.fields ?? {}) : {};
  const toggle = (id: string, on: boolean) => setFilters((current) => (on ? [...current, id] : current.filter((value) => value !== id)));
  return (
    <LayerCard title="Ingest protection" info="Keeps noise and floods from filling issues and spending the daily cap.">
      <form
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();
          save.mutate();
        }}
      >
        <Field
          label="Allowed domains"
          hint="One per line. A domain also allows its subdomains. Empty allows every origin. Requests without an Origin, such as from server SDKs, always pass."
          error={fields.allowed_domains}
        >
          <Textarea rows={3} placeholder="example.com" value={domains} readOnly={!canEdit} onChange={(event) => setDomains(event.target.value)} />
        </Field>
        <div className="flex flex-col gap-3">
          <span className="text-[0.8125rem] font-medium text-[var(--ui-fg)]">Inbound filters</span>
          {app.filterOptions.map((option) => (
            <div key={option.id} className="flex items-center justify-between gap-4">
              <div>
                <p className="text-[0.8125rem] text-[var(--ui-fg)]">{option.label}</p>
                <p className="text-[0.8125rem] text-[var(--ui-fg-faint)]">{option.description}</p>
              </div>
              <Switch aria-label={option.label} checked={filters.includes(option.id)} disabled={!canEdit} onCheckedChange={(on) => toggle(option.id, on)} />
            </div>
          ))}
          {fields.inbound_filters ? <p className="field-error">{fields.inbound_filters}</p> : null}
        </div>
        <div className="flex items-center justify-between gap-4">
          <div>
            <p className="text-[0.8125rem] text-[var(--ui-fg)]">Spike protection</p>
            <p className="text-[0.8125rem] text-[var(--ui-fg-faint)]">
              {app.usedThisHour.toLocaleString()} of {app.spikeLimit.toLocaleString()} this hour. The hourly limit is the larger of 1/24 of the daily cap
              and three times the average plus three standard deviations of the past week's hours.
            </p>
          </div>
          <Switch aria-label="Spike protection" checked={spike} disabled={!canEdit} onCheckedChange={setSpike} />
        </div>
        <div className="flex items-center justify-between gap-4">
          <div>
            <p className="text-[0.8125rem] text-[var(--ui-fg)]">Accept cron check-ins</p>
            <p className="text-[0.8125rem] text-[var(--ui-fg-faint)]">
              Sentry SDK cron check-ins create and update heartbeat monitors in this project. The DSN key is public in browser code, so turn this on only
              for apps that run jobs.
            </p>
          </div>
          <Switch aria-label="Accept cron check-ins" checked={checkIns} disabled={!canEdit} onCheckedChange={setCheckIns} />
        </div>
        {canEdit ? (
          <div>
            <Button variant="highlighted" type="submit" disabled={save.isPending}>{save.isPending ? <><Spinner />Saving…</> : "Save protection"}</Button>
          </div>
        ) : null}
        {save.error && !fields.allowed_domains && !fields.inbound_filters ? <ErrorText error={save.error} /> : null}
      </form>
    </LayerCard>
  );
}

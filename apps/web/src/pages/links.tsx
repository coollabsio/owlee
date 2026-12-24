import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { BarList, DailyBars, Stat } from "@/components/charts";
import { type Column, DataTable } from "@/components/data-table";
import { Button, ConfirmDialog, Dialog, ErrorText, Field, Input, LayerCard, PageHeader, Select, Skeleton, Spinner, StatusBadge } from "@/components/ui";
import { ProjectField, ProjectTag } from "@/components/project";
import { CodeBlock, ZoneDownload } from "@/components/setup-guide";
import { ApiError, api, type LinkHost, type InsightLink, type InsightRow, type LinkOverview, type Meta } from "@/lib/api";
import { pointRecord } from "@/lib/dns";
import { useCanEdit } from "@/lib/me";
import { useListScope, useProjectChoice } from "@/lib/workspace";

function PointHost({ host }: { host: LinkHost }) {
  const origin = useQuery({ queryKey: ["meta"], queryFn: () => api<Meta>("/api/meta") }).data?.public_origin;
  const point = origin ? pointRecord(host.hostname, origin) : undefined;
  return (
    <div className="space-y-4">
      <p className="text-[0.8125rem] text-[var(--ui-fg-dim)]">Add this record at your DNS host. It sends visitors of {host.hostname} to Owlee.</p>
      {point ? <CodeBlock file={`${point.type} ${point.name}`} code={point.value} /> : <Spinner />}
      {point ? <ZoneDownload hostname={host.hostname} records={[point]} /> : null}
      {host.verified ? null : (
        <p className="text-[0.8125rem] text-[var(--ui-fg-dim)]">
          {host.redirect_open ? "" : "Links on this hostname do not redirect until it verifies. "}
          Verify {host.hostname} or a parent domain on the <Link className="row-link" to={verifyLink(host.hostname)}>Domains page</Link>.
        </p>
      )}
    </div>
  );
}

const verifyLink = (host: string) => `/domains?add=${encodeURIComponent(host)}`;

function hostStatus(host: LinkHost) {
  if (!host.enabled) return { label: "Off", tone: "neutral" } as const;
  if (!host.verified) return { label: "Unverified", tone: "warning" } as const;
  return { label: "Enabled", tone: "success" } as const;
}

export function LinksPage() {
  const client = useQueryClient();
  const canEdit = useCanEdit();
  const hosts = useQuery({ queryKey: ["link-hosts"], queryFn: () => api<LinkHost[]>("/api/link-hosts") });
  const scope = useListScope();
  const links = useQuery({ queryKey: scope.key("links"), queryFn: () => api<InsightLink[]>(scope.path("/api/links")) });
  const [projectId, setProjectId] = useProjectChoice();
  const [openHost, setOpenHost] = useState(false);
  const [openLink, setOpenLink] = useState(false);
  const [hostname, setHostname] = useState("");
  const [pointId, setPointId] = useState("");
  const [deleteId, setDeleteId] = useState("");
  const [slug, setSlug] = useState("");
  const [destination, setDestination] = useState("https://");
  const [hostId, setHostId] = useState("");
  const createHost = useMutation({
    mutationFn: () => api<LinkHost>("/api/link-hosts", { method: "POST", body: JSON.stringify({ hostname, enabled: true }) }),
    onSuccess: async (host) => {
      setOpenHost(false);
      setHostname("");
      await Promise.all([client.invalidateQueries({ queryKey: ["link-hosts"] }), client.invalidateQueries({ queryKey: ["domains"] })]);
      setPointId(host.id);
    },
  });
  const hostError = createHost.error instanceof ApiError ? createHost.error.fields?.hostname : undefined;
  const deleteHost = useMutation({
    mutationFn: (id: string) => api(`/api/link-hosts/${id}`, { method: "DELETE" }),
    onSuccess: async () => {
      setDeleteId("");
      await Promise.all(["link-hosts", "links", "domains"].map((key) => client.invalidateQueries({ queryKey: [key] })));
    },
  });
  const createLink = useMutation({
    mutationFn: () =>
      api<InsightLink>("/api/links", {
        method: "POST",
        body: JSON.stringify({ host_id: hostId || verifiedHosts[0]?.id, slug, destination, redirect_type: "temporary", enabled: true, project_id: projectId }),
      }),
    onSuccess: async () => {
      setOpenLink(false);
      setSlug("");
      await client.invalidateQueries({ queryKey: ["links"] });
    },
  });
  const hostRows = hosts.data ?? [];
  const verifiedHosts = hostRows.filter((host) => host.verified);
  const linkRows = links.data ?? [];
  const pointing = hostRows.find((host) => host.id === pointId);
  const deleting = hostRows.find((host) => host.id === deleteId);
  const hostColumns: Column<LinkHost>[] = [
    { key: "hostname", header: "Hostname", sort: (host) => host.hostname, cellClassName: "font-medium text-[var(--ui-fg)]", cell: (host) => host.hostname },
    {
      key: "status",
      header: "Status",
      className: "text-right!",
      sort: (host) => hostStatus(host).label,
      cell: (host) => (
        <span className="inline-flex items-center gap-2">
          {host.verified || !canEdit ? null : <Link className="button is-sm" to={verifyLink(host.hostname)}>Verify</Link>}
          <Button size="sm" onClick={() => setPointId(host.id)}>DNS</Button>
          <StatusBadge tone={hostStatus(host).tone}>{hostStatus(host).label}</StatusBadge>
          {canEdit ? <Button size="sm" variant="danger" onClick={() => { deleteHost.reset(); setDeleteId(host.id); }}>Delete</Button> : null}
        </span>
      ),
    },
  ];
  return (
    <div className="flex flex-col gap-6">
      <PageHeader
        title="Links"
        info="Short links on your own hostnames, plus /go/{slug} on this Owlee server. Clicks are counted the same way as page views: no cookies."
      />
      {hostRows.length === 0 ? null : <LayerCard
        title="Short links"
        info="Open a link to see its clicks and referrers."
        actions={canEdit ? <Button variant="primary" onClick={() => setOpenLink(true)} disabled={verifiedHosts.length === 0} title={verifiedHosts.length === 0 ? "Verify a link host's domain before you add a link." : undefined}>New link</Button> : null}
        flush
      >
        {!links.isLoading && linkRows.length === 0 ? (
          <CardEmpty title="No short links" body="Create a link. Visitors who open /go/your-slug are redirected, and the click is stored." />
        ) : (
          <DataTable columns={linkColumns} rows={linkRows} rowKey={(link) => link.id} rowLink={(link) => `/links/${link.id}`} loading={links.isLoading} />
        )}
      </LayerCard>}
      <LayerCard
        title="Link hosts"
        info="A hostname redirects once a verified domain covers it and its DNS points at Owlee. /go/{slug} on this server works without it."
        actions={canEdit ? <Button onClick={() => setOpenHost(true)}>New link host</Button> : null}
        flush
      >
        {!hosts.isLoading && hostRows.length === 0 ? <CardEmpty title="No link hosts" body="Add a link host before you create a link." /> : (
          <DataTable columns={hostColumns} rows={hostRows} rowKey={(host) => host.id} loading={hosts.isLoading} />
        )}
      </LayerCard>
      <Dialog open={canEdit && openHost} title="New link host" onClose={() => setOpenHost(false)}>
        <form className="space-y-4" onSubmit={(event: FormEvent) => { event.preventDefault(); createHost.mutate(); }}>
          <Field label="Hostname" error={hostError}><Input required value={hostname} onChange={(event) => setHostname(event.target.value)} placeholder="go.example.com" /></Field>
          {hostError ? null : <ErrorText error={createHost.error} />}
          <Button variant="primary" type="submit" disabled={createHost.isPending}>{createHost.isPending ? <><Spinner />Saving…</> : "Save link host"}</Button>
        </form>
      </Dialog>
      <Dialog open={pointing !== undefined} title={`Point ${pointing?.hostname ?? "link host"} at Owlee`} onClose={() => setPointId("")}>
        {pointing ? <PointHost host={pointing} /> : null}
      </Dialog>
      <ConfirmDialog
        open={canEdit && deleting !== undefined}
        title={`Delete ${deleting?.hostname ?? "link host"}?`}
        description="The link host and every short link on it are deleted, with their click history. This cannot be undone."
        pending={deleteHost.isPending}
        error={deleteHost.error}
        onConfirm={() => deleting && deleteHost.mutate(deleting.id)}
        onClose={() => setDeleteId("")}
      />
      <Dialog open={canEdit && openLink} title="New link" onClose={() => setOpenLink(false)}>
        <form className="space-y-4" onSubmit={(event: FormEvent) => { event.preventDefault(); createLink.mutate(); }}>
          <Field label="Link host">
            <Select
              aria-label="Link host"
              className="w-full"
              value={hostId || verifiedHosts[0]?.id || ""}
              options={verifiedHosts.map((host) => ({ value: host.id, label: host.hostname }))}
              onChange={(value) => setHostId(value)}
            />
          </Field>
          <ProjectField value={projectId} onChange={setProjectId} />
          <Field label="Slug"><Input required value={slug} onChange={(event) => setSlug(event.target.value)} placeholder="coolify" /></Field>
          <Field label="Destination"><Input required value={destination} onChange={(event) => setDestination(event.target.value)} /></Field>
          <ErrorText error={createLink.error} />
          <Button variant="primary" type="submit" disabled={createLink.isPending}>{createLink.isPending ? <><Spinner />Creating…</> : "Create link"}</Button>
        </form>
      </Dialog>
    </div>
  );
}

export function LinkDetailPage() {
  const { linkId } = useParams();
  const [to] = useState(() => Math.floor(Date.now() / 1000));
  const query = `from=${to - 30 * 86_400}&to=${to}`;
  const link = useQuery({
    queryKey: ["link", linkId],
    queryFn: () => api<InsightLink>(`/api/links/${linkId}`),
    enabled: Boolean(linkId),
  });
  const overview = useQuery({
    queryKey: ["link-overview", linkId, query],
    queryFn: () => api<LinkOverview>(`/api/links/${linkId}/overview?${query}`),
    enabled: Boolean(linkId),
  });
  const referrers = useQuery({
    queryKey: ["link-referrers", linkId, query],
    queryFn: () => api<{ rows: InsightRow[] }>(`/api/links/${linkId}/breakdown/referrer?${query}`),
    enabled: Boolean(linkId),
  });
  const item = link.data;
  if (link.isLoading) {
    return (
      <div className="flex flex-col gap-6" aria-busy="true">
        <div className="space-y-2">
          <Skeleton className="h-6 w-40" />
          <Skeleton className="h-3 w-80" />
        </div>
        <LayerCard><Skeleton className="h-16 w-full" /></LayerCard>
        <LayerCard><Skeleton className="h-40 w-full" /></LayerCard>
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-6">
      <PageHeader keepTitle title={item ? `/${item.slug}` : "Link"} description={item ? `${item.destination} · ${window.location.origin}/go/${item.slug}` : undefined} />
      <ErrorText error={link.error ?? overview.error} />
      <LayerCard title="Summary" description="Last 30 days.">
        <div className="grid gap-6 sm:grid-cols-2">
          <Stat label="Clicks" value={overview.data?.clicks ?? item?.total_clicks} />
          <Stat label="Visitors" value={overview.data?.visitors} />
        </div>
      </LayerCard>
      <LayerCard title="Clicks" description="Clicks per day over the last 30 days.">
        <DailyBars series={overview.data?.series ?? []} field="clicks" />
      </LayerCard>
      <LayerCard title="Referrers" flush>
        <BarList rows={referrers.data?.rows ?? []} empty="No referrers in the last 30 days." />
      </LayerCard>
      {item ? <LinkDangerCard link={item} /> : null}
    </div>
  );
}

function LinkDangerCard({ link }: { link: InsightLink }) {
  const client = useQueryClient();
  const navigate = useNavigate();
  const canEdit = useCanEdit();
  const [confirming, setConfirming] = useState(false);
  const remove = useMutation({
    mutationFn: () => api(`/api/links/${link.id}`, { method: "DELETE" }),
    onSuccess: async () => {
      navigate("/links");
      await client.invalidateQueries({ queryKey: ["links"] });
    },
  });
  if (!canEdit) return null;
  return (
    <LayerCard title="Danger zone" info="This cannot be undone.">
      <div className="flex flex-wrap gap-3">
        <Button variant="danger" onClick={() => { remove.reset(); setConfirming(true); }}>Delete link</Button>
      </div>
      <ConfirmDialog
        open={confirming}
        title="Delete link?"
        description={`/${link.slug} and its click history are deleted. Visitors who open it get a 404. This cannot be undone.`}
        confirmLabel="Delete link"
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => remove.mutate()}
        onClose={() => setConfirming(false)}
      />
    </LayerCard>
  );
}

const linkColumns: Column<InsightLink>[] = [
  {
    key: "slug",
    header: "Slug",
    sort: (link) => link.slug,
    cell: (link) => (
      <>
        <Link className="row-link" to={`/links/${link.id}`}>/{link.slug}</Link>
        <ProjectTag id={link.project_id} />
        <div className="font-mono text-[0.6875rem] text-[var(--ui-fg-faint)]">/go/{link.slug}</div>
      </>
    ),
  },
  { key: "destination", header: "Destination", className: "hidden md:table-cell", sort: (link) => link.destination, cell: (link) => <div className="max-w-[24rem] truncate">{link.destination}</div> },
  { key: "host", header: "Host", className: "hidden sm:table-cell", sort: (link) => link.hostname, cell: (link) => link.hostname },
  { key: "clicks", header: "Clicks", className: "text-right!", cellClassName: "font-mono text-[0.75rem]", sort: (link) => link.total_clicks, cell: (link) => link.total_clicks },
];

function CardEmpty({ title, body }: { title: string; body: string }) {
  return (
    <div className="px-4 py-10 text-center">
      <p className="text-[0.875rem] font-medium text-[var(--ui-fg)]">{title}</p>
      <p className="mx-auto mt-1 max-w-[28rem] text-[0.8125rem] text-[var(--ui-fg-faint)]">{body}</p>
    </div>
  );
}

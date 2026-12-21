<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { ApiError, api } from "@/lib/api";
  import type { LinkHost, InsightLink } from "@/lib/api";
  import { useCanEdit, useListScope, defaultProject } from "@/svelte/lib/workspace.svelte";
  import { verifyLink, hostStatus } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import ProjectField from "@/svelte/components/project/ProjectField.svelte";
  import ProjectTag from "@/svelte/components/project/ProjectTag.svelte";
  import PointHost from "./PointHost.svelte";
  import CardEmpty from "./CardEmpty.svelte";

  const linkColumns: Column<InsightLink>[] = $derived([
    {
      key: "slug",
      header: "Slug",
      sort: (link) => link.slug,
      cell: slugCell,
    },
    {
      key: "destination",
      header: "Destination",
      className: "hidden md:table-cell",
      sort: (link) => link.destination,
      cell: destinationCell,
    },
    { key: "host", header: "Host", className: "hidden sm:table-cell", sort: (link) => link.hostname, cell: hostCell },
    {
      key: "clicks",
      header: "Clicks",
      className: "text-right!",
      cellClassName: "font-mono text-[0.75rem]",
      sort: (link) => link.total_clicks,
      cell: clicksCell,
    },
  ]);
  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  const hosts = createQuery(() => ({ queryKey: ["link-hosts"], queryFn: () => api<LinkHost[]>("/api/link-hosts") }));
  const scope = $derived(useListScope());
  const links = createQuery(() => ({
    queryKey: scope.key("links"),
    queryFn: () => api<InsightLink[]>(scope.path("/api/links")),
  }));
  let pickedProject = $state<string | null>(null);
  const projectId = $derived(pickedProject ?? defaultProject());
  let openHost = $state(false);

  let openLink = $state(false);

  let hostname = $state("");

  let pointId = $state("");

  let deleteId = $state("");

  let slug = $state("");

  let destination = $state("https://");

  let hostId = $state("");

  const createHost = createMutation(() => ({
    mutationFn: () =>
      api<LinkHost>("/api/link-hosts", { method: "POST", body: JSON.stringify({ hostname, enabled: true }) }),
    onSuccess: async (host) => {
      openHost = false;
      hostname = "";
      await Promise.all([
        client.invalidateQueries({ queryKey: ["link-hosts"] }),
        client.invalidateQueries({ queryKey: ["domains"] }),
      ]);
      pointId = host.id;
    },
  }));
  const hostError = $derived(createHost.error instanceof ApiError ? createHost.error.fields?.hostname : undefined);
  const deleteHost = createMutation(() => ({
    mutationFn: (id: string) => api(`/api/link-hosts/${id}`, { method: "DELETE" }),
    onSuccess: async () => {
      deleteId = "";
      await Promise.all(["link-hosts", "links", "domains"].map((key) => client.invalidateQueries({ queryKey: [key] })));
    },
  }));
  const createLink = createMutation(() => ({
    mutationFn: () =>
      api<InsightLink>("/api/links", {
        method: "POST",
        body: JSON.stringify({
          host_id: hostId || verifiedHosts[0]?.id,
          slug,
          destination,
          redirect_type: "temporary",
          enabled: true,
          project_id: projectId,
        }),
      }),
    onSuccess: async () => {
      openLink = false;
      slug = "";
      await client.invalidateQueries({ queryKey: ["links"] });
    },
  }));
  const hostRows = $derived(hosts.data ?? []);
  const verifiedHosts = $derived(hostRows.filter((host) => host.verified));
  const linkRows = $derived(links.data ?? []);
  const pointing = $derived(hostRows.find((host) => host.id === pointId));
  const deleting = $derived(hostRows.find((host) => host.id === deleteId));
  const hostColumns: Column<LinkHost>[] = $derived([
    {
      key: "hostname",
      header: "Hostname",
      sort: (host) => host.hostname,
      cellClassName: "font-medium text-[var(--ui-fg)]",
      cell: hostnameCell,
    },
    {
      key: "status",
      header: "Status",
      className: "text-right!",
      sort: (host) => hostStatus(host).label,
      cell: statusCell,
    },
  ]);
</script>

{#snippet slugCell(link: InsightLink)}<a data-route class="row-link" href={`/links/${link.id}`}>
    /{link.slug}
  </a><ProjectTag id={link.project_id} />
  <div class="font-mono text-[0.6875rem] text-[var(--ui-fg-faint)]">/go/{link.slug}</div>
{/snippet}
{#snippet destinationCell(link: InsightLink)}
  <div class="max-w-[24rem] truncate">{link.destination}</div>
{/snippet}
{#snippet hostCell(link: InsightLink)}{link.hostname}{/snippet}
{#snippet clicksCell(link: InsightLink)}{link.total_clicks}{/snippet}
{#snippet hostnameCell(host: LinkHost)}{host.hostname}{/snippet}
{#snippet statusCell(host: LinkHost)}<span class="inline-flex items-center gap-2">
    {#if host.verified || !canEdit}{:else}<a data-route class="button is-sm" href={verifyLink(host.hostname)}>
        Verify
      </a>{/if}
    <Button size="sm" onclick={() => (pointId = host.id)}>DNS</Button><StatusBadge tone={hostStatus(host).tone}>
      {hostStatus(host).label}
    </StatusBadge>
    {#if canEdit}
      <Button
        size="sm"
        variant="danger"
        onclick={() => {
          deleteHost.reset();
          deleteId = host.id;
        }}
      >
        Delete
      </Button>
    {/if}
  </span>{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader
    title="Links"
    info="Short links on your own hostnames, plus /go/&#123;slug&#125; on this Owlee server. Clicks are counted the same way as page views: no cookies."
  />
  {#if hostRows.length > 0}{#snippet hostActions()}
      <Button
        variant="primary"
        onclick={() => (openLink = true)}
        disabled={verifiedHosts.length === 0}
        title={verifiedHosts.length === 0 ? "Verify a link host's domain before you add a link." : undefined}
      >
        New link
      </Button>
    {/snippet}
    <LayerCard
      title="Short links"
      info="Open a link to see its clicks and referrers."
      actions={canEdit ? hostActions : undefined}
      flush
    >
      {#if !links.isLoading && linkRows.length === 0}
        <CardEmpty
          title="No short links"
          body="Create a link. Visitors who open /go/your-slug are redirected, and the click is stored."
        />
      {:else}
        <DataTable
          columns={linkColumns}
          rows={linkRows}
          rowKey={(link) => link.id}
          rowLink={(link) => `/links/${link.id}`}
          loading={links.isLoading}
        />
      {/if}
    </LayerCard>
  {/if}
  {#snippet linkActions()}
    <Button onclick={() => (openHost = true)}>New link host</Button>
  {/snippet}
  <LayerCard
    title="Link hosts"
    info="A hostname redirects once a verified domain covers it and its DNS points at Owlee. /go/&#123;slug&#125; on this server works without it."
    actions={canEdit ? linkActions : undefined}
    flush
  >
    {#if !hosts.isLoading && hostRows.length === 0}
      <CardEmpty title="No link hosts" body="Add a link host before you create a link." />
    {:else}
      <DataTable columns={hostColumns} rows={hostRows} rowKey={(host) => host.id} loading={hosts.isLoading} />
    {/if}
  </LayerCard><Dialog open={canEdit && openHost} title="New link host" onClose={() => (openHost = false)}>
    <form
      class="space-y-4"
      onsubmit={(event: Event) => {
        event.preventDefault();
        createHost.mutate();
      }}
    >
      <Field label="Hostname" error={hostError}>
        <Input
          required
          value={hostname}
          oninput={(event) => (hostname = event.currentTarget.value)}
          placeholder="go.example.com"
        />
      </Field>
      {#if !hostError}
        <ErrorText error={createHost.error} />
      {/if}
      <Button variant="primary" type="submit" disabled={createHost.isPending}>
        {#if createHost.isPending}
          <Spinner />Saving…{:else}{"Save link host"}{/if}
      </Button>
    </form>
  </Dialog><Dialog
    open={pointing !== undefined}
    title={`Point ${pointing?.hostname ?? "link host"} at Owlee`}
    onClose={() => (pointId = "")}
  >
    {#if pointing}
      <PointHost host={pointing} />
    {/if}
  </Dialog><ConfirmDialog
    open={canEdit && deleting !== undefined}
    title={`Delete ${deleting?.hostname ?? "link host"}?`}
    description="The link host and every short link on it are deleted, with their click history. This cannot be undone."
    pending={deleteHost.isPending}
    error={deleteHost.error}
    onConfirm={() => deleting && deleteHost.mutate(deleting.id)}
    onClose={() => (deleteId = "")}
  /><Dialog open={canEdit && openLink} title="New link" onClose={() => (openLink = false)}>
    <form
      class="space-y-4"
      onsubmit={(event: Event) => {
        event.preventDefault();
        createLink.mutate();
      }}
    >
      <Field label="Link host">
        <Select
          aria-label="Link host"
          className="w-full"
          value={hostId || verifiedHosts[0]?.id || ""}
          options={verifiedHosts.map((host) => ({ value: host.id, label: host.hostname }))}
          onChange={(value) => (hostId = value)}
        />
      </Field><ProjectField
        value={projectId}
        onChange={(id) => {
          pickedProject = id;
        }}
      /><Field label="Slug">
        <Input required value={slug} oninput={(event) => (slug = event.currentTarget.value)} placeholder="coolify" />
      </Field><Field label="Destination">
        <Input required value={destination} oninput={(event) => (destination = event.currentTarget.value)} />
      </Field><ErrorText error={createLink.error} /><Button
        variant="primary"
        type="submit"
        disabled={createLink.isPending}
      >
        {#if createLink.isPending}
          <Spinner />Creating…{:else}{"Create link"}{/if}
      </Button>
    </form>
  </Dialog>
</div>

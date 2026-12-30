import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router";
import { type Column, DataTable } from "@/components/data-table";
import { Button, CardText, ConfirmDialog, Dialog, ErrorText, Field, Input, LayerCard, PageHeader, Spinner, StatusBadge } from "@/components/ui";
import { CodeBlock, ZoneDownload } from "@/components/setup-guide";
import { api, type Domain } from "@/lib/api";
import { useCanEdit } from "@/app/me";

/** A domain's verified flag decides the status of every site and link host under it. */
const affected = [["domains"], ["sites"], ["link-hosts"]];

function useRefresh() {
  const client = useQueryClient();
  return () => Promise.all(affected.map((queryKey) => client.invalidateQueries({ queryKey })));
}

function VerifyDomain({ domain, onDone }: { domain: Domain; onDone: () => void }) {
  const refresh = useRefresh();
  const verify = useMutation({
    mutationFn: () => api<Domain>(`/api/domains/${domain.id}/verify`, { method: "POST" }),
    onSuccess: async () => {
      await refresh();
      onDone();
    },
  });
  return (
    <div className="space-y-4">
      <p className="text-[0.8125rem] text-[var(--ui-fg-dim)]">
        Add this TXT record at your DNS host, then verify. It proves that you own {domain.domain} and its subdomains.
      </p>
      <CodeBlock file="TXT name" code={domain.verify_name} />
      <CodeBlock file="TXT value" code={domain.verify_value} />
      <ZoneDownload hostname={domain.domain} records={[{ name: domain.verify_name, type: "TXT", value: domain.verify_value }]} />
      <ErrorText error={verify.error} />
      <Button variant="primary" type="button" disabled={verify.isPending} onClick={() => verify.mutate()}>
        {verify.isPending ? <><Spinner />Verifying…</> : "Verify"}
      </Button>
    </div>
  );
}

function Covers({ domain }: { domain: Domain }) {
  if (domain.sites.length === 0 && domain.link_hosts.length === 0 && domain.status_pages.length === 0) return <span className="text-[var(--ui-fg-faint)]">Nothing yet</span>;
  return (
    <div className="flex flex-col gap-0.5">
      {domain.sites.map((site) => (
        <span key={site.id}>
          <Link className="row-link" to={`/analytics/${site.id}`}>{site.name}</Link>
          <span className="text-[var(--ui-fg-faint)]"> · site · {site.domain}</span>
        </span>
      ))}
      {domain.link_hosts.map((host) => (
        <span key={host.id}>
          <Link className="row-link" to="/links">{host.hostname}</Link>
          <span className="text-[var(--ui-fg-faint)]"> · link host</span>
        </span>
      ))}
      {domain.status_pages.map((page) => (
        <span key={page.id}>
          <Link className="row-link" to={`/pages/${page.id}`}>{page.title}</Link>
          <span className="text-[var(--ui-fg-faint)]"> · status page · {page.hostname}</span>
        </span>
      ))}
    </div>
  );
}

export function DomainsPage() {
  const canEdit = useCanEdit();
  const refresh = useRefresh();
  const domains = useQuery({ queryKey: ["domains"], queryFn: () => api<Domain[]>("/api/domains") });
  const [params, setParams] = useSearchParams();
  const [name, setName] = useState("");
  const [open, setOpen] = useState(false);
  const [verifyId, setVerifyId] = useState("");
  const [deleteId, setDeleteId] = useState("");
  const wanted = params.get("add");
  // `?add=<host>` opens the domain that covers the host, or a new one for it.
  useEffect(() => {
    // A cached list can miss a new domain, so wait for the fresh one.
    if (!wanted || !domains.data || domains.isFetching) return;
    const match = domains.data.find((domain) => wanted === domain.domain || wanted.endsWith(`.${domain.domain}`));
    if (match) setVerifyId(match.id);
    else {
      setName(wanted);
      setOpen(true);
    }
    setParams({}, { replace: true });
  }, [wanted, domains.data, domains.isFetching, setParams]);
  const closeNew = () => setOpen(false);
  const create = useMutation({
    mutationFn: () => api<Domain>("/api/domains", { method: "POST", body: JSON.stringify({ domain: name }) }),
    onSuccess: async (domain) => {
      closeNew();
      setName("");
      await refresh();
      if (!domain.verified) setVerifyId(domain.id);
    },
  });
  const remove = useMutation({
    mutationFn: (id: string) => api(`/api/domains/${id}`, { method: "DELETE" }),
    onSuccess: async () => {
      setDeleteId("");
      await refresh();
    },
  });
  const rows = domains.data ?? [];
  const verifying = rows.find((domain) => domain.id === verifyId);
  const deleting = rows.find((domain) => domain.id === deleteId);
  const columns: Column<Domain>[] = [
    { key: "domain", header: "Domain", sort: (domain) => domain.domain, cellClassName: "font-medium text-[var(--ui-fg)]", cell: (domain) => domain.domain },
    { key: "covers", header: "Covers", className: "hidden sm:table-cell", sort: (domain) => domain.sites.length + domain.link_hosts.length + domain.status_pages.length, cell: (domain) => <Covers domain={domain} /> },
    {
      key: "status",
      header: "Status",
      className: "text-right!",
      sort: (domain) => (domain.verified ? "Verified" : "Unverified"),
      cell: (domain) => (
        <span className="inline-flex items-center gap-2">
          {domain.verified || !canEdit ? null : <Button size="sm" onClick={() => setVerifyId(domain.id)}>Verify</Button>}
          <StatusBadge tone={domain.verified ? "success" : "warning"}>{domain.verified ? "Verified" : "Unverified"}</StatusBadge>
          {canEdit ? <Button size="sm" variant="danger" onClick={() => { remove.reset(); setDeleteId(domain.id); }}>Delete</Button> : null}
        </span>
      ),
    },
  ];
  return (
    <div className="flex flex-col gap-6">
      <PageHeader
        title="Domains"
        info="Prove that you own a domain with one DNS TXT record. A verified domain also covers its subdomains, so sites, link hosts, and status page hostnames on them are verified too."
      />
      <LayerCard
        title="Domains"
        info="Owlee re-checks verified domains about once an hour."
        actions={canEdit ? <Button variant="primary" onClick={() => setOpen(true)}>New domain</Button> : null}
        flush
      >
        {!domains.isLoading && rows.length === 0 ? (
          <CardText title="No domains" body="Add a domain to verify your sites and link hosts." />
        ) : (
          <DataTable columns={columns} rows={rows} rowKey={(domain) => domain.id} loading={domains.isLoading} />
        )}
      </LayerCard>
      <ErrorText error={domains.error} />
      <Dialog open={canEdit && open} title="New domain" onClose={closeNew}>
        <form className="space-y-4" onSubmit={(event: FormEvent) => { event.preventDefault(); create.mutate(); }}>
          <Field label="Domain">
            <Input required value={name} onChange={(event) => setName(event.target.value)} placeholder="example.com" />
          </Field>
          <p className="text-[0.8125rem] text-[var(--ui-fg-dim)]">Use a parent domain, such as example.com, to cover go.example.com and www.example.com with one record.</p>
          <ErrorText error={create.error} />
          <Button variant="primary" type="submit" disabled={create.isPending}>{create.isPending ? <><Spinner />Saving…</> : "Save domain"}</Button>
        </form>
      </Dialog>
      <Dialog open={canEdit && verifying !== undefined} title={`Verify ${verifying?.domain ?? "domain"}`} onClose={() => setVerifyId("")}>
        {verifying ? <VerifyDomain domain={verifying} onDone={() => setVerifyId("")} /> : null}
      </Dialog>
      <ConfirmDialog
        open={canEdit && deleting !== undefined}
        title={`Delete ${deleting?.domain ?? "domain"}?`}
        description="Deleting removes the ownership proof. Sites, link hosts, and status page hostnames under it become unverified."
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => deleting && remove.mutate(deleting.id)}
        onClose={() => setDeleteId("")}
      />
    </div>
  );
}

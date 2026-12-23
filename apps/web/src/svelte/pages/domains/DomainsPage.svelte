<script lang="ts">
  import { createMutation, createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { Domain } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { route, setParams } from "@/svelte/lib/router.svelte";
  import { useRefresh } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import VerifyDomain from "./VerifyDomain.svelte";
  import Covers from "./Covers.svelte";

  const canEdit = $derived(useCanEdit());
  const refresh = useRefresh();
  const domains = createQuery(() => ({ queryKey: ["domains"], queryFn: () => api<Domain[]>("/api/domains") }));
  const params = $derived(new URLSearchParams(route.search));
  let name = $state("");

  let open = $state(false);

  let verifyId = $state("");

  let deleteId = $state("");

  const wanted = $derived(params.get("add"));
  $effect(() => {
    // A cached list can miss a new domain, so wait for the fresh one.
    if (!wanted || !domains.data || domains.isFetching) return;
    const match = domains.data.find((domain) => wanted === domain.domain || wanted.endsWith(`.${domain.domain}`));
    if (match) verifyId = match.id;
    else {
      name = wanted;
      open = true;
    }
    setParams({}, { replace: true });
  });
  const closeNew = () => (open = false);
  const create = createMutation(() => ({
    mutationFn: () => api<Domain>("/api/domains", { method: "POST", body: JSON.stringify({ domain: name }) }),
    onSuccess: async (domain) => {
      closeNew();
      name = "";
      await refresh();
      if (!domain.verified) verifyId = domain.id;
    },
  }));
  const remove = createMutation(() => ({
    mutationFn: (id: string) => api(`/api/domains/${id}`, { method: "DELETE" }),
    onSuccess: async () => {
      deleteId = "";
      await refresh();
    },
  }));
  const rows = $derived(domains.data ?? []);
  const verifying = $derived(rows.find((domain) => domain.id === verifyId));
  const deleting = $derived(rows.find((domain) => domain.id === deleteId));
  const columns: Column<Domain>[] = $derived([
    {
      key: "domain",
      header: "Domain",
      sort: (domain) => domain.domain,
      cellClassName: "font-medium text-[var(--ui-fg)]",
      cell: domainCell,
    },
    {
      key: "covers",
      header: "Covers",
      className: "hidden sm:table-cell",
      sort: (domain) => domain.sites.length + domain.link_hosts.length + domain.status_pages.length,
      cell: coversCell,
    },
    {
      key: "status",
      header: "Status",
      className: "text-right!",
      sort: (domain) => (domain.verified ? "Verified" : "Unverified"),
      cell: statusCell,
    },
  ]);
</script>

{#snippet domainCell(domain: Domain)}{domain.domain}{/snippet}
{#snippet coversCell(domain: Domain)}
  <Covers {domain} />
{/snippet}
{#snippet statusCell(domain: Domain)}<span class="inline-flex items-center gap-2">
    {#if domain.verified || !canEdit}{:else}
      <Button size="sm" onclick={() => (verifyId = domain.id)}>Verify</Button>
    {/if}
    <StatusBadge tone={domain.verified ? "success" : "warning"}>
      {domain.verified ? "Verified" : "Unverified"}
    </StatusBadge>
    {#if canEdit}
      <Button
        size="sm"
        variant="danger"
        onclick={() => {
          remove.reset();
          deleteId = domain.id;
        }}
      >
        Delete
      </Button>
    {/if}
  </span>{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader
    title="Domains"
    info="Prove that you own a domain with one DNS TXT record. A verified domain also covers its subdomains, so sites, link hosts, and status page hostnames on them are verified too."
  />
  {#snippet cardActions()}
    <Button variant="primary" onclick={() => (open = true)}>New domain</Button>
  {/snippet}
  <LayerCard
    title="Domains"
    info="Owlee re-checks verified domains about once an hour."
    actions={canEdit ? cardActions : undefined}
    flush
  >
    {#if !domains.isLoading && rows.length === 0}
      <CardText title="No domains" body="Add a domain to verify your sites and link hosts." />
    {:else}
      <DataTable {columns} {rows} rowKey={(domain) => domain.id} loading={domains.isLoading} />
    {/if}
  </LayerCard><ErrorText error={domains.error} /><Dialog open={canEdit && open} title="New domain" onClose={closeNew}>
    <form
      class="space-y-4"
      onsubmit={(event: Event) => {
        event.preventDefault();
        create.mutate();
      }}
    >
      <Field label="Domain">
        <Input
          required
          value={name}
          oninput={(event) => (name = event.currentTarget.value)}
          placeholder="example.com"
        />
      </Field>
      <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
        Use a parent domain, such as example.com, to cover go.example.com and www.example.com with one record.
      </p>
      <ErrorText error={create.error} /><Button variant="primary" type="submit" disabled={create.isPending}>
        {#if create.isPending}
          <Spinner />Saving…{:else}{"Save domain"}{/if}
      </Button>
    </form>
  </Dialog><Dialog
    open={canEdit && verifying !== undefined}
    title={`Verify ${verifying?.domain ?? "domain"}`}
    onClose={() => (verifyId = "")}
  >
    {#if verifying}
      <VerifyDomain domain={verifying} onDone={() => (verifyId = "")} />
    {/if}
  </Dialog><ConfirmDialog
    open={canEdit && deleting !== undefined}
    title={`Delete ${deleting?.domain ?? "domain"}?`}
    description="Deleting removes the ownership proof. Sites, link hosts, and status page hostnames under it become unverified."
    pending={remove.isPending}
    error={remove.error}
    onConfirm={() => deleting && remove.mutate(deleting.id)}
    onClose={() => (deleteId = "")}
  />
</div>

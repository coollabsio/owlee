import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useParams } from "react-router";
import { type Column, DataTable } from "@/components/data-table";
import { Empty, LayerCard } from "@/components/ui";
import { ApiError, api, type InsightRow, type PublicInsight } from "@/lib/api";

const notFound = (error: unknown) => error instanceof ApiError && error.status === 404;

export function SharePage() {
  const { kind, slug } = useParams();
  const known = kind === "links" || kind === "sites";
  const safeKind = kind === "links" ? "links" : "sites";
  const [to] = useState(() => Math.floor(Date.now() / 1000));
  const query = `from=${to - 30 * 86_400}&to=${to}`;
  const overview = useQuery({
    queryKey: ["public", safeKind, slug, query],
    queryFn: () => api<PublicInsight>(`/api/public/${safeKind}/${slug}/overview?${query}`),
    enabled: known && Boolean(slug),
  });
  const dimension = safeKind === "links" ? "referrer" : "path";
  const rows = useQuery({
    queryKey: ["public-rows", safeKind, slug, dimension, query],
    queryFn: () => api<{ rows: InsightRow[] }>(`/api/public/${safeKind}/${slug}/${dimension}?${query}`),
    enabled: Boolean(slug) && overview.isSuccess,
  });
  const data = overview.data;
  const metric = safeKind === "links" ? data?.clicks : data?.pageviews;
  const list = rows.data?.rows ?? [];
  const columns: Column<InsightRow>[] = [
    { key: "label", header: safeKind === "links" ? "Referrer" : "Page", cellClassName: "break-all text-[var(--ui-fg)]", sort: (row) => row.label, cell: (row) => row.label },
    { key: "count", header: safeKind === "links" ? "Clicks" : "Views", className: "text-right", cellClassName: "tabular-nums", sort: (row) => row.count, cell: (row) => row.count.toLocaleString() },
  ];
  if (!known || overview.error) {
    return (
      <div className="grid min-h-svh place-items-center bg-[var(--ui-canvas)] px-4">
        <div className="w-full max-w-md">
          {!known || notFound(overview.error) ? (
            <Empty title="Shared analytics not found" body="Check the address of the page." />
          ) : (
            <Empty title="Shared analytics unavailable" body="The shared analytics could not be loaded. Try again later." />
          )}
        </div>
      </div>
    );
  }
  return (
    <div className="min-h-svh bg-[var(--ui-canvas)] text-[var(--ui-fg)]">
      <div className="mx-auto flex max-w-3xl flex-col gap-6 px-4 py-12 sm:py-16">
        <header>
          <div className="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)]">Owlee</div>
          <h1 className="text-[1.5rem] font-semibold leading-8 tracking-tight">{data?.name ?? "Shared analytics"}</h1>
          {data?.subtitle ? <p className="mt-1 text-[0.8125rem] text-[var(--ui-fg-faint)]">{data.subtitle}</p> : null}
        </header>
        <div className="grid gap-6 sm:grid-cols-2">
          <LayerCard title={safeKind === "links" ? "Clicks" : "Pageviews"} description="Last 30 days">
            <div className="text-[1.5rem] font-semibold tabular-nums">{metric?.toLocaleString() ?? "-"}</div>
          </LayerCard>
          <LayerCard title="Visitors" description="Last 30 days">
            <div className="text-[1.5rem] font-semibold tabular-nums">{data?.visitors?.toLocaleString() ?? "-"}</div>
          </LayerCard>
        </div>
        <LayerCard title={safeKind === "links" ? "Referrers" : "Pages"} flush>
          {list.length === 0 ? (
            <p className="px-4 py-10 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">No data for this period.</p>
          ) : (
            <DataTable columns={columns} rows={list} rowKey={(row) => row.label} />
          )}
        </LayerCard>
        <footer className="pt-4 text-center text-[0.6875rem] text-[var(--ui-fg-faint)]">
          <a href="https://owlee.io" className="hover:text-[var(--ui-fg-dim)]">Powered by Owlee</a>
        </footer>
      </div>
    </div>
  );
}

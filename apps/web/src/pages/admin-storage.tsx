import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { SettingsView } from "@/components/settings-view";
import { Button, ConfirmDialog, ErrorText, Field, Input, LayerCard, Spinner, StatusBadge, Switch } from "@/components/ui";
import { ApiError, api } from "@/lib/api";
import { useAccess } from "@/lib/me";

type Bucket = {
  endpoint: string;
  region: string;
  bucket: string;
  prefix: string;
  access_key_id: string;
  has_secret: boolean;
  path_style: boolean;
};

type StorageSettings = {
  bucket: Bucket | null;
  blobs_in_s3: boolean;
  /** Replay segments and source map files whose blob is in the database. */
  in_database: number;
  in_bucket: number;
  move_error: string | null;
  /** `OWLEE_S3_*` sets the bucket and the switch, so the page only shows them. */
  from_environment: boolean;
};

const storageKey = ["admin-storage"];

/** Where replays and source maps are stored: the database, or an S3 bucket. */
export function AdminStoragePage() {
  const storage = useQuery({
    queryKey: storageKey,
    queryFn: () => api<StorageSettings>("/api/admin/storage"),
    enabled: useAccess().root,
    // Follows the mover while files are left to move.
    refetchInterval: (query) => (moving(query.state.data) ? 5000 : false),
  });
  const data = storage.data;
  return (
    <SettingsView title="Storage" requires="root">
      <ErrorText error={storage.error} />
      <LayerCard
        title="S3 bucket"
        description="Any S3-compatible service works, such as AWS S3, Cloudflare R2, Backblaze B2, or MinIO. Owlee tests the bucket before it saves it."
      >
        <BucketForm
          key={JSON.stringify(data?.bucket ?? null)}
          bucket={data?.bucket ?? null}
          canRemove={!!data && !data.blobs_in_s3 && data.in_bucket === 0}
          locked={!!data?.from_environment}
        />
      </LayerCard>
      {data ? <PlacementCard data={data} /> : null}
    </SettingsView>
  );
}

function moving(data?: StorageSettings) {
  if (!data?.bucket) return false;
  return data.blobs_in_s3 ? data.in_database > 0 : data.in_bucket > 0;
}

function PlacementCard({ data }: { data: StorageSettings }) {
  const client = useQueryClient();
  const toggle = useMutation({
    mutationFn: (on: boolean) => api<StorageSettings>("/api/admin/storage", { method: "PUT", body: JSON.stringify({ blobs_in_s3: on }) }),
    onSuccess: (next) => client.setQueryData(storageKey, next),
  });
  const files = (count: number) => `${count.toLocaleString()} ${count === 1 ? "file" : "files"}`;
  let status: string;
  if (!data.bucket) status = "Replays and source maps are stored in the database. Save a bucket to move them out.";
  else if (data.blobs_in_s3)
    status = data.in_database > 0 ? `${files(data.in_database)} left to move to the bucket.` : "All replays and source maps are in the bucket.";
  else status = data.in_bucket > 0 ? `${files(data.in_bucket)} left to move back to the database.` : "All replays and source maps are in the database.";
  return (
    <LayerCard title="Replays and source maps" description="The largest data Owlee stores. Other data stays in the database.">
      <div className="flex flex-col gap-3">
        <div className="flex items-center justify-between gap-4">
          <div>
            <p className="text-[0.8125rem] text-[var(--ui-fg)]">Store in the bucket</p>
            <p className="text-[0.8125rem] text-[var(--ui-fg-faint)]">
              {data.from_environment ? (
                <>
                  <code>OWLEE_S3_BLOBS</code> sets it. Set it to <code>false</code> and restart Owlee to move every file back.
                </>
              ) : (
                "New files go to the database first and move to the bucket within a minute. Turn it off to move every file back."
              )}
            </p>
          </div>
          <Switch
            aria-label="Store in the bucket"
            checked={data.blobs_in_s3}
            disabled={!data.bucket || data.from_environment || toggle.isPending}
            onCheckedChange={(on) => toggle.mutate(on)}
          />
        </div>
        <p className="flex items-center gap-2 text-[0.8125rem] text-[var(--ui-fg-dim)]">
          {moving(data) && !data.move_error ? <Spinner /> : null}
          {status}
        </p>
        {data.move_error ? (
          <p className="flex flex-wrap items-center gap-2 text-[0.8125rem] text-[var(--ui-error)]">
            <StatusBadge tone="warning">Stopped</StatusBadge>
            {data.move_error}. Owlee tries again every 15 seconds.
          </p>
        ) : null}
        <p className="text-[0.75rem] text-[var(--ui-fg-faint)]">
          <code>owlee backup</code> copies the database only. Back up the bucket too, for example with versioning or replication.
        </p>
        <ErrorText error={toggle.error} />
      </div>
    </LayerCard>
  );
}

function BucketForm({ bucket, canRemove, locked }: { bucket: Bucket | null; canRemove: boolean; locked: boolean }) {
  const client = useQueryClient();
  const [endpoint, setEndpoint] = useState(bucket?.endpoint ?? "");
  const [region, setRegion] = useState(bucket?.region ?? "");
  const [name, setName] = useState(bucket?.bucket ?? "");
  const [prefix, setPrefix] = useState(bucket?.prefix ?? "");
  const [accessKeyId, setAccessKeyId] = useState(bucket?.access_key_id ?? "");
  const [secret, setSecret] = useState("");
  const [pathStyle, setPathStyle] = useState(bucket?.path_style ?? false);
  const [removing, setRemoving] = useState(false);
  const save = useMutation({
    mutationFn: () =>
      api<StorageSettings>("/api/admin/storage/bucket", {
        method: "PUT",
        body: JSON.stringify({
          endpoint,
          region,
          bucket: name,
          prefix,
          access_key_id: accessKeyId,
          secret_access_key: secret,
          path_style: pathStyle,
        }),
      }),
    onSuccess: (next) => client.setQueryData(storageKey, next),
  });
  const remove = useMutation({
    mutationFn: () => api<StorageSettings>("/api/admin/storage/bucket", { method: "DELETE" }),
    onSuccess: (next) => {
      setRemoving(false);
      client.setQueryData(storageKey, next);
    },
  });
  const fields = save.error instanceof ApiError ? (save.error.fields ?? {}) : {};
  function submit(event: FormEvent) {
    event.preventDefault();
    save.mutate();
  }
  return (
    <form className="space-y-3" onSubmit={submit}>
      {locked ? (
        <p className="text-[0.8125rem] text-[var(--ui-fg-dim)]">
          <code>OWLEE_S3_*</code> environment variables set the bucket. Change them and restart Owlee to use another bucket.
        </p>
      ) : null}
      <fieldset disabled={locked} className="min-w-0 space-y-3">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Endpoint" error={fields.endpoint}>
            <Input value={endpoint} onChange={(event) => setEndpoint(event.target.value)} placeholder="https://s3.eu-central-1.amazonaws.com" required />
          </Field>
          <Field label="Region" hint="optional">
            <Input value={region} onChange={(event) => setRegion(event.target.value)} placeholder="us-east-1" />
          </Field>
          <Field label="Bucket" error={fields.bucket}>
            <Input value={name} onChange={(event) => setName(event.target.value)} required />
          </Field>
          <Field label="Prefix" hint="optional">
            <Input value={prefix} onChange={(event) => setPrefix(event.target.value)} placeholder="owlee" />
          </Field>
          <Field label="Access key ID" error={fields.access_key_id}>
            <Input value={accessKeyId} onChange={(event) => setAccessKeyId(event.target.value)} autoComplete="off" required />
          </Field>
          <Field label="Secret access key" hint={bucket?.has_secret && !locked ? "leave blank to keep" : undefined} error={fields.secret_access_key}>
            <Input type="password" value={secret} onChange={(event) => setSecret(event.target.value)} autoComplete="new-password" required={!bucket?.has_secret} />
          </Field>
        </div>
        <div className="flex items-center justify-between gap-4">
          <div>
            <p className="text-[0.8125rem] text-[var(--ui-fg)]">Path-style URLs</p>
            <p className="text-[0.8125rem] text-[var(--ui-fg-faint)]">For MinIO and other services that do not support bucket names in the hostname.</p>
          </div>
          <Switch aria-label="Path-style URLs" checked={pathStyle} onCheckedChange={setPathStyle} disabled={locked} />
        </div>
      </fieldset>
      {save.error && Object.keys(fields).length === 0 ? <ErrorText error={save.error} /> : null}
      {locked ? null : (
        <div className="flex justify-end gap-2 pt-1">
          {bucket ? (
            <Button type="button" disabled={!canRemove || remove.isPending} title={canRemove ? undefined : "Move every file back to the database first."} onClick={() => setRemoving(true)}>
              Remove
            </Button>
          ) : null}
          <Button type="submit" variant="primary" disabled={save.isPending}>
            {save.isPending ? <><Spinner />Testing bucket…</> : "Save bucket"}
          </Button>
        </div>
      )}
      <ConfirmDialog
        open={removing}
        title="Remove the bucket?"
        confirmLabel="Remove"
        description="Owlee forgets the bucket and its keys. No file is in the bucket, so nothing is lost. Objects that are still in the bucket stay there."
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => remove.mutate()}
        onClose={() => {
          setRemoving(false);
          remove.reset();
        }}
      />
    </form>
  );
}

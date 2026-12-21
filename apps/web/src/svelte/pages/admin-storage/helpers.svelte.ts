export type Bucket = {
  endpoint: string;
  region: string;
  bucket: string;
  prefix: string;
  access_key_id: string;
  has_secret: boolean;
  path_style: boolean;
};
export type StorageSettings = {
  bucket: Bucket | null;
  blobs_in_s3: boolean;
  /** Replay segments and source map files whose blob is in the database. */
  in_database: number;
  in_bucket: number;
  move_error: string | null;
  /** `OWLEE_S3_*` sets the bucket and the switch, so the page only shows them. */
  from_environment: boolean;
};
export const storageKey = ["admin-storage"];
export function moving(data?: StorageSettings) {
  if (!data?.bucket) return false;
  return data.blobs_in_s3 ? data.in_database > 0 : data.in_bucket > 0;
}

-- One SQL file for SQLite and Postgres.
CREATE TABLE sourcemap_chunks (
  workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  sha1 TEXT NOT NULL,
  data BYTEA NOT NULL,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (workspace_id, sha1)
);

CREATE TABLE sourcemap_bundles (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  checksum TEXT NOT NULL,
  release TEXT,
  dist TEXT,
  file_count BIGINT NOT NULL,
  skipped_count BIGINT NOT NULL,
  created_at BIGINT NOT NULL,
  UNIQUE (workspace_id, checksum)
);

CREATE TABLE sourcemap_bundle_apps (
  bundle_id TEXT NOT NULL REFERENCES sourcemap_bundles(id) ON DELETE CASCADE,
  app_id TEXT NOT NULL REFERENCES error_apps(id) ON DELETE CASCADE,
  PRIMARY KEY (bundle_id, app_id)
);

CREATE TABLE sourcemap_files (
  app_id TEXT NOT NULL REFERENCES error_apps(id) ON DELETE CASCADE,
  debug_id TEXT NOT NULL,
  bundle_id TEXT NOT NULL REFERENCES sourcemap_bundles(id) ON DELETE CASCADE,
  url TEXT NOT NULL,
  map_gz BYTEA NOT NULL,
  minified_gz BYTEA,
  size BIGINT NOT NULL,
  last_used_at BIGINT NOT NULL,
  PRIMARY KEY (app_id, debug_id)
);

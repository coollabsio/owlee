-- One SQL file for SQLite and Postgres.
-- A bundle is a source map artifact bundle, or one ProGuard mapping whose file
-- row has the mapping's UUID as its debug_id.
ALTER TABLE sourcemap_bundles ADD COLUMN kind TEXT NOT NULL DEFAULT 'sourcemap';

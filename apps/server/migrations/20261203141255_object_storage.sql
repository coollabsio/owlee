-- One SQL file for SQLite and Postgres.
-- An S3 bucket for large blobs. The database stays the local tier: rows record where their blob is.
ALTER TABLE instance_settings ADD COLUMN s3_endpoint TEXT;
ALTER TABLE instance_settings ADD COLUMN s3_region TEXT;
ALTER TABLE instance_settings ADD COLUMN s3_bucket TEXT;
ALTER TABLE instance_settings ADD COLUMN s3_prefix TEXT;
ALTER TABLE instance_settings ADD COLUMN s3_access_key_id TEXT;
-- Sealed with OWLEE_APP_KEY, as smtp_password.
ALTER TABLE instance_settings ADD COLUMN s3_secret_access_key TEXT;
ALTER TABLE instance_settings ADD COLUMN s3_path_style BIGINT NOT NULL DEFAULT 0 CHECK (s3_path_style IN (0, 1));
-- The mover takes blobs to the bucket while this is 1 and back to the database while it is 0.
ALTER TABLE instance_settings ADD COLUMN blobs_in_s3 BIGINT NOT NULL DEFAULT 0 CHECK (blobs_in_s3 IN (0, 1));

-- 'db': the blob is in the row. 's3': the row keeps x'' and the blob is an object whose key comes from the row.
ALTER TABLE replay_segments ADD COLUMN location TEXT NOT NULL DEFAULT 'db' CHECK (location IN ('db', 's3'));
CREATE INDEX replay_segments_location ON replay_segments (location);
ALTER TABLE sourcemap_files ADD COLUMN location TEXT NOT NULL DEFAULT 'db' CHECK (location IN ('db', 's3'));
CREATE INDEX sourcemap_files_location ON sourcemap_files (location);

-- One SQL file for SQLite and Postgres.
-- The endpoint, bucket and prefix of OWLEE_S3_* at the last start, never the secret. A start with
-- other values while rows are in 's3' fails, as their objects are in the recorded bucket.
ALTER TABLE instance_settings ADD COLUMN s3_env_endpoint TEXT;
ALTER TABLE instance_settings ADD COLUMN s3_env_bucket TEXT;
ALTER TABLE instance_settings ADD COLUMN s3_env_prefix TEXT;

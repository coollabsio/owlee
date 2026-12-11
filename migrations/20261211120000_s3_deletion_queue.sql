-- One SQL file for SQLite and Postgres; `-- only:` lines keep a statement to one engine.
-- Keys of S3 objects whose row is gone. The mover deletes each object that no row in 's3' references,
-- so deletes, cascades and retention free their objects in the next pass. The daily sweep stays for
-- the rest. Triggers write the keys, in the form of storage.Blob.Key.
CREATE TABLE blob_deletions (
    object_key TEXT PRIMARY KEY
);

-- only: sqlite
CREATE TRIGGER replay_segments_s3_deleted AFTER DELETE ON replay_segments
WHEN OLD.location = 's3'
BEGIN INSERT INTO blob_deletions (object_key) VALUES ('replays/' || OLD.app_id || '/' || OLD.replay_id || '/' || OLD.segment_id) ON CONFLICT DO NOTHING; END;

-- only: sqlite
CREATE TRIGGER sourcemap_files_s3_deleted AFTER DELETE ON sourcemap_files
WHEN OLD.location = 's3'
BEGIN INSERT INTO blob_deletions (object_key) VALUES ('sourcemaps/' || OLD.bundle_id || '/' || OLD.debug_id || '/map'), ('sourcemaps/' || OLD.bundle_id || '/' || OLD.debug_id || '/minified') ON CONFLICT DO NOTHING; END;

-- A new bundle with the same debug ID replaces the row of the old bundle, whose objects are then unused.
-- only: sqlite
CREATE TRIGGER sourcemap_files_s3_replaced AFTER UPDATE OF bundle_id ON sourcemap_files
WHEN OLD.location = 's3' AND NEW.bundle_id <> OLD.bundle_id
BEGIN INSERT INTO blob_deletions (object_key) VALUES ('sourcemaps/' || OLD.bundle_id || '/' || OLD.debug_id || '/map'), ('sourcemaps/' || OLD.bundle_id || '/' || OLD.debug_id || '/minified') ON CONFLICT DO NOTHING; END;

-- only: postgres
CREATE FUNCTION replay_segment_s3_gone() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN INSERT INTO blob_deletions (object_key) VALUES ('replays/' || OLD.app_id || '/' || OLD.replay_id || '/' || OLD.segment_id) ON CONFLICT DO NOTHING; RETURN NULL; END $$;

-- only: postgres
CREATE FUNCTION sourcemap_file_s3_gone() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN INSERT INTO blob_deletions (object_key) VALUES ('sourcemaps/' || OLD.bundle_id || '/' || OLD.debug_id || '/map'), ('sourcemaps/' || OLD.bundle_id || '/' || OLD.debug_id || '/minified') ON CONFLICT DO NOTHING; RETURN NULL; END $$;

-- only: postgres
CREATE TRIGGER replay_segments_s3_deleted AFTER DELETE ON replay_segments
FOR EACH ROW WHEN (OLD.location = 's3') EXECUTE FUNCTION replay_segment_s3_gone();

-- only: postgres
CREATE TRIGGER sourcemap_files_s3_deleted AFTER DELETE ON sourcemap_files
FOR EACH ROW WHEN (OLD.location = 's3') EXECUTE FUNCTION sourcemap_file_s3_gone();

-- only: postgres
CREATE TRIGGER sourcemap_files_s3_replaced AFTER UPDATE OF bundle_id ON sourcemap_files
FOR EACH ROW WHEN (OLD.location = 's3' AND NEW.bundle_id <> OLD.bundle_id) EXECUTE FUNCTION sourcemap_file_s3_gone();

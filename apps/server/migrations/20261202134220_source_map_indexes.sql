-- Retention finds old files and empty bundles. Deleting a bundle finds its files.
CREATE INDEX sourcemap_files_bundle ON sourcemap_files (bundle_id);
CREATE INDEX sourcemap_files_last_used ON sourcemap_files (last_used_at);
CREATE INDEX sourcemap_bundle_apps_app ON sourcemap_bundle_apps (app_id);

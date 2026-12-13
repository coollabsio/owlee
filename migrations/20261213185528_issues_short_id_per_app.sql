-- One SQL file for SQLite and Postgres.
-- A short id is unique in its app. Short ids from before the prefix became the
-- whole slug can repeat across apps, and a repeat must not refuse new issues.
-- short_id leads, so a lookup by short id still reads this index.
DROP INDEX issues_short_id;
CREATE UNIQUE INDEX issues_short_id ON issues (short_id, app_id);

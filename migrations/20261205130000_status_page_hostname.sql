-- One SQL file for SQLite and Postgres.
-- A status page may also serve on its own hostname. NULL is none, and a
-- unique index allows many NULLs on both engines.
ALTER TABLE status_pages ADD COLUMN hostname TEXT;
CREATE UNIQUE INDEX status_pages_hostname ON status_pages (hostname);

-- One SQL file for SQLite and Postgres.
-- Ownership proof moves to one workspace list of domains. A verified domain
-- covers itself and every subdomain, so sites and link hosts lose their own
-- TXT state and derive it when they are read.
CREATE TABLE domains (
    id TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    domain TEXT NOT NULL,
    verify_token TEXT NOT NULL,
    verified BIGINT NOT NULL DEFAULT 0,
    verified_at BIGINT,
    created_at BIGINT NOT NULL,
    UNIQUE (workspace_id, domain)
);

ALTER TABLE insight_sites DROP COLUMN verified;
ALTER TABLE insight_sites DROP COLUMN verify_token;
ALTER TABLE insight_sites DROP COLUMN verified_at;

ALTER TABLE insight_domains DROP COLUMN verified;
ALTER TABLE insight_domains DROP COLUMN verify_token;
ALTER TABLE insight_domains DROP COLUMN verified_at;

ALTER TABLE insight_domains RENAME TO insight_link_hosts;
ALTER TABLE insight_links RENAME COLUMN domain_id TO host_id;

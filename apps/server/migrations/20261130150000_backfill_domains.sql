-- One SQL file for SQLite and Postgres.
-- Sites and link hosts made before the shared domain list get an unverified
-- domain row each. SQL has no portable random function, so the token is the
-- id of the source row: random, and seen only by members of that workspace.
INSERT INTO domains (id, workspace_id, domain, verify_token, created_at)
SELECT s.id, p.workspace_id, s.domain, s.id, s.created_at
FROM insight_sites s JOIN projects p ON p.id = s.project_id
WHERE NOT EXISTS (
    SELECT 1 FROM domains d WHERE d.workspace_id = p.workspace_id AND d.domain = s.domain
);

INSERT INTO domains (id, workspace_id, domain, verify_token, created_at)
SELECT h.id, h.workspace_id, h.hostname, h.id, h.created_at
FROM insight_link_hosts h
WHERE NOT EXISTS (
    SELECT 1 FROM domains d WHERE d.workspace_id = h.workspace_id AND d.domain = h.hostname
);

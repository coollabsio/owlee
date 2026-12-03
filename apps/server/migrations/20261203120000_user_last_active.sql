-- One SQL file for SQLite and Postgres.
-- When the account last used Owlee in a browser session. Sessions are deleted at
-- sign-out and expiry, so the account keeps its own copy for Admin → Users.
ALTER TABLE users ADD COLUMN last_active_at BIGINT;
UPDATE users SET last_active_at = (SELECT MAX(s.last_activity_at) FROM sessions s WHERE s.user_id = users.id);

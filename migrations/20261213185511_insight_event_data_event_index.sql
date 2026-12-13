-- One SQL file for SQLite and Postgres.
-- Deleting an insight event deletes its data rows through the foreign key, and
-- without this index each deleted event reads every row of the table.
CREATE INDEX insight_event_data_event ON insight_event_data (event_id);

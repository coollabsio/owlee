-- One SQL file for SQLite and Postgres.
-- The trace list reads the newest entry spans of one source at a time, in the
-- order of this index, and stops at the page's limit. In an index of the source
-- and the start alone, it reads the spans that are not entries too and sorts
-- the spans of each start by their ids.
CREATE INDEX spans_source_entry_start ON spans (source_id, is_entry, start_us, trace_id, span_id);

-- One SQL file for SQLite and Postgres.
-- A trace page reads the spans and the logs of one trace in time order. With
-- the time in the index, the planner uses it even before ANALYZE has run,
-- instead of an index of the source that reads every span or log of it.
CREATE INDEX spans_trace_start ON spans (trace_id, start_us);
DROP INDEX spans_trace;
CREATE INDEX logs_trace_time ON logs (trace_id, time_ms);
DROP INDEX logs_trace;


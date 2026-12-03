//! All server integration tests, in one binary, so the server crate links once.

mod admin_tokens;
mod analytics_bench;
mod api_tokens;
mod auth;
mod backup;
mod dashboard;
mod errors;
mod fake_s3;
mod flow;
mod funnel_bench;
mod ingest_guard;
mod insights;
mod instance_settings;
mod logs_load;
mod notifications;
mod openapi;
mod posthog;
mod privacy;
mod replays;
mod s3;
mod security_headers;
mod setup;
mod sourcemaps;
mod status_tokens;
mod telemetry;
mod workspaces;

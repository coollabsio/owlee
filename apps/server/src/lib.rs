//! Owlee HTTP server, scheduler, and persistence.
//!
//! Mirrors Orbit's `apps/server`: a binary that migrates on boot, serves the
//! API, and embeds the built React app. There is no realtime layer.

mod accounts;
mod agent;
mod api_tokens;
mod browser;
mod checker;
mod cli;
mod connectivity;
mod dashboard;
mod dns;
mod engine;
mod error;
mod errors;
mod headers;
mod insights;
mod instance_settings;
mod intake;
mod invitations;
mod limit;
mod mcp;
mod migrations;
mod notify;
mod openapi;
mod outbound;
mod ownership;
mod paging;
mod peer;
mod present;
mod quota;
mod repo;
mod retention;
mod routes;
pub mod s3;
mod scheduler;
mod secret_box;
mod security_headers;
mod seed;
mod setup;
mod state;
mod static_assets;
mod storage;
mod telemetry;
mod update_check;
mod verify;
mod workspaces;

pub use cli::run;
pub use dns::MapResolver;
pub use engine::{AGENT_GRACE_MS, reconcile_agents};
pub use errors::{prune_replays, seed_demo as seed_errors};
pub use instance_settings::permit_signup;
pub use notify::{Outbox, SentMail, retry_due as retry_deliveries};
pub use quota::today as quota_today;
pub use retention::{prune_before, prune_expired};
pub use routes::router;
pub use seed::{DEMO_EMAIL, DEMO_PASSWORD, DemoScope};
pub use setup::{SetupError, initialize_setup_token, is_complete, rotate_setup_token, setup_url};
pub use state::{AppState, TestSession, boot, editor_session, member_session, testing_config};
pub use storage::{
    Settings as StorageSettings, run_pass as move_blobs, save_settings as save_storage_settings,
    sweep as sweep_blobs,
};
pub use telemetry::{Cutoffs as TelemetryCutoffs, prune as prune_telemetry};
pub use verify::recheck_verified;

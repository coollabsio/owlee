//! Error-reporting domain: Sentry envelope decoding, event normalization, and
//! issue fingerprinting. HTTP and storage live in `apps/server`.

mod artifact_bundle;
mod envelope;
mod event;
mod limit;
mod replay;
mod scrub;
mod sourcemap_resolve;

pub use artifact_bundle::{BundleError, BundleFile, BundleLimits, ParsedBundle, parse_bundle};
pub use envelope::{BodyError, Envelope, EnvelopeError, EnvelopeItem, decode_body, parse_envelope};
pub use event::{NormalizedEvent, normalize_event};
pub use limit::limit_raw_event;
pub use replay::{
    MAX_SEGMENT_ID, RecordingEncoding, ReplayError, ReplaySegment, ReplayType, is_replay_id,
    parse_replay,
};
pub use scrub::{is_sensitive, scrub_query, scrub_raw_event, scrub_text};
pub use sourcemap_resolve::{build_cache, resolve_js_frames, sourcemap_debug_ids};

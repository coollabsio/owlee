//! Persistence for both SQLite and Postgres. Statements use `$1` placeholders
//! and BIGINT counters so one query text runs on either backend.

use std::ops::DerefMut;

use owlee_domain::{
    Assertion, CheckStatus, CheckType, DailyCount, HeaderPair, IncidentImpact, IncidentStatus,
    JobType, MonitorState,
};
use owlee_platform::{AppKey, Database, Id, ParseIdError, TimestampMillis};
use serde::de::DeserializeOwned;
use sqlx::{Any, Row, Transaction};

use crate::workspaces::Projects;

const MONITOR_COLUMNS: &str = "\
m.id, m.project_id, m.name, m.description, m.job_type, m.url, m.method, m.headers_json, m.body, \
m.timeout_ms, m.interval_seconds, m.degraded_after_ms, m.expected_status, m.assertions_json, \
m.follow_redirects, m.failure_threshold, m.active, m.state, m.consecutive_failures, m.last_checked_at, \
m.next_check_at, m.created_at, m.updated_at, m.agent_id, m.check_type, m.state_changed_at, \
m.agent_lost_at";

/// `column` names a project inside the workspace bound at `$n`, and one of
/// `projects` bound from `$n + 1`. Bind them with `bind_scope`.
fn in_scope(column: &str, n: usize, projects: &Projects) -> String {
    format!(
        "{column} IN (SELECT id FROM projects WHERE workspace_id = ${n}){}",
        projects.sql(column, n + 1)
    )
}

fn bind_scope<'q>(
    query: sqlx::query::Query<'q, Any, sqlx::any::AnyArguments<'q>>,
    workspace_id: Id,
    projects: &Projects,
) -> sqlx::query::Query<'q, Any, sqlx::any::AnyArguments<'q>> {
    projects.bind(query.bind(workspace_id.to_string()))
}

#[derive(Clone, Debug)]
pub struct User {
    pub id: Id,
    pub email: String,
    pub display_name: String,
    pub installation_admin: bool,
    pub password_hash: String,
    /// Cannot sign in. Sessions stop working even if one was missed at disable time.
    pub disabled: bool,
    #[allow(dead_code)]
    pub created_at: TimestampMillis,
}

#[derive(Clone, Debug)]
pub struct Monitor {
    pub id: Id,
    pub project_id: Id,
    pub name: String,
    pub description: String,
    pub job_type: JobType,
    pub url: String,
    pub method: String,
    pub request: SealedRequest,
    pub timeout_ms: i64,
    pub interval_seconds: i64,
    pub degraded_after_ms: Option<i64>,
    pub expected_status: Option<i64>,
    pub assertions: Vec<Assertion>,
    pub follow_redirects: bool,
    pub failure_threshold: i32,
    pub active: bool,
    pub state: MonitorState,
    pub consecutive_failures: i32,
    pub last_checked_at: Option<TimestampMillis>,
    pub next_check_at: TimestampMillis,
    pub created_at: TimestampMillis,
    pub updated_at: TimestampMillis,
    /// When `state` or `active` last changed.
    pub state_changed_at: TimestampMillis,
    /// The agent that runs this check. `None` means this server runs it.
    pub agent_id: Option<Id>,
    /// Set only for agent checks. `None` means `job_type` says it all.
    pub check_type: Option<CheckType>,
    /// Set while the monitor is down because its agent is silent. No check failed.
    pub agent_lost_at: Option<TimestampMillis>,
}

/// What a monitor sends besides the URL.
#[derive(Clone, Debug, Default, Eq, PartialEq)]
pub struct MonitorRequest {
    pub headers: Vec<HeaderPair>,
    pub body: String,
}

/// A `MonitorRequest` as stored. Headers and bodies often carry API tokens, so
/// both columns are sealed under `OWLEE_APP_KEY` and bound to the monitor id.
#[derive(Clone, Debug)]
pub struct SealedRequest {
    headers_json: String,
    body: String,
}

impl SealedRequest {
    pub fn seal(key: &AppKey, monitor_id: Id, request: &MonitorRequest) -> Self {
        Self {
            headers_json: crate::secret_box::seal(
                key,
                monitor_aad("headers_json", monitor_id).as_bytes(),
                &json(&request.headers),
            ),
            body: crate::secret_box::seal(
                key,
                monitor_aad("body", monitor_id).as_bytes(),
                &request.body,
            ),
        }
    }

    /// `None` when either column does not open with `OWLEE_APP_KEY`.
    pub fn open(&self, key: &AppKey, monitor_id: Id) -> Option<MonitorRequest> {
        let headers = crate::secret_box::open(
            key,
            monitor_aad("headers_json", monitor_id).as_bytes(),
            &self.headers_json,
        )?;
        Some(MonitorRequest {
            headers: serde_json::from_str(&headers).ok()?,
            body: crate::secret_box::open(
                key,
                monitor_aad("body", monitor_id).as_bytes(),
                &self.body,
            )?,
        })
    }
}

fn monitor_aad(column: &str, id: Id) -> String {
    format!("monitors.{column}:{id}")
}

#[derive(Clone, Debug)]
pub struct Agent {
    pub id: Id,
    pub project_id: Id,
    pub name: String,
    pub last_seen_at: Option<TimestampMillis>,
    pub created_at: TimestampMillis,
    pub monitor_count: i64,
}

#[derive(Clone, Debug)]
pub struct NewCheck {
    pub id: Id,
    pub monitor_id: Id,
    pub status: CheckStatus,
    pub status_code: Option<i64>,
    pub latency_ms: i64,
    pub error: Option<String>,
    pub region: String,
    pub checked_at: TimestampMillis,
}

#[derive(Clone, Debug)]
pub struct CheckRow {
    pub id: Id,
    pub status: CheckStatus,
    pub status_code: Option<i64>,
    pub latency_ms: i64,
    pub error: Option<String>,
    pub region: String,
    pub checked_at: TimestampMillis,
}

#[derive(Clone, Debug)]
pub struct DailyRow {
    pub monitor_id: Id,
    pub count: DailyCount,
}

#[derive(Clone, Debug)]
pub struct StatusCount {
    pub monitor_id: Id,
    pub status: CheckStatus,
    pub total: i64,
}

#[derive(Clone, Debug)]
pub struct Page {
    pub id: Id,
    pub project_id: Id,
    pub title: String,
    pub description: String,
    pub slug: String,
    pub published: bool,
    pub homepage_url: Option<String>,
    pub created_at: TimestampMillis,
    pub updated_at: TimestampMillis,
}

#[derive(Clone, Debug)]
pub struct Component {
    pub id: Id,
    #[allow(dead_code)]
    pub page_id: Id,
    pub monitor_id: Id,
    pub name: String,
    pub description: String,
    pub position: i64,
}

#[derive(Clone, Debug)]
pub struct Incident {
    pub id: Id,
    pub project_id: Id,
    pub page_id: Option<Id>,
    pub monitor_id: Option<Id>,
    pub title: String,
    pub status: IncidentStatus,
    pub impact: IncidentImpact,
    pub auto: bool,
    pub started_at: TimestampMillis,
    pub resolved_at: Option<TimestampMillis>,
    pub created_at: TimestampMillis,
    pub updated_at: TimestampMillis,
}

#[derive(Clone, Debug)]
pub struct IncidentUpdate {
    pub id: Id,
    pub incident_id: Id,
    pub status: IncidentStatus,
    pub message: String,
    pub created_at: TimestampMillis,
}

#[derive(Clone, Debug)]
pub struct Maintenance {
    pub id: Id,
    pub project_id: Id,
    pub page_id: Option<Id>,
    pub title: String,
    pub message: String,
    pub starts_at: TimestampMillis,
    pub ends_at: TimestampMillis,
    pub monitor_ids: Vec<Id>,
    pub created_at: TimestampMillis,
}

#[derive(Clone, Debug)]
pub struct Channel {
    pub id: Id,
    pub workspace_id: Id,
    pub name: String,
    pub provider: String,
    /// Plaintext here, sealed in `config_json`. `None` when the stored value
    /// does not open with `OWLEE_APP_KEY`.
    pub config: Option<serde_json::Value>,
    pub enabled: bool,
    /// Gets new and regressed error-tracking issues.
    pub error_issues: bool,
    pub created_at: TimestampMillis,
}

#[derive(Clone, Debug)]
pub struct Delivery {
    pub id: Id,
    #[allow(dead_code)]
    pub notification_id: Id,
    pub event: String,
    pub status: String,
    pub error: Option<String>,
    pub attempts: i64,
    /// Set while the delivery waits for a retry.
    pub next_attempt_at: Option<TimestampMillis>,
    pub created_at: TimestampMillis,
}

/// A pending delivery whose next attempt is due.
#[derive(Clone, Debug)]
pub struct DueDelivery {
    pub id: Id,
    pub notification_id: Id,
    pub attempts: i64,
    pub next_attempt_at: i64,
    pub payload_json: String,
}

#[derive(Clone, Debug)]
pub struct Audit {
    pub id: Id,
    #[allow(dead_code)]
    pub actor_id: Option<Id>,
    pub action: String,
    pub resource_type: String,
    pub resource_id: Option<String>,
    pub occurred_at: TimestampMillis,
}

pub async fn count_users(db: &Database) -> Result<i64, sqlx::Error> {
    let row = sqlx::query("SELECT COUNT(*) AS n FROM users")
        .fetch_one(db.pool())
        .await?;
    row.try_get("n")
}

pub async fn user_by_email(db: &Database, email: &str) -> Result<Option<User>, sqlx::Error> {
    let row = sqlx::query(
        "SELECT id, email, display_name, installation_admin, password_hash, disabled_at, created_at FROM users WHERE normalized_email = $1",
    )
    .bind(email)
    .fetch_optional(db.pool())
    .await?;
    row.as_ref().map(map_user).transpose()
}

#[derive(Clone, Debug)]
pub struct Account {
    pub id: Id,
    pub email: String,
    pub display_name: String,
    pub installation_admin: bool,
    pub disabled: bool,
    pub workspace_count: i64,
    pub last_active_at: Option<TimestampMillis>,
}

pub async fn list_accounts(db: &Database) -> Result<Vec<Account>, sqlx::Error> {
    let rows = sqlx::query(
        "SELECT id, email, display_name, installation_admin, disabled_at, last_active_at, \
         (SELECT COUNT(*) FROM memberships m WHERE m.user_id = users.id) AS workspace_count \
         FROM users ORDER BY created_at, id",
    )
    .fetch_all(db.pool())
    .await?;
    rows.iter()
        .map(|row| {
            Ok(Account {
                id: parse_id(row, "id")?,
                email: row.try_get("email")?,
                display_name: row.try_get("display_name")?,
                installation_admin: row.try_get::<i64, _>("installation_admin")? != 0,
                disabled: row.try_get::<Option<i64>, _>("disabled_at")?.is_some(),
                workspace_count: row.try_get("workspace_count")?,
                last_active_at: optional_millis(row, "last_active_at")?,
            })
        })
        .collect()
}

pub async fn set_installation_admin(
    db: &Database,
    id: Id,
    admin: bool,
    now: TimestampMillis,
) -> Result<bool, sqlx::Error> {
    let updated =
        sqlx::query("UPDATE users SET installation_admin = $1, updated_at = $2 WHERE id = $3")
            .bind(i64::from(admin))
            .bind(now.as_millis())
            .bind(id.to_string())
            .execute(db.pool())
            .await?;
    Ok(updated.rows_affected() == 1)
}

pub async fn insert_user(
    db: &Database,
    id: Id,
    email: &str,
    normalized: &str,
    display_name: &str,
    password_hash: &str,
    now: TimestampMillis,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "INSERT INTO users (id, email, normalized_email, display_name, password_hash, created_at, updated_at) \
         VALUES ($1, $2, $3, $4, $5, $6, $6)",
    )
    .bind(id.to_string())
    .bind(email)
    .bind(normalized)
    .bind(display_name)
    .bind(password_hash)
    .bind(now.as_millis())
    .execute(db.pool())
    .await?;
    Ok(())
}

pub async fn insert_session(
    db: &Database,
    id: Id,
    token_hash: &str,
    user_id: Id,
    now: TimestampMillis,
    idle_expires: TimestampMillis,
    absolute_expires: TimestampMillis,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "INSERT INTO sessions (id, token_hash, user_id, created_at, last_activity_at, idle_expires_at, absolute_expires_at) \
         VALUES ($1, $2, $3, $4, $4, $5, $6)",
    )
    .bind(id.to_string())
    .bind(token_hash)
    .bind(user_id.to_string())
    .bind(now.as_millis())
    .bind(idle_expires.as_millis())
    .bind(absolute_expires.as_millis())
    .execute(db.pool())
    .await?;
    touch_user(db, &user_id.to_string(), now).await
}

/// Admin → Users shows it; sessions do not keep it, as they are deleted at sign-out.
async fn touch_user(db: &Database, user_id: &str, now: TimestampMillis) -> Result<(), sqlx::Error> {
    sqlx::query("UPDATE users SET last_active_at = $1 WHERE id = $2")
        .bind(now.as_millis())
        .bind(user_id)
        .execute(db.pool())
        .await?;
    Ok(())
}

pub async fn authenticate(
    db: &Database,
    token_hash: &str,
    now: TimestampMillis,
) -> Result<Option<User>, sqlx::Error> {
    let row = sqlx::query(
        "SELECT user_id, last_activity_at, idle_expires_at, absolute_expires_at, revoked_at \
         FROM sessions WHERE token_hash = $1",
    )
    .bind(token_hash)
    .fetch_optional(db.pool())
    .await?;
    let Some(row) = row else {
        return Ok(None);
    };
    let revoked: Option<i64> = row.try_get("revoked_at")?;
    let idle: i64 = row.try_get("idle_expires_at")?;
    let absolute: i64 = row.try_get("absolute_expires_at")?;
    if revoked.is_some() || now.as_millis() >= idle || now.as_millis() >= absolute {
        return Ok(None);
    }
    let user_id: String = row.try_get("user_id")?;
    let last: i64 = row.try_get("last_activity_at")?;
    if now.as_millis() - last > 5 * 60 * 1000 {
        let idle_expires = now.as_millis() + 30 * 24 * 60 * 60 * 1000;
        sqlx::query(
            "UPDATE sessions SET last_activity_at = $1, idle_expires_at = $2 WHERE token_hash = $3",
        )
        .bind(now.as_millis())
        .bind(idle_expires.min(absolute))
        .bind(token_hash)
        .execute(db.pool())
        .await?;
        touch_user(db, &user_id, now).await?;
    }
    let user = sqlx::query(
        "SELECT id, email, display_name, installation_admin, password_hash, disabled_at, created_at FROM users WHERE id = $1",
    )
    .bind(&user_id)
    .fetch_optional(db.pool())
    .await?;
    Ok(user
        .as_ref()
        .map(map_user)
        .transpose()?
        .filter(|user| !user.disabled))
}

pub async fn revoke_token(
    db: &Database,
    token_hash: &str,
    now: TimestampMillis,
) -> Result<(), sqlx::Error> {
    sqlx::query("UPDATE sessions SET revoked_at = $1 WHERE token_hash = $2 AND revoked_at IS NULL")
        .bind(now.as_millis())
        .bind(token_hash)
        .execute(db.pool())
        .await?;
    Ok(())
}

pub async fn user_by_id(db: &Database, id: Id) -> Result<Option<User>, sqlx::Error> {
    let row = sqlx::query(
        "SELECT id, email, display_name, installation_admin, password_hash, disabled_at, created_at FROM users WHERE id = $1",
    )
    .bind(id.to_string())
    .fetch_optional(db.pool())
    .await?;
    row.as_ref().map(map_user).transpose()
}

pub async fn set_password(
    db: &Database,
    user_id: Id,
    password_hash: &str,
    now: TimestampMillis,
) -> Result<(), sqlx::Error> {
    sqlx::query("UPDATE users SET password_hash = $1, updated_at = $2 WHERE id = $3")
        .bind(password_hash)
        .bind(now.as_millis())
        .bind(user_id.to_string())
        .execute(db.pool())
        .await?;
    Ok(())
}

#[derive(Clone, Debug)]
pub struct Session {
    pub id: Id,
    pub token_hash: String,
    pub created_at: TimestampMillis,
    pub last_activity_at: TimestampMillis,
}

/// Live sessions of one user, newest first.
pub async fn list_sessions(
    db: &Database,
    user_id: Id,
    now: TimestampMillis,
) -> Result<Vec<Session>, sqlx::Error> {
    let rows = sqlx::query(
        "SELECT id, token_hash, created_at, last_activity_at FROM sessions \
         WHERE user_id = $1 AND revoked_at IS NULL AND idle_expires_at > $2 AND absolute_expires_at > $2 \
         ORDER BY created_at DESC, id DESC",
    )
    .bind(user_id.to_string())
    .bind(now.as_millis())
    .fetch_all(db.pool())
    .await?;
    rows.iter()
        .map(|row| {
            Ok(Session {
                id: parse_id(row, "id")?,
                token_hash: row.try_get("token_hash")?,
                created_at: TimestampMillis::from_millis(row.try_get("created_at")?),
                last_activity_at: TimestampMillis::from_millis(row.try_get("last_activity_at")?),
            })
        })
        .collect()
}

/// Revokes every live session of the user except the one with `keep_token_hash`.
pub async fn revoke_user_sessions(
    db: &Database,
    user_id: Id,
    keep_token_hash: Option<&str>,
    now: TimestampMillis,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "UPDATE sessions SET revoked_at = $1 \
         WHERE user_id = $2 AND revoked_at IS NULL AND token_hash <> $3",
    )
    .bind(now.as_millis())
    .bind(user_id.to_string())
    .bind(keep_token_hash.unwrap_or(""))
    .execute(db.pool())
    .await?;
    Ok(())
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum Purpose {
    Register,
    Recovery,
}

impl Purpose {
    const fn as_str(self) -> &'static str {
        match self {
            Self::Register => "register",
            Self::Recovery => "recovery",
        }
    }
}

#[derive(Clone, Debug)]
pub struct EmailToken {
    pub email: String,
    pub user_id: Option<Id>,
}

pub async fn insert_email_token(
    db: &Database,
    token_hash: &str,
    purpose: Purpose,
    email: &str,
    user_id: Option<Id>,
    now: TimestampMillis,
    expires_at: TimestampMillis,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "INSERT INTO email_tokens (token_hash, purpose, email, user_id, expires_at, created_at) \
         VALUES ($1, $2, $3, $4, $5, $6)",
    )
    .bind(token_hash)
    .bind(purpose.as_str())
    .bind(email)
    .bind(user_id.map(|id| id.to_string()))
    .bind(expires_at.as_millis())
    .bind(now.as_millis())
    .execute(db.pool())
    .await?;
    Ok(())
}

/// Whether `consume_email_token` would accept the token now. Uses nothing up.
pub async fn email_token_live(
    db: &Database,
    token_hash: &str,
    purpose: Purpose,
    now: TimestampMillis,
) -> Result<bool, sqlx::Error> {
    let row = sqlx::query(
        "SELECT 1 FROM email_tokens \
         WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > $3",
    )
    .bind(token_hash)
    .bind(purpose.as_str())
    .bind(now.as_millis())
    .fetch_optional(db.pool())
    .await?;
    Ok(row.is_some())
}

/// Marks a live token used and returns it. A second call for the same token,
/// even a concurrent one, gets `None`.
pub async fn consume_email_token(
    db: &Database,
    token_hash: &str,
    purpose: Purpose,
    now: TimestampMillis,
) -> Result<Option<EmailToken>, sqlx::Error> {
    let used = sqlx::query(
        "UPDATE email_tokens SET used_at = $1 \
         WHERE token_hash = $2 AND purpose = $3 AND used_at IS NULL AND expires_at > $1",
    )
    .bind(now.as_millis())
    .bind(token_hash)
    .bind(purpose.as_str())
    .execute(db.pool())
    .await?;
    if used.rows_affected() != 1 {
        return Ok(None);
    }
    let row = sqlx::query("SELECT email, user_id FROM email_tokens WHERE token_hash = $1")
        .bind(token_hash)
        .fetch_one(db.pool())
        .await?;
    Ok(Some(EmailToken {
        email: row.try_get("email")?,
        user_id: optional_id(&row, "user_id")?,
    }))
}

pub async fn list_monitors(
    db: &Database,
    workspace_id: Id,
    projects: &Projects,
) -> Result<Vec<Monitor>, sqlx::Error> {
    let sql = format!(
        "SELECT {MONITOR_COLUMNS} FROM monitors m WHERE {} ORDER BY lower(m.name), m.id",
        in_scope("m.project_id", 1, projects)
    );
    let rows = bind_scope(sqlx::query(&sql), workspace_id, projects)
        .fetch_all(db.pool())
        .await?;
    rows.iter().map(map_monitor).collect()
}

/// Any monitor by id. Handlers use `workspace_monitor` instead.
pub async fn get_monitor(db: &Database, id: Id) -> Result<Option<Monitor>, sqlx::Error> {
    let row = sqlx::query(&format!(
        "SELECT {MONITOR_COLUMNS} FROM monitors m WHERE m.id = $1"
    ))
    .bind(id.to_string())
    .fetch_optional(db.pool())
    .await?;
    row.as_ref().map(map_monitor).transpose()
}

pub async fn workspace_monitor(
    db: &Database,
    workspace_id: Id,
    id: Id,
) -> Result<Option<Monitor>, sqlx::Error> {
    let sql = format!(
        "SELECT {MONITOR_COLUMNS} FROM monitors m WHERE m.id = $1 AND {}",
        in_scope("m.project_id", 2, &Projects::All)
    );
    let row = sqlx::query(&sql)
        .bind(id.to_string())
        .bind(workspace_id.to_string())
        .fetch_optional(db.pool())
        .await?;
    row.as_ref().map(map_monitor).transpose()
}

#[allow(clippy::too_many_arguments)]
pub async fn insert_monitor(db: &Database, monitor: &Monitor) -> Result<(), sqlx::Error> {
    sqlx::query(
        "INSERT INTO monitors (\
            id, name, description, job_type, url, method, headers_json, body, timeout_ms, interval_seconds, \
            degraded_after_ms, expected_status, assertions_json, follow_redirects, failure_threshold, active, \
            state, consecutive_failures, last_checked_at, next_check_at, created_at, updated_at, agent_id, check_type, \
            project_id, state_changed_at\
         ) VALUES (\
            $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26\
         )",
    )
    .bind(monitor.id.to_string())
    .bind(&monitor.name)
    .bind(&monitor.description)
    .bind(monitor.job_type.as_str())
    .bind(&monitor.url)
    .bind(&monitor.method)
    .bind(&monitor.request.headers_json)
    .bind(&monitor.request.body)
    .bind(monitor.timeout_ms)
    .bind(monitor.interval_seconds)
    .bind(monitor.degraded_after_ms)
    .bind(monitor.expected_status)
    .bind(json(&monitor.assertions))
    .bind(bit(monitor.follow_redirects))
    .bind(i64::from(monitor.failure_threshold))
    .bind(bit(monitor.active))
    .bind(monitor.state.as_str())
    .bind(i64::from(monitor.consecutive_failures))
    .bind(monitor.last_checked_at.map(TimestampMillis::as_millis))
    .bind(monitor.next_check_at.as_millis())
    .bind(monitor.created_at.as_millis())
    .bind(monitor.updated_at.as_millis())
    .bind(monitor.agent_id.map(|id| id.to_string()))
    .bind(monitor.check_type.map(CheckType::as_str))
    .bind(monitor.project_id.to_string())
    .bind(monitor.state_changed_at.as_millis())
    .execute(db.pool())
    .await?;
    Ok(())
}

pub async fn update_monitor(db: &Database, monitor: &Monitor) -> Result<(), sqlx::Error> {
    sqlx::query(
        "UPDATE monitors SET name = $1, description = $2, job_type = $3, url = $4, method = $5, \
         headers_json = $6, body = $7, timeout_ms = $8, interval_seconds = $9, degraded_after_ms = $10, \
         expected_status = $11, assertions_json = $12, follow_redirects = $13, failure_threshold = $14, \
         state_changed_at = CASE WHEN active != $15 THEN $17 ELSE state_changed_at END, \
         active = $15, next_check_at = $16, updated_at = $17 WHERE id = $18",
    )
    .bind(&monitor.name)
    .bind(&monitor.description)
    .bind(monitor.job_type.as_str())
    .bind(&monitor.url)
    .bind(&monitor.method)
    .bind(&monitor.request.headers_json)
    .bind(&monitor.request.body)
    .bind(monitor.timeout_ms)
    .bind(monitor.interval_seconds)
    .bind(monitor.degraded_after_ms)
    .bind(monitor.expected_status)
    .bind(json(&monitor.assertions))
    .bind(bit(monitor.follow_redirects))
    .bind(i64::from(monitor.failure_threshold))
    .bind(bit(monitor.active))
    .bind(monitor.next_check_at.as_millis())
    .bind(monitor.updated_at.as_millis())
    .bind(monitor.id.to_string())
    .execute(db.pool())
    .await?;
    Ok(())
}

pub async fn set_active(
    db: &Database,
    id: Id,
    active: bool,
    next_check_at: i64,
    now: i64,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "UPDATE monitors SET state_changed_at = CASE WHEN active != $1 THEN $3 ELSE state_changed_at END, \
         active = $1, next_check_at = $2, updated_at = $3 WHERE id = $4",
    )
    .bind(bit(active))
    .bind(next_check_at)
    .bind(now)
    .bind(id.to_string())
    .execute(db.pool())
    .await?;
    Ok(())
}

pub async fn delete_monitor(db: &Database, workspace_id: Id, id: Id) -> Result<bool, sqlx::Error> {
    let sql = format!(
        "DELETE FROM monitors WHERE id = $1 AND {}",
        in_scope("project_id", 2, &Projects::All)
    );
    let result = sqlx::query(&sql)
        .bind(id.to_string())
        .bind(workspace_id.to_string())
        .execute(db.pool())
        .await?;
    Ok(result.rows_affected() > 0)
}

pub async fn due_monitors(
    db: &Database,
    now: i64,
    limit: i64,
) -> Result<Vec<Monitor>, sqlx::Error> {
    let rows = sqlx::query(&format!(
        "SELECT {MONITOR_COLUMNS} FROM monitors m \
         WHERE m.active = 1 AND m.agent_id IS NULL AND m.next_check_at <= $1 \
         ORDER BY m.next_check_at LIMIT $2"
    ))
    .bind(now)
    .bind(limit)
    .fetch_all(db.pool())
    .await?;
    rows.iter().map(map_monitor).collect()
}

pub async fn claim_monitor(
    db: &Database,
    id: Id,
    now: i64,
    next: i64,
) -> Result<bool, sqlx::Error> {
    let result = sqlx::query(
        "UPDATE monitors SET next_check_at = $1, updated_at = $2 \
         WHERE id = $3 AND active = 1 AND next_check_at <= $2",
    )
    .bind(next)
    .bind(now)
    .bind(id.to_string())
    .execute(db.pool())
    .await?;
    Ok(result.rows_affected() > 0)
}

const AGENT_COLUMNS: &str = "\
a.id, a.project_id, a.name, a.last_seen_at, a.created_at, \
(SELECT COUNT(*) FROM monitors m WHERE m.agent_id = a.id) AS monitor_count";

pub async fn list_agents(
    db: &Database,
    workspace_id: Id,
    projects: &Projects,
) -> Result<Vec<Agent>, sqlx::Error> {
    let sql = format!(
        "SELECT {AGENT_COLUMNS} FROM agents a WHERE {} ORDER BY lower(a.name), a.id",
        in_scope("a.project_id", 1, projects)
    );
    let rows = bind_scope(sqlx::query(&sql), workspace_id, projects)
        .fetch_all(db.pool())
        .await?;
    rows.iter().map(map_agent).collect()
}

pub async fn workspace_agent(
    db: &Database,
    workspace_id: Id,
    id: Id,
) -> Result<Option<Agent>, sqlx::Error> {
    let sql = format!(
        "SELECT {AGENT_COLUMNS} FROM agents a WHERE a.id = $1 AND {}",
        in_scope("a.project_id", 2, &Projects::All)
    );
    let row = sqlx::query(&sql)
        .bind(id.to_string())
        .bind(workspace_id.to_string())
        .fetch_optional(db.pool())
        .await?;
    row.as_ref().map(map_agent).transpose()
}

/// `except` is the agent that is being renamed, so it does not collide with itself.
pub async fn agent_name_taken(
    db: &Database,
    project_id: Id,
    name: &str,
    except: Option<Id>,
) -> Result<bool, sqlx::Error> {
    let row = sqlx::query(
        "SELECT id FROM agents WHERE project_id = $1 AND lower(name) = lower($2) AND id != $3",
    )
    .bind(project_id.to_string())
    .bind(name)
    .bind(except.map(|id| id.to_string()).unwrap_or_default())
    .fetch_optional(db.pool())
    .await?;
    Ok(row.is_some())
}

pub async fn insert_agent(
    db: &Database,
    id: Id,
    project_id: Id,
    name: &str,
    token_hash: &str,
    now: TimestampMillis,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "INSERT INTO agents (id, project_id, name, token_hash, created_at) VALUES ($1, $2, $3, $4, $5)",
    )
    .bind(id.to_string())
    .bind(project_id.to_string())
    .bind(name)
    .bind(token_hash)
    .bind(now.as_millis())
    .execute(db.pool())
    .await?;
    Ok(())
}

pub async fn set_agent_token(db: &Database, id: Id, token_hash: &str) -> Result<(), sqlx::Error> {
    sqlx::query("UPDATE agents SET token_hash = $1 WHERE id = $2")
        .bind(token_hash)
        .bind(id.to_string())
        .execute(db.pool())
        .await?;
    Ok(())
}

/// What an agent reports about one check in its config. Secrets never reach the server.
#[derive(Clone, Debug)]
pub struct AgentCheck {
    pub name: String,
    pub check_type: CheckType,
    pub target: String,
    pub interval_seconds: i64,
    pub timeout_ms: i64,
    pub failure_threshold: i32,
}

/// Makes the agent's monitors match its config: listed checks are created or updated and
/// active, and the agent's other monitors are paused so their history stays.
pub async fn sync_agent_checks(
    db: &Database,
    key: &AppKey,
    agent: &Agent,
    checks: &[AgentCheck],
    now: TimestampMillis,
) -> Result<Vec<(String, Id)>, sqlx::Error> {
    let existing = sqlx::query(&format!(
        "SELECT {MONITOR_COLUMNS} FROM monitors m WHERE m.agent_id = $1"
    ))
    .bind(agent.id.to_string())
    .fetch_all(db.pool())
    .await?
    .iter()
    .map(map_monitor)
    .collect::<Result<Vec<_>, _>>()?;
    let mut ids = Vec::new();
    for check in checks {
        let previous = existing.iter().find(|monitor| monitor.name == check.name);
        let id = previous.map_or_else(Id::new, |monitor| monitor.id);
        let monitor = Monitor {
            id,
            project_id: agent.project_id,
            name: check.name.clone(),
            description: String::new(),
            job_type: check.check_type.job_type(),
            url: check.target.clone(),
            method: "GET".to_owned(),
            // The agent's config holds anything a check sends.
            request: SealedRequest::seal(key, id, &MonitorRequest::default()),
            timeout_ms: check.timeout_ms,
            interval_seconds: check.interval_seconds,
            degraded_after_ms: None,
            expected_status: None,
            assertions: Vec::new(),
            follow_redirects: true,
            failure_threshold: check.failure_threshold,
            active: true,
            state: previous.map_or(MonitorState::Pending, |monitor| monitor.state),
            consecutive_failures: previous.map_or(0, |monitor| monitor.consecutive_failures),
            last_checked_at: previous.and_then(|monitor| monitor.last_checked_at),
            next_check_at: now,
            created_at: previous.map_or(now, |monitor| monitor.created_at),
            updated_at: now,
            state_changed_at: previous.map_or(now, |monitor| monitor.state_changed_at),
            agent_id: Some(agent.id),
            check_type: Some(check.check_type),
            agent_lost_at: previous.and_then(|monitor| monitor.agent_lost_at),
        };
        if previous.is_some() {
            sqlx::query(
                "UPDATE monitors SET job_type = $1, check_type = $2, url = $3, timeout_ms = $4, \
                 interval_seconds = $5, failure_threshold = $6, \
                 state_changed_at = CASE WHEN active = 0 THEN $7 ELSE state_changed_at END, \
                 active = 1, updated_at = $7 WHERE id = $8",
            )
            .bind(monitor.job_type.as_str())
            .bind(check.check_type.as_str())
            .bind(&monitor.url)
            .bind(monitor.timeout_ms)
            .bind(monitor.interval_seconds)
            .bind(i64::from(monitor.failure_threshold))
            .bind(now.as_millis())
            .bind(monitor.id.to_string())
            .execute(db.pool())
            .await?;
        } else {
            insert_monitor(db, &monitor).await?;
        }
        ids.push((monitor.name, monitor.id));
    }
    for monitor in &existing {
        if monitor.active && !checks.iter().any(|check| check.name == monitor.name) {
            set_active(
                db,
                monitor.id,
                false,
                monitor.next_check_at.as_millis(),
                now.as_millis(),
            )
            .await?;
        }
    }
    Ok(ids)
}

pub async fn rename_agent(db: &Database, id: Id, name: &str) -> Result<(), sqlx::Error> {
    sqlx::query("UPDATE agents SET name = $1 WHERE id = $2")
        .bind(name)
        .bind(id.to_string())
        .execute(db.pool())
        .await?;
    Ok(())
}

/// A monitor with the name of the agent that runs it.
pub struct AgentMonitor {
    pub monitor: Monitor,
    pub agent_name: String,
}

fn map_agent_monitors(rows: &[sqlx::any::AnyRow]) -> Result<Vec<AgentMonitor>, sqlx::Error> {
    rows.iter()
        .map(|row| {
            Ok(AgentMonitor {
                monitor: map_monitor(row)?,
                agent_name: row.try_get("agent_name")?,
            })
        })
        .collect()
}

/// Active monitors that still count as checked although their agent was last seen before
/// `cutoff`. Monitors that are already down, or in a maintenance window at `now`, are left out.
pub async fn monitors_of_silent_agents(
    db: &Database,
    cutoff: i64,
    now: i64,
) -> Result<Vec<AgentMonitor>, sqlx::Error> {
    let rows = sqlx::query(&format!(
        "SELECT {MONITOR_COLUMNS}, a.name AS agent_name FROM monitors m \
         JOIN agents a ON a.id = m.agent_id \
         WHERE m.active = 1 AND m.agent_lost_at IS NULL AND m.state != 'down' \
         AND a.last_seen_at < $1 AND NOT ({IN_MAINTENANCE})"
    ))
    .bind(cutoff)
    .bind(now)
    .fetch_all(db.pool())
    .await?;
    map_agent_monitors(&rows)
}

/// Monitors marked as lost whose agent was seen at or after `cutoff`.
pub async fn monitors_of_returned_agents(
    db: &Database,
    cutoff: i64,
) -> Result<Vec<AgentMonitor>, sqlx::Error> {
    let rows = sqlx::query(&format!(
        "SELECT {MONITOR_COLUMNS}, a.name AS agent_name FROM monitors m \
         JOIN agents a ON a.id = m.agent_id \
         WHERE m.agent_lost_at IS NOT NULL AND a.last_seen_at >= $1"
    ))
    .bind(cutoff)
    .fetch_all(db.pool())
    .await?;
    map_agent_monitors(&rows)
}

/// Moves the monitor to down because its agent is silent. Returns false when another tick or
/// process did it first, or when the agent, the monitor, or a pause changed in the meantime.
pub async fn mark_agent_lost(
    tx: &mut Transaction<'_, Any>,
    id: Id,
    cutoff: i64,
    now: i64,
) -> Result<bool, sqlx::Error> {
    let result = sqlx::query(
        "UPDATE monitors SET state = 'down', agent_lost_at = $1, state_changed_at = $1, updated_at = $1 \
         WHERE id = $2 AND active = 1 AND agent_lost_at IS NULL AND state != 'down' \
         AND EXISTS (SELECT 1 FROM agents a WHERE a.id = monitors.agent_id AND a.last_seen_at < $3)",
    )
    .bind(now)
    .bind(id.to_string())
    .bind(cutoff)
    .execute(tx.deref_mut())
    .await?;
    Ok(result.rows_affected() > 0)
}

/// Ends the lost mark. The monitor is pending until the agent sends the next result.
/// Returns false when the mark was already gone.
pub async fn clear_agent_lost(
    tx: &mut Transaction<'_, Any>,
    id: Id,
    now: i64,
) -> Result<bool, sqlx::Error> {
    let result = sqlx::query(
        "UPDATE monitors SET state = 'pending', consecutive_failures = 0, agent_lost_at = NULL, \
         state_changed_at = $1, updated_at = $1 WHERE id = $2 AND agent_lost_at IS NOT NULL",
    )
    .bind(now)
    .bind(id.to_string())
    .execute(tx.deref_mut())
    .await?;
    Ok(result.rows_affected() > 0)
}

/// Deletes an agent that no monitor uses. Returns false when it is missing or in use.
pub async fn delete_agent(db: &Database, id: Id) -> Result<bool, sqlx::Error> {
    let result = sqlx::query(
        "DELETE FROM agents WHERE id = $1 \
         AND NOT EXISTS (SELECT 1 FROM monitors WHERE agent_id = $1)",
    )
    .bind(id.to_string())
    .execute(db.pool())
    .await?;
    Ok(result.rows_affected() > 0)
}

/// Finds the agent for a token and records that it was seen.
pub async fn authenticate_agent(
    db: &Database,
    token_hash: &str,
    now: TimestampMillis,
) -> Result<Option<Agent>, sqlx::Error> {
    let row = sqlx::query(&format!(
        "SELECT {AGENT_COLUMNS} FROM agents a WHERE a.token_hash = $1"
    ))
    .bind(token_hash)
    .fetch_optional(db.pool())
    .await?;
    let Some(agent) = row.as_ref().map(map_agent).transpose()? else {
        return Ok(None);
    };
    sqlx::query("UPDATE agents SET last_seen_at = $1 WHERE id = $2")
        .bind(now.as_millis())
        .bind(agent.id.to_string())
        .execute(db.pool())
        .await?;
    Ok(Some(agent))
}

pub async fn save_outcome(
    tx: &mut Transaction<'_, Any>,
    id: Id,
    state: MonitorState,
    consecutive_failures: i32,
    checked_at: i64,
    next_check_at: i64,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "UPDATE monitors SET state_changed_at = CASE WHEN state != $1 THEN $3 ELSE state_changed_at END, \
         state = $1, consecutive_failures = $2, last_checked_at = $3, \
         next_check_at = $4, updated_at = $3 WHERE id = $5",
    )
    .bind(state.as_str())
    .bind(i64::from(consecutive_failures))
    .bind(checked_at)
    .bind(next_check_at)
    .bind(id.to_string())
    .execute(tx.deref_mut())
    .await?;
    Ok(())
}

pub async fn insert_check(
    tx: &mut Transaction<'_, Any>,
    check: &NewCheck,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "INSERT INTO check_results (id, monitor_id, status, status_code, latency_ms, error, region, checked_at) \
         VALUES ($1, $2, $3, $4, $5, $6, $7, $8)",
    )
    .bind(check.id.to_string())
    .bind(check.monitor_id.to_string())
    .bind(check.status.as_str())
    .bind(check.status_code)
    .bind(check.latency_ms)
    .bind(&check.error)
    .bind(&check.region)
    .bind(check.checked_at.as_millis())
    .execute(tx.deref_mut())
    .await?;
    Ok(())
}

pub async fn bump_daily(
    tx: &mut Transaction<'_, Any>,
    monitor_id: Id,
    day: i64,
    status: CheckStatus,
    latency_ms: i64,
) -> Result<(), sqlx::Error> {
    let (success, degraded, failure, maintenance, latency_sum, latency_count) = match status {
        CheckStatus::Success => (1, 0, 0, 0, latency_ms, 1),
        CheckStatus::Degraded => (0, 1, 0, 0, latency_ms, 1),
        CheckStatus::Failure => (0, 0, 1, 0, latency_ms, 1),
        CheckStatus::Maintenance => (0, 0, 0, 1, 0, 0),
    };
    sqlx::query(
        "INSERT INTO monitor_daily_stats \
            (monitor_id, day, success, degraded, failure, maintenance, latency_sum, latency_count) \
         VALUES ($1, $2, $3, $4, $5, $6, $7, $8) \
         ON CONFLICT (monitor_id, day) DO UPDATE SET \
            success = monitor_daily_stats.success + EXCLUDED.success, \
            degraded = monitor_daily_stats.degraded + EXCLUDED.degraded, \
            failure = monitor_daily_stats.failure + EXCLUDED.failure, \
            maintenance = monitor_daily_stats.maintenance + EXCLUDED.maintenance, \
            latency_sum = monitor_daily_stats.latency_sum + EXCLUDED.latency_sum, \
            latency_count = monitor_daily_stats.latency_count + EXCLUDED.latency_count",
    )
    .bind(monitor_id.to_string())
    .bind(day)
    .bind(success)
    .bind(degraded)
    .bind(failure)
    .bind(maintenance)
    .bind(latency_sum)
    .bind(latency_count)
    .execute(tx.deref_mut())
    .await?;
    Ok(())
}

pub async fn recent_checks(
    db: &Database,
    monitor_id: Id,
    limit: i64,
) -> Result<Vec<CheckRow>, sqlx::Error> {
    let rows = sqlx::query(
        "SELECT id, status, status_code, latency_ms, error, region, checked_at FROM check_results \
         WHERE monitor_id = $1 ORDER BY checked_at DESC LIMIT $2",
    )
    .bind(monitor_id.to_string())
    .bind(limit)
    .fetch_all(db.pool())
    .await?;
    rows.iter().map(map_check).collect()
}

/// The newest check that recorded an error: a failure, or a degraded check.
pub async fn last_error_check(
    db: &Database,
    monitor_id: Id,
) -> Result<Option<CheckRow>, sqlx::Error> {
    let row = sqlx::query(
        "SELECT id, status, status_code, latency_ms, error, region, checked_at FROM check_results \
         WHERE monitor_id = $1 AND error IS NOT NULL ORDER BY checked_at DESC LIMIT 1",
    )
    .bind(monitor_id.to_string())
    .fetch_optional(db.pool())
    .await?;
    row.as_ref().map(map_check).transpose()
}

/// Latencies of the checks that reached the target (success or degraded) since `since`.
pub async fn answered_latencies(
    db: &Database,
    monitor_id: Id,
    since: i64,
) -> Result<Vec<i64>, sqlx::Error> {
    let rows = sqlx::query(
        "SELECT latency_ms FROM check_results \
         WHERE monitor_id = $1 AND checked_at >= $2 AND status IN ('success', 'degraded')",
    )
    .bind(monitor_id.to_string())
    .bind(since)
    .fetch_all(db.pool())
    .await?;
    rows.iter().map(|row| row.try_get("latency_ms")).collect()
}

fn map_check(row: &sqlx::any::AnyRow) -> Result<CheckRow, sqlx::Error> {
    Ok(CheckRow {
        id: parse_id(row, "id")?,
        status: parse_status(&row.try_get::<String, _>("status")?)?,
        status_code: row.try_get("status_code")?,
        latency_ms: row.try_get("latency_ms")?,
        error: row.try_get("error")?,
        region: row.try_get("region")?,
        checked_at: millis(row, "checked_at")?,
    })
}

/// Rows that match `{head} $1 AND monitor_id IN (...) {tail}` for these
/// monitors only, so the query walks the `(monitor_id, ...)` index instead of
/// the whole table. Long lists run in parts to stay under the bind limit.
async fn rows_for_monitors(
    db: &Database,
    head: &str,
    tail: &str,
    since: i64,
    monitor_ids: &[Id],
) -> Result<Vec<sqlx::any::AnyRow>, sqlx::Error> {
    let mut rows = Vec::new();
    for ids in monitor_ids.chunks(500) {
        let placeholders = (2..ids.len() + 2)
            .map(|index| format!("${index}"))
            .collect::<Vec<_>>()
            .join(", ");
        let sql = format!("{head} $1 AND monitor_id IN ({placeholders}) {tail}");
        let mut query = sqlx::query(&sql).bind(since);
        for id in ids {
            query = query.bind(id.to_string());
        }
        rows.extend(query.fetch_all(db.pool()).await?);
    }
    Ok(rows)
}

pub async fn daily_since(
    db: &Database,
    monitor_ids: &[Id],
    start_day: i64,
) -> Result<Vec<DailyRow>, sqlx::Error> {
    let rows = rows_for_monitors(
        db,
        "SELECT monitor_id, day, success, degraded, failure, maintenance, latency_sum, latency_count \
         FROM monitor_daily_stats WHERE day >=",
        "",
        start_day,
        monitor_ids,
    )
    .await?;
    rows.iter()
        .map(|row| {
            Ok(DailyRow {
                monitor_id: parse_id(row, "monitor_id")?,
                count: DailyCount {
                    day: row.try_get("day")?,
                    success: row.try_get("success")?,
                    degraded: row.try_get("degraded")?,
                    failure: row.try_get("failure")?,
                    maintenance: row.try_get("maintenance")?,
                    latency_sum: row.try_get("latency_sum")?,
                    latency_count: row.try_get("latency_count")?,
                },
            })
        })
        .collect()
}

pub async fn counts_since(
    db: &Database,
    monitor_ids: &[Id],
    since: i64,
) -> Result<Vec<StatusCount>, sqlx::Error> {
    let rows = rows_for_monitors(
        db,
        "SELECT monitor_id, status, COUNT(*) AS n FROM check_results WHERE checked_at >=",
        "GROUP BY monitor_id, status",
        since,
        monitor_ids,
    )
    .await?;
    rows.iter()
        .map(|row| {
            Ok(StatusCount {
                monitor_id: parse_id(row, "monitor_id")?,
                status: parse_status(&row.try_get::<String, _>("status")?)?,
                total: row.try_get("n")?,
            })
        })
        .collect()
}

pub async fn prune(db: &Database, older_than: i64) -> Result<(), sqlx::Error> {
    sqlx::query("DELETE FROM check_results WHERE checked_at < $1")
        .bind(older_than)
        .execute(db.pool())
        .await?;
    sqlx::query("DELETE FROM notification_deliveries WHERE created_at < $1")
        .bind(older_than)
        .execute(db.pool())
        .await?;
    Ok(())
}

const PAGE_COLUMNS: &str =
    "id, project_id, title, description, slug, published, homepage_url, created_at, updated_at";

pub async fn list_pages(
    db: &Database,
    workspace_id: Id,
    projects: &Projects,
) -> Result<Vec<Page>, sqlx::Error> {
    let sql = format!(
        "SELECT {PAGE_COLUMNS} FROM status_pages WHERE {} ORDER BY lower(title)",
        in_scope("project_id", 1, projects)
    );
    let rows = bind_scope(sqlx::query(&sql), workspace_id, projects)
        .fetch_all(db.pool())
        .await?;
    rows.iter().map(map_page).collect()
}

pub async fn workspace_page(
    db: &Database,
    workspace_id: Id,
    id: Id,
) -> Result<Option<Page>, sqlx::Error> {
    let sql = format!(
        "SELECT {PAGE_COLUMNS} FROM status_pages WHERE id = $1 AND {}",
        in_scope("project_id", 2, &Projects::All)
    );
    let row = sqlx::query(&sql)
        .bind(id.to_string())
        .bind(workspace_id.to_string())
        .fetch_optional(db.pool())
        .await?;
    row.as_ref().map(map_page).transpose()
}

/// Status pages in `projects` that show this monitor as a component. A page
/// can sit in another project than the monitor.
pub async fn pages_for_monitor(
    db: &Database,
    workspace_id: Id,
    projects: &Projects,
    monitor_id: Id,
) -> Result<Vec<Page>, sqlx::Error> {
    let sql = format!(
        "SELECT {PAGE_COLUMNS} FROM status_pages \
         WHERE id IN (SELECT page_id FROM page_components WHERE monitor_id = $1) AND {} \
         ORDER BY lower(title)",
        in_scope("project_id", 2, projects)
    );
    let rows = bind_scope(
        sqlx::query(&sql).bind(monitor_id.to_string()),
        workspace_id,
        projects,
    )
    .fetch_all(db.pool())
    .await?;
    rows.iter().map(map_page).collect()
}

/// The newest unresolved incident in `projects` linked to this monitor, auto or manual.
pub async fn open_incident_for_monitor(
    db: &Database,
    workspace_id: Id,
    projects: &Projects,
    monitor_id: Id,
) -> Result<Option<Id>, sqlx::Error> {
    let sql = format!(
        "SELECT id FROM incidents WHERE monitor_id = $1 AND status != 'resolved' AND {} \
         ORDER BY started_at DESC LIMIT 1",
        in_scope("project_id", 2, projects)
    );
    let row = bind_scope(
        sqlx::query(&sql).bind(monitor_id.to_string()),
        workspace_id,
        projects,
    )
    .fetch_optional(db.pool())
    .await?;
    row.map(|row| parse_id(&row, "id")).transpose()
}

/// The newest incidents in `projects` linked to this monitor, auto or manual.
pub async fn incidents_for_monitor(
    db: &Database,
    workspace_id: Id,
    projects: &Projects,
    monitor_id: Id,
    limit: i64,
) -> Result<Vec<Incident>, sqlx::Error> {
    let sql = format!(
        "{} ORDER BY started_at DESC, id LIMIT ${}",
        incident_select(&format!(
            "monitor_id = $1 AND {}",
            in_scope("project_id", 2, projects)
        )),
        3 + projects.params()
    );
    let rows = bind_scope(
        sqlx::query(&sql).bind(monitor_id.to_string()),
        workspace_id,
        projects,
    )
    .bind(limit)
    .fetch_all(db.pool())
    .await?;
    rows.iter().map(map_incident).collect()
}

/// Slugs are global because they route public traffic.
pub async fn page_by_slug(db: &Database, slug: &str) -> Result<Option<Page>, sqlx::Error> {
    let row = sqlx::query(&format!(
        "SELECT {PAGE_COLUMNS} FROM status_pages WHERE slug = $1"
    ))
    .bind(slug)
    .fetch_optional(db.pool())
    .await?;
    row.as_ref().map(map_page).transpose()
}

pub async fn insert_page(db: &Database, page: &Page) -> Result<(), sqlx::Error> {
    sqlx::query(
        "INSERT INTO status_pages (id, project_id, title, description, slug, published, homepage_url, created_at, updated_at) \
         VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)",
    )
    .bind(page.id.to_string())
    .bind(page.project_id.to_string())
    .bind(&page.title)
    .bind(&page.description)
    .bind(&page.slug)
    .bind(bit(page.published))
    .bind(&page.homepage_url)
    .bind(page.created_at.as_millis())
    .bind(page.updated_at.as_millis())
    .execute(db.pool())
    .await?;
    Ok(())
}

pub async fn update_page(db: &Database, page: &Page) -> Result<(), sqlx::Error> {
    sqlx::query(
        "UPDATE status_pages SET title = $1, description = $2, slug = $3, published = $4, \
         homepage_url = $5, updated_at = $6 WHERE id = $7",
    )
    .bind(&page.title)
    .bind(&page.description)
    .bind(&page.slug)
    .bind(bit(page.published))
    .bind(&page.homepage_url)
    .bind(page.updated_at.as_millis())
    .bind(page.id.to_string())
    .execute(db.pool())
    .await?;
    Ok(())
}

pub async fn delete_page(db: &Database, workspace_id: Id, id: Id) -> Result<bool, sqlx::Error> {
    let sql = format!(
        "DELETE FROM status_pages WHERE id = $1 AND {}",
        in_scope("project_id", 2, &Projects::All)
    );
    let result = sqlx::query(&sql)
        .bind(id.to_string())
        .bind(workspace_id.to_string())
        .execute(db.pool())
        .await?;
    Ok(result.rows_affected() > 0)
}

pub async fn components(db: &Database, page_id: Id) -> Result<Vec<Component>, sqlx::Error> {
    let rows = sqlx::query(
        "SELECT id, page_id, monitor_id, name, description, position FROM page_components \
         WHERE page_id = $1 ORDER BY position, name",
    )
    .bind(page_id.to_string())
    .fetch_all(db.pool())
    .await?;
    rows.iter()
        .map(|row| {
            Ok(Component {
                id: parse_id(row, "id")?,
                page_id: parse_id(row, "page_id")?,
                monitor_id: parse_id(row, "monitor_id")?,
                name: row.try_get("name")?,
                description: row.try_get("description")?,
                position: row.try_get("position")?,
            })
        })
        .collect()
}

pub async fn replace_components(
    db: &Database,
    page_id: Id,
    monitors: &[(Id, String)],
    now: TimestampMillis,
) -> Result<(), sqlx::Error> {
    let mut tx = db.begin().await?;
    sqlx::query("DELETE FROM page_components WHERE page_id = $1")
        .bind(page_id.to_string())
        .execute(tx.deref_mut())
        .await?;
    for (position, (monitor_id, name)) in monitors.iter().enumerate() {
        sqlx::query(
            "INSERT INTO page_components (id, page_id, monitor_id, name, description, position, created_at) \
             VALUES ($1, $2, $3, $4, '', $5, $6)",
        )
        .bind(Id::new().to_string())
        .bind(page_id.to_string())
        .bind(monitor_id.to_string())
        .bind(name)
        .bind(position as i64)
        .bind(now.as_millis())
        .execute(tx.deref_mut())
        .await?;
    }
    tx.commit().await?;
    Ok(())
}

#[derive(Clone, Copy, Debug, Default)]
pub enum IncidentStatusFilter {
    #[default]
    Any,
    Unresolved,
    Is(IncidentStatus),
}

#[derive(Debug, Default)]
pub struct IncidentFilter {
    pub projects: Projects,
    pub status: IncidentStatusFilter,
    pub impact: Option<IncidentImpact>,
    /// Matched against the title, case-insensitively.
    pub search: String,
}

/// Newest first, ordered by `(started_at, id)` so `after` resumes exactly
/// where the previous page stopped. Returns at most `limit` rows.
pub async fn list_incidents(
    db: &Database,
    workspace_id: Id,
    filter: &IncidentFilter,
    after: Option<(i64, &str)>,
    limit: i64,
) -> Result<Vec<Incident>, sqlx::Error> {
    let mut clauses = vec![in_scope("project_id", 1, &filter.projects)];
    let mut next = 2 + filter.projects.params();
    let mut param = || {
        next += 1;
        next - 1
    };
    let status = match filter.status {
        IncidentStatusFilter::Any => None,
        IncidentStatusFilter::Unresolved => {
            clauses.push("status != 'resolved'".to_owned());
            None
        }
        IncidentStatusFilter::Is(status) => {
            clauses.push(format!("status = ${}", param()));
            Some(status)
        }
    };
    if filter.impact.is_some() {
        clauses.push(format!("impact = ${}", param()));
    }
    let search = filter.search.trim();
    if !search.is_empty() {
        clauses.push(format!("lower(title) LIKE ${} ESCAPE '\\'", param()));
    }
    if after.is_some() {
        clauses.push(keyset_before("started_at", param(), param()));
    }
    let sql = format!(
        "{} ORDER BY started_at DESC, id DESC LIMIT ${}",
        incident_select(&clauses.join(" AND ")),
        param()
    );
    let mut query = bind_scope(sqlx::query(&sql), workspace_id, &filter.projects);
    if let Some(status) = status {
        query = query.bind(status.as_str());
    }
    if let Some(impact) = filter.impact {
        query = query.bind(impact.as_str());
    }
    if !search.is_empty() {
        query = query.bind(like_pattern(search));
    }
    if let Some((key, id)) = after {
        query = query.bind(key).bind(id.to_owned());
    }
    let rows = query.bind(limit).fetch_all(db.pool()).await?;
    rows.iter().map(map_incident).collect()
}

/// Rows after `(key, id)` in `key DESC, id DESC` order. `$key` and `$id` are
/// bound to the cursor's values.
fn keyset_before(column: &str, key: usize, id: usize) -> String {
    format!("({column} < ${key} OR ({column} = ${key} AND id < ${id}))")
}

/// A `LIKE` pattern that matches `search` literally, for `ESCAPE '\\'`.
fn like_pattern(search: &str) -> String {
    let mut escaped = String::from("%");
    for ch in search.chars() {
        if matches!(ch, '\\' | '%' | '_') {
            escaped.push('\\');
        }
        escaped.push(ch.to_ascii_lowercase());
    }
    escaped.push('%');
    escaped
}

pub async fn workspace_incident(
    db: &Database,
    workspace_id: Id,
    id: Id,
) -> Result<Option<Incident>, sqlx::Error> {
    let sql = incident_select(&format!(
        "id = $1 AND {}",
        in_scope("project_id", 2, &Projects::All)
    ));
    let row = sqlx::query(&sql)
        .bind(id.to_string())
        .bind(workspace_id.to_string())
        .fetch_optional(db.pool())
        .await?;
    row.as_ref().map(map_incident).transpose()
}

pub async fn edit_incident(
    db: &Database,
    workspace_id: Id,
    id: Id,
    title: &str,
    impact: IncidentImpact,
    now: TimestampMillis,
) -> Result<bool, sqlx::Error> {
    let sql = format!(
        "UPDATE incidents SET title = $1, impact = $2, updated_at = $3 WHERE id = $4 AND {}",
        in_scope("project_id", 5, &Projects::All)
    );
    let result = sqlx::query(&sql)
        .bind(title)
        .bind(impact.as_str())
        .bind(now.as_millis())
        .bind(id.to_string())
        .bind(workspace_id.to_string())
        .execute(db.pool())
        .await?;
    Ok(result.rows_affected() > 0)
}

/// The caller checks that `incident_id` is in its workspace.
pub async fn edit_update(
    db: &Database,
    incident_id: Id,
    update_id: Id,
    message: &str,
    now: TimestampMillis,
) -> Result<bool, sqlx::Error> {
    let mut tx = db.begin().await?;
    let result =
        sqlx::query("UPDATE incident_updates SET message = $1 WHERE id = $2 AND incident_id = $3")
            .bind(message)
            .bind(update_id.to_string())
            .bind(incident_id.to_string())
            .execute(tx.deref_mut())
            .await?;
    if result.rows_affected() == 0 {
        return Ok(false);
    }
    sqlx::query("UPDATE incidents SET updated_at = $1 WHERE id = $2")
        .bind(now.as_millis())
        .bind(incident_id.to_string())
        .execute(tx.deref_mut())
        .await?;
    tx.commit().await?;
    Ok(true)
}

pub async fn delete_incident(db: &Database, workspace_id: Id, id: Id) -> Result<bool, sqlx::Error> {
    let sql = format!(
        "DELETE FROM incidents WHERE id = $1 AND {}",
        in_scope("project_id", 2, &Projects::All)
    );
    let result = sqlx::query(&sql)
        .bind(id.to_string())
        .bind(workspace_id.to_string())
        .execute(db.pool())
        .await?;
    Ok(result.rows_affected() > 0)
}

const PAGE_INCIDENTS: &str = "(page_id = $1 OR monitor_id IN \
     (SELECT monitor_id FROM page_components WHERE page_id = $1))";

/// A status page's incident history, newest first, in keyset pages.
pub async fn incidents_for_page(
    db: &Database,
    page_id: Id,
    after: Option<(i64, &str)>,
    limit: i64,
) -> Result<Vec<Incident>, sqlx::Error> {
    let sql = match after {
        Some(_) => format!(
            "{} AND {} ORDER BY started_at DESC, id DESC LIMIT $4",
            incident_select(PAGE_INCIDENTS),
            keyset_before("started_at", 2, 3)
        ),
        None => format!(
            "{} ORDER BY started_at DESC, id DESC LIMIT $2",
            incident_select(PAGE_INCIDENTS)
        ),
    };
    let mut query = sqlx::query(&sql).bind(page_id.to_string());
    if let Some((key, id)) = after {
        query = query.bind(key).bind(id.to_owned());
    }
    let rows = query.bind(limit).fetch_all(db.pool()).await?;
    rows.iter().map(map_incident).collect()
}

/// Every unresolved incident of a status page, however old, for its banner.
pub async fn open_incidents_for_page(
    db: &Database,
    page_id: Id,
) -> Result<Vec<Incident>, sqlx::Error> {
    let sql = format!(
        "{} AND status != 'resolved' ORDER BY started_at DESC, id DESC",
        incident_select(PAGE_INCIDENTS)
    );
    let rows = sqlx::query(&sql)
        .bind(page_id.to_string())
        .fetch_all(db.pool())
        .await?;
    rows.iter().map(map_incident).collect()
}

pub async fn updates_for(
    db: &Database,
    incident_ids: &[Id],
) -> Result<Vec<IncidentUpdate>, sqlx::Error> {
    if incident_ids.is_empty() {
        return Ok(Vec::new());
    }
    let placeholders = (1..=incident_ids.len())
        .map(|index| format!("${index}"))
        .collect::<Vec<_>>()
        .join(", ");
    let sql = format!(
        "SELECT id, incident_id, status, message, created_at FROM incident_updates \
         WHERE incident_id IN ({placeholders}) ORDER BY created_at"
    );
    let mut query = sqlx::query(&sql);
    for id in incident_ids {
        query = query.bind(id.to_string());
    }
    let rows = query.fetch_all(db.pool()).await?;
    rows.iter()
        .map(|row| {
            Ok(IncidentUpdate {
                id: parse_id(row, "id")?,
                incident_id: parse_id(row, "incident_id")?,
                status: parse_incident_status(&row.try_get::<String, _>("status")?)?,
                message: row.try_get("message")?,
                created_at: millis(row, "created_at")?,
            })
        })
        .collect()
}

pub async fn insert_incident(
    tx: &mut Transaction<'_, Any>,
    incident: &Incident,
    update: &IncidentUpdate,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "INSERT INTO incidents (id, project_id, page_id, monitor_id, title, status, impact, auto, started_at, resolved_at, created_at, updated_at) \
         VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)",
    )
    .bind(incident.id.to_string())
    .bind(incident.project_id.to_string())
    .bind(incident.page_id.map(|id| id.to_string()))
    .bind(incident.monitor_id.map(|id| id.to_string()))
    .bind(&incident.title)
    .bind(incident.status.as_str())
    .bind(incident.impact.as_str())
    .bind(bit(incident.auto))
    .bind(incident.started_at.as_millis())
    .bind(incident.resolved_at.map(TimestampMillis::as_millis))
    .bind(incident.created_at.as_millis())
    .bind(incident.updated_at.as_millis())
    .execute(tx.deref_mut())
    .await?;
    insert_update(tx, update).await
}

pub async fn insert_update(
    tx: &mut Transaction<'_, Any>,
    update: &IncidentUpdate,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "INSERT INTO incident_updates (id, incident_id, status, message, created_at) VALUES ($1, $2, $3, $4, $5)",
    )
    .bind(update.id.to_string())
    .bind(update.incident_id.to_string())
    .bind(update.status.as_str())
    .bind(&update.message)
    .bind(update.created_at.as_millis())
    .execute(tx.deref_mut())
    .await?;
    Ok(())
}

pub async fn apply_incident_status(
    tx: &mut Transaction<'_, Any>,
    id: Id,
    status: IncidentStatus,
    resolved_at: Option<i64>,
    now: i64,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "UPDATE incidents SET status = $1, resolved_at = $2, updated_at = $3 WHERE id = $4",
    )
    .bind(status.as_str())
    .bind(resolved_at)
    .bind(now)
    .bind(id.to_string())
    .execute(tx.deref_mut())
    .await?;
    Ok(())
}

pub async fn list_maintenances(
    db: &Database,
    workspace_id: Id,
    projects: &Projects,
) -> Result<Vec<Maintenance>, sqlx::Error> {
    let sql = format!(
        "SELECT id, project_id, page_id, title, message, starts_at, ends_at, created_at FROM maintenances \
         WHERE {} ORDER BY starts_at DESC",
        in_scope("project_id", 1, projects)
    );
    let rows = bind_scope(sqlx::query(&sql), workspace_id, projects)
        .fetch_all(db.pool())
        .await?;
    let mut maintenances = Vec::new();
    for row in &rows {
        maintenances.push(map_maintenance(db, row).await?);
    }
    Ok(maintenances)
}

pub async fn maintenances_for_page(
    db: &Database,
    page_id: Id,
) -> Result<Vec<Maintenance>, sqlx::Error> {
    let rows = sqlx::query(
        "SELECT id, project_id, page_id, title, message, starts_at, ends_at, created_at FROM maintenances \
         WHERE page_id = $1 ORDER BY starts_at DESC LIMIT 20",
    )
    .bind(page_id.to_string())
    .fetch_all(db.pool())
    .await?;
    let mut maintenances = Vec::new();
    for row in &rows {
        maintenances.push(map_maintenance(db, row).await?);
    }
    Ok(maintenances)
}

pub async fn insert_maintenance(
    db: &Database,
    maintenance: &Maintenance,
) -> Result<(), sqlx::Error> {
    let mut tx = db.begin().await?;
    sqlx::query(
        "INSERT INTO maintenances (id, project_id, page_id, title, message, starts_at, ends_at, created_at, updated_at) \
         VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)",
    )
    .bind(maintenance.id.to_string())
    .bind(maintenance.project_id.to_string())
    .bind(maintenance.page_id.map(|id| id.to_string()))
    .bind(&maintenance.title)
    .bind(&maintenance.message)
    .bind(maintenance.starts_at.as_millis())
    .bind(maintenance.ends_at.as_millis())
    .bind(maintenance.created_at.as_millis())
    .execute(tx.deref_mut())
    .await?;
    for monitor_id in &maintenance.monitor_ids {
        sqlx::query(
            "INSERT INTO maintenance_monitors (maintenance_id, monitor_id) VALUES ($1, $2)",
        )
        .bind(maintenance.id.to_string())
        .bind(monitor_id.to_string())
        .execute(tx.deref_mut())
        .await?;
    }
    tx.commit().await?;
    Ok(())
}

pub async fn workspace_maintenance(
    db: &Database,
    workspace_id: Id,
    id: Id,
) -> Result<Option<Maintenance>, sqlx::Error> {
    let sql = format!(
        "SELECT id, project_id, page_id, title, message, starts_at, ends_at, created_at FROM maintenances \
         WHERE id = $1 AND {}",
        in_scope("project_id", 2, &Projects::All)
    );
    let row = sqlx::query(&sql)
        .bind(id.to_string())
        .bind(workspace_id.to_string())
        .fetch_optional(db.pool())
        .await?;
    match row {
        Some(row) => Ok(Some(map_maintenance(db, &row).await?)),
        None => Ok(None),
    }
}

pub async fn update_maintenance(
    db: &Database,
    maintenance: &Maintenance,
    now: TimestampMillis,
) -> Result<(), sqlx::Error> {
    let mut tx = db.begin().await?;
    sqlx::query(
        "UPDATE maintenances SET page_id = $1, title = $2, message = $3, starts_at = $4, ends_at = $5, updated_at = $6 \
         WHERE id = $7",
    )
    .bind(maintenance.page_id.map(|id| id.to_string()))
    .bind(&maintenance.title)
    .bind(&maintenance.message)
    .bind(maintenance.starts_at.as_millis())
    .bind(maintenance.ends_at.as_millis())
    .bind(now.as_millis())
    .bind(maintenance.id.to_string())
    .execute(tx.deref_mut())
    .await?;
    sqlx::query("DELETE FROM maintenance_monitors WHERE maintenance_id = $1")
        .bind(maintenance.id.to_string())
        .execute(tx.deref_mut())
        .await?;
    for monitor_id in &maintenance.monitor_ids {
        sqlx::query(
            "INSERT INTO maintenance_monitors (maintenance_id, monitor_id) VALUES ($1, $2)",
        )
        .bind(maintenance.id.to_string())
        .bind(monitor_id.to_string())
        .execute(tx.deref_mut())
        .await?;
    }
    tx.commit().await?;
    Ok(())
}

pub async fn delete_maintenance(
    db: &Database,
    workspace_id: Id,
    id: Id,
) -> Result<bool, sqlx::Error> {
    let sql = format!(
        "DELETE FROM maintenances WHERE id = $1 AND {}",
        in_scope("project_id", 2, &Projects::All)
    );
    let result = sqlx::query(&sql)
        .bind(id.to_string())
        .bind(workspace_id.to_string())
        .execute(db.pool())
        .await?;
    Ok(result.rows_affected() > 0)
}

/// True for monitor `m` when a maintenance window covers the time bound at `$2`.
const IN_MAINTENANCE: &str = "\
EXISTS (SELECT 1 FROM maintenances w WHERE w.starts_at <= $2 AND w.ends_at >= $2 AND ( \
    EXISTS (SELECT 1 FROM maintenance_monitors mm WHERE mm.maintenance_id = w.id AND mm.monitor_id = m.id) \
    OR ( \
        NOT EXISTS (SELECT 1 FROM maintenance_monitors mm WHERE mm.maintenance_id = w.id) \
        AND w.page_id IS NOT NULL \
        AND EXISTS (SELECT 1 FROM page_components pc WHERE pc.page_id = w.page_id AND pc.monitor_id = m.id) \
    ) \
))";

pub async fn in_maintenance(db: &Database, monitor_id: Id, now: i64) -> Result<bool, sqlx::Error> {
    let row = sqlx::query(&format!(
        "SELECT COUNT(*) AS n FROM monitors m WHERE m.id = $1 AND {IN_MAINTENANCE}"
    ))
    .bind(monitor_id.to_string())
    .bind(now)
    .fetch_one(db.pool())
    .await?;
    let count: i64 = row.try_get("n")?;
    Ok(count > 0)
}

const CHANNEL_COLUMNS: &str = "n.id, n.workspace_id, n.name, n.provider, n.config_json, n.enabled, n.error_issues, n.created_at";

/// Channel configs hold webhook URLs and signing secrets, which are
/// credentials, so the column is sealed per channel id.
fn channel_aad(id: Id) -> String {
    format!("notifications.config_json:{id}")
}

fn seal_channel_config(key: &AppKey, channel: &Channel) -> Result<String, sqlx::Error> {
    let config = channel.config.as_ref().ok_or_else(|| {
        sqlx::Error::Protocol("an unreadable channel config cannot be saved".into())
    })?;
    Ok(crate::secret_box::seal(
        key,
        channel_aad(channel.id).as_bytes(),
        &config.to_string(),
    ))
}

pub async fn list_channels(
    db: &Database,
    key: &AppKey,
    workspace_id: Id,
) -> Result<Vec<Channel>, sqlx::Error> {
    let rows = sqlx::query(&format!(
        "SELECT {CHANNEL_COLUMNS} FROM notifications n WHERE n.workspace_id = $1 ORDER BY lower(n.name)"
    ))
    .bind(workspace_id.to_string())
    .fetch_all(db.pool())
    .await?;
    rows.iter().map(|row| map_channel(row, key)).collect()
}

pub async fn workspace_channel(
    db: &Database,
    key: &AppKey,
    workspace_id: Id,
    id: Id,
) -> Result<Option<Channel>, sqlx::Error> {
    let row = sqlx::query(&format!(
        "SELECT {CHANNEL_COLUMNS} FROM notifications n WHERE n.id = $1 AND n.workspace_id = $2"
    ))
    .bind(id.to_string())
    .bind(workspace_id.to_string())
    .fetch_optional(db.pool())
    .await?;
    row.as_ref().map(|row| map_channel(row, key)).transpose()
}

pub async fn channel_monitors(db: &Database, id: Id) -> Result<Vec<Id>, sqlx::Error> {
    let rows =
        sqlx::query("SELECT monitor_id FROM notification_monitors WHERE notification_id = $1")
            .bind(id.to_string())
            .fetch_all(db.pool())
            .await?;
    rows.iter().map(|row| parse_id(row, "monitor_id")).collect()
}

pub async fn insert_channel(
    db: &Database,
    key: &AppKey,
    channel: &Channel,
    monitor_ids: &[Id],
) -> Result<(), sqlx::Error> {
    let mut tx = db.begin().await?;
    sqlx::query(
        "INSERT INTO notifications (id, workspace_id, name, provider, config_json, enabled, error_issues, created_at, updated_at) \
         VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)",
    )
    .bind(channel.id.to_string())
    .bind(channel.workspace_id.to_string())
    .bind(&channel.name)
    .bind(&channel.provider)
    .bind(seal_channel_config(key, channel)?)
    .bind(bit(channel.enabled))
    .bind(bit(channel.error_issues))
    .bind(channel.created_at.as_millis())
    .execute(tx.deref_mut())
    .await?;
    link_channel_monitors(&mut tx, channel.id, monitor_ids).await?;
    tx.commit().await?;
    Ok(())
}

pub async fn update_channel(
    db: &Database,
    key: &AppKey,
    channel: &Channel,
    monitor_ids: &[Id],
    now: TimestampMillis,
) -> Result<(), sqlx::Error> {
    let mut tx = db.begin().await?;
    sqlx::query(
        "UPDATE notifications SET name = $1, provider = $2, config_json = $3, enabled = $4, error_issues = $5, updated_at = $6 WHERE id = $7",
    )
    .bind(&channel.name)
    .bind(&channel.provider)
    .bind(seal_channel_config(key, channel)?)
    .bind(bit(channel.enabled))
    .bind(bit(channel.error_issues))
    .bind(now.as_millis())
    .bind(channel.id.to_string())
    .execute(tx.deref_mut())
    .await?;
    sqlx::query("DELETE FROM notification_monitors WHERE notification_id = $1")
        .bind(channel.id.to_string())
        .execute(tx.deref_mut())
        .await?;
    link_channel_monitors(&mut tx, channel.id, monitor_ids).await?;
    tx.commit().await?;
    Ok(())
}

pub async fn delete_channel(db: &Database, workspace_id: Id, id: Id) -> Result<bool, sqlx::Error> {
    let result = sqlx::query("DELETE FROM notifications WHERE id = $1 AND workspace_id = $2")
        .bind(id.to_string())
        .bind(workspace_id.to_string())
        .execute(db.pool())
        .await?;
    Ok(result.rows_affected() > 0)
}

/// The enabled channels of the project's workspace that want events about
/// `monitor_id`: those linked to it, and those linked to no monitor.
pub async fn channels_for_monitor(
    db: &Database,
    key: &AppKey,
    project_id: Id,
    monitor_id: Option<Id>,
) -> Result<Vec<Channel>, sqlx::Error> {
    let sql = format!(
        "SELECT {CHANNEL_COLUMNS} FROM notifications n \
         WHERE n.enabled = 1 \
         AND n.workspace_id = (SELECT workspace_id FROM projects WHERE id = $1) \
         AND ( \
            NOT EXISTS (SELECT 1 FROM notification_monitors nm WHERE nm.notification_id = n.id) \
            OR EXISTS (SELECT 1 FROM notification_monitors nm WHERE nm.notification_id = n.id AND nm.monitor_id = $2) \
         )"
    );
    let rows = sqlx::query(&sql)
        .bind(project_id.to_string())
        .bind(monitor_id.map(|id| id.to_string()).unwrap_or_default())
        .fetch_all(db.pool())
        .await?;
    rows.iter().map(|row| map_channel(row, key)).collect()
}

/// The enabled channels of the project's workspace that take error-tracking
/// issues. Monitor links do not narrow them.
pub async fn channels_for_issues(
    db: &Database,
    key: &AppKey,
    project_id: Id,
) -> Result<Vec<Channel>, sqlx::Error> {
    let sql = format!(
        "SELECT {CHANNEL_COLUMNS} FROM notifications n \
         WHERE n.enabled = 1 AND n.error_issues = 1 \
         AND n.workspace_id = (SELECT workspace_id FROM projects WHERE id = $1)"
    );
    let rows = sqlx::query(&sql)
        .bind(project_id.to_string())
        .fetch_all(db.pool())
        .await?;
    rows.iter().map(|row| map_channel(row, key)).collect()
}

pub async fn channel(db: &Database, key: &AppKey, id: Id) -> Result<Option<Channel>, sqlx::Error> {
    let row = sqlx::query(&format!(
        "SELECT {CHANNEL_COLUMNS} FROM notifications n WHERE n.id = $1"
    ))
    .bind(id.to_string())
    .fetch_optional(db.pool())
    .await?;
    row.as_ref().map(|row| map_channel(row, key)).transpose()
}

/// The project's name and workspace.
pub async fn project_label(db: &Database, id: Id) -> Result<Option<(String, Id)>, sqlx::Error> {
    let row = sqlx::query("SELECT name, workspace_id FROM projects WHERE id = $1")
        .bind(id.to_string())
        .fetch_optional(db.pool())
        .await?;
    row.map(|row| Ok((row.try_get("name")?, parse_id(&row, "workspace_id")?)))
        .transpose()
}

/// Records a delivery as pending and claimed by its first attempt until
/// `lease_until`. A crash before [`settle_delivery`] leaves it for a retry.
pub async fn insert_pending_delivery(
    db: &Database,
    id: Id,
    notification_id: Id,
    monitor_id: Option<Id>,
    incident_id: Option<Id>,
    event: &str,
    payload_json: &str,
    now: TimestampMillis,
    lease_until: TimestampMillis,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "INSERT INTO notification_deliveries \
            (id, notification_id, monitor_id, incident_id, event, status, created_at, attempts, next_attempt_at, payload_json) \
         VALUES ($1, $2, $3, $4, $5, 'pending', $6, 1, $7, $8)",
    )
    .bind(id.to_string())
    .bind(notification_id.to_string())
    .bind(monitor_id.map(|id| id.to_string()))
    .bind(incident_id.map(|id| id.to_string()))
    .bind(event)
    .bind(now.as_millis())
    .bind(lease_until.as_millis())
    .bind(payload_json)
    .execute(db.pool())
    .await?;
    Ok(())
}

/// `next_attempt_at` keeps the delivery pending. Without it the delivery is
/// final and its payload is dropped.
pub async fn settle_delivery(
    db: &Database,
    id: Id,
    status: &str,
    error: Option<&str>,
    next_attempt_at: Option<TimestampMillis>,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "UPDATE notification_deliveries SET status = $1, error = $2, next_attempt_at = $3, \
            payload_json = CASE WHEN $1 = 'pending' THEN payload_json ELSE NULL END \
         WHERE id = $4",
    )
    .bind(status)
    .bind(error)
    .bind(next_attempt_at.map(TimestampMillis::as_millis))
    .bind(id.to_string())
    .execute(db.pool())
    .await?;
    Ok(())
}

pub async fn due_deliveries(
    db: &Database,
    now: i64,
    limit: i64,
) -> Result<Vec<DueDelivery>, sqlx::Error> {
    let rows = sqlx::query(
        "SELECT id, notification_id, attempts, next_attempt_at, payload_json FROM notification_deliveries \
         WHERE status = 'pending' AND next_attempt_at <= $1 AND payload_json IS NOT NULL \
         ORDER BY next_attempt_at LIMIT $2",
    )
    .bind(now)
    .bind(limit)
    .fetch_all(db.pool())
    .await?;
    rows.iter()
        .map(|row| {
            Ok(DueDelivery {
                id: parse_id(row, "id")?,
                notification_id: parse_id(row, "notification_id")?,
                attempts: row.try_get("attempts")?,
                next_attempt_at: row.try_get("next_attempt_at")?,
                payload_json: row.try_get("payload_json")?,
            })
        })
        .collect()
}

/// Takes a due delivery for one attempt. False when another worker took it first.
pub async fn claim_delivery(
    db: &Database,
    id: Id,
    due_at: i64,
    lease_until: i64,
) -> Result<bool, sqlx::Error> {
    let result = sqlx::query(
        "UPDATE notification_deliveries SET attempts = attempts + 1, next_attempt_at = $1 \
         WHERE id = $2 AND status = 'pending' AND next_attempt_at = $3",
    )
    .bind(lease_until)
    .bind(id.to_string())
    .bind(due_at)
    .execute(db.pool())
    .await?;
    Ok(result.rows_affected() == 1)
}

pub async fn recent_deliveries(
    db: &Database,
    notification_id: Id,
) -> Result<Vec<Delivery>, sqlx::Error> {
    let rows = sqlx::query(
        "SELECT id, notification_id, event, status, error, attempts, next_attempt_at, created_at \
         FROM notification_deliveries WHERE notification_id = $1 ORDER BY created_at DESC LIMIT 8",
    )
    .bind(notification_id.to_string())
    .fetch_all(db.pool())
    .await?;
    rows.iter()
        .map(|row| {
            Ok(Delivery {
                id: parse_id(row, "id")?,
                notification_id: parse_id(row, "notification_id")?,
                event: row.try_get("event")?,
                status: row.try_get("status")?,
                error: row.try_get("error")?,
                attempts: row.try_get("attempts")?,
                next_attempt_at: row
                    .try_get::<Option<i64>, _>("next_attempt_at")?
                    .map(TimestampMillis::from_millis),
                created_at: millis(row, "created_at")?,
            })
        })
        .collect()
}

pub async fn insert_audit(
    db: &Database,
    actor_id: Option<Id>,
    action: &str,
    resource_type: &str,
    resource_id: Option<&str>,
    now: TimestampMillis,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "INSERT INTO audit_events (id, actor_id, action, resource_type, resource_id, metadata_json, occurred_at) \
         VALUES ($1, $2, $3, $4, $5, '{}', $6)",
    )
    .bind(Id::new().to_string())
    .bind(actor_id.map(|id| id.to_string()))
    .bind(action)
    .bind(resource_type)
    .bind(resource_id)
    .bind(now.as_millis())
    .execute(db.pool())
    .await?;
    Ok(())
}

pub async fn recent_audit(
    db: &Database,
    workspace_id: Id,
    limit: i64,
) -> Result<Vec<Audit>, sqlx::Error> {
    let rows = sqlx::query(
        "SELECT id, actor_id, action, resource_type, resource_id, occurred_at FROM audit_events \
         WHERE workspace_id = $1 ORDER BY occurred_at DESC LIMIT $2",
    )
    .bind(workspace_id.to_string())
    .bind(limit)
    .fetch_all(db.pool())
    .await?;
    rows.iter()
        .map(|row| {
            Ok(Audit {
                id: parse_id(row, "id")?,
                actor_id: optional_id(row, "actor_id")?,
                action: row.try_get("action")?,
                resource_type: row.try_get("resource_type")?,
                resource_id: row.try_get("resource_id")?,
                occurred_at: millis(row, "occurred_at")?,
            })
        })
        .collect()
}

pub async fn try_scheduler_lock(db: &Database, owner: &str, now: i64) -> Result<bool, sqlx::Error> {
    let expires = now + 30_000;
    let row = sqlx::query(
        "INSERT INTO scheduler_lock (id, owner, expires_at) VALUES (1, $1, $2) \
         ON CONFLICT (id) DO UPDATE SET owner = EXCLUDED.owner, expires_at = EXCLUDED.expires_at \
         WHERE scheduler_lock.expires_at < $3 OR scheduler_lock.owner = $1 \
         RETURNING owner",
    )
    .bind(owner)
    .bind(expires)
    .bind(now)
    .fetch_optional(db.pool())
    .await?;
    Ok(row.is_some())
}

async fn link_channel_monitors(
    tx: &mut Transaction<'_, Any>,
    channel_id: Id,
    monitor_ids: &[Id],
) -> Result<(), sqlx::Error> {
    for monitor_id in monitor_ids {
        sqlx::query(
            "INSERT INTO notification_monitors (notification_id, monitor_id) VALUES ($1, $2)",
        )
        .bind(channel_id.to_string())
        .bind(monitor_id.to_string())
        .execute(tx.deref_mut())
        .await?;
    }
    Ok(())
}

fn incident_select(filter: &str) -> String {
    format!(
        "SELECT id, project_id, page_id, monitor_id, title, status, impact, auto, started_at, resolved_at, created_at, updated_at \
         FROM incidents WHERE {filter}"
    )
}

async fn map_maintenance(
    db: &Database,
    row: &sqlx::any::AnyRow,
) -> Result<Maintenance, sqlx::Error> {
    let id = parse_id(row, "id")?;
    let links =
        sqlx::query("SELECT monitor_id FROM maintenance_monitors WHERE maintenance_id = $1")
            .bind(id.to_string())
            .fetch_all(db.pool())
            .await?;
    let monitor_ids = links
        .iter()
        .map(|link| parse_id(link, "monitor_id"))
        .collect::<Result<Vec<_>, _>>()?;
    Ok(Maintenance {
        id,
        project_id: parse_id(row, "project_id")?,
        page_id: optional_id(row, "page_id")?,
        title: row.try_get("title")?,
        message: row.try_get("message")?,
        starts_at: millis(row, "starts_at")?,
        ends_at: millis(row, "ends_at")?,
        monitor_ids,
        created_at: millis(row, "created_at")?,
    })
}

fn map_user(row: &sqlx::any::AnyRow) -> Result<User, sqlx::Error> {
    Ok(User {
        id: parse_id(row, "id")?,
        email: row.try_get("email")?,
        display_name: row.try_get("display_name")?,
        installation_admin: row.try_get::<i64, _>("installation_admin")? != 0,
        password_hash: row.try_get("password_hash")?,
        disabled: row.try_get::<Option<i64>, _>("disabled_at")?.is_some(),
        created_at: millis(row, "created_at")?,
    })
}

fn map_monitor(row: &sqlx::any::AnyRow) -> Result<Monitor, sqlx::Error> {
    let job_type = row.try_get::<String, _>("job_type")?;
    let state = row.try_get::<String, _>("state")?;
    Ok(Monitor {
        id: parse_id(row, "id")?,
        project_id: parse_id(row, "project_id")?,
        name: row.try_get("name")?,
        description: row.try_get("description")?,
        job_type: JobType::parse(&job_type)
            .ok_or_else(|| corrupt(format!("job type {job_type}")))?,
        url: row.try_get("url")?,
        method: row.try_get("method")?,
        request: SealedRequest {
            headers_json: row.try_get("headers_json")?,
            body: row.try_get("body")?,
        },
        timeout_ms: row.try_get("timeout_ms")?,
        interval_seconds: row.try_get("interval_seconds")?,
        degraded_after_ms: row.try_get("degraded_after_ms")?,
        expected_status: row.try_get("expected_status")?,
        assertions: parse_json(&row.try_get::<String, _>("assertions_json")?),
        follow_redirects: flag(row.try_get("follow_redirects")?),
        failure_threshold: i32::try_from(row.try_get::<i64, _>("failure_threshold")?).unwrap_or(3),
        active: flag(row.try_get("active")?),
        state: MonitorState::parse(&state).ok_or_else(|| corrupt(format!("state {state}")))?,
        consecutive_failures: i32::try_from(row.try_get::<i64, _>("consecutive_failures")?)
            .unwrap_or(0),
        last_checked_at: optional_millis(row, "last_checked_at")?,
        next_check_at: millis(row, "next_check_at")?,
        created_at: millis(row, "created_at")?,
        updated_at: millis(row, "updated_at")?,
        state_changed_at: millis(row, "state_changed_at")?,
        agent_id: optional_id(row, "agent_id")?,
        check_type: row
            .try_get::<Option<String>, _>("check_type")?
            .map(|value| {
                CheckType::parse(&value).ok_or_else(|| corrupt(format!("check type {value}")))
            })
            .transpose()?,
        agent_lost_at: optional_millis(row, "agent_lost_at")?,
    })
}

fn map_agent(row: &sqlx::any::AnyRow) -> Result<Agent, sqlx::Error> {
    Ok(Agent {
        id: parse_id(row, "id")?,
        project_id: parse_id(row, "project_id")?,
        name: row.try_get("name")?,
        last_seen_at: optional_millis(row, "last_seen_at")?,
        created_at: millis(row, "created_at")?,
        monitor_count: row.try_get("monitor_count")?,
    })
}

fn map_page(row: &sqlx::any::AnyRow) -> Result<Page, sqlx::Error> {
    Ok(Page {
        id: parse_id(row, "id")?,
        project_id: parse_id(row, "project_id")?,
        title: row.try_get("title")?,
        description: row.try_get("description")?,
        slug: row.try_get("slug")?,
        published: flag(row.try_get("published")?),
        homepage_url: row.try_get("homepage_url")?,
        created_at: millis(row, "created_at")?,
        updated_at: millis(row, "updated_at")?,
    })
}

fn map_incident(row: &sqlx::any::AnyRow) -> Result<Incident, sqlx::Error> {
    let status = row.try_get::<String, _>("status")?;
    let impact = row.try_get::<String, _>("impact")?;
    Ok(Incident {
        id: parse_id(row, "id")?,
        project_id: parse_id(row, "project_id")?,
        page_id: optional_id(row, "page_id")?,
        monitor_id: optional_id(row, "monitor_id")?,
        title: row.try_get("title")?,
        status: parse_incident_status(&status)?,
        impact: IncidentImpact::parse(&impact)
            .ok_or_else(|| corrupt(format!("impact {impact}")))?,
        auto: flag(row.try_get("auto")?),
        started_at: millis(row, "started_at")?,
        resolved_at: optional_millis(row, "resolved_at")?,
        created_at: millis(row, "created_at")?,
        updated_at: millis(row, "updated_at")?,
    })
}

fn map_channel(row: &sqlx::any::AnyRow, key: &AppKey) -> Result<Channel, sqlx::Error> {
    let id = parse_id(row, "id")?;
    let stored: String = row.try_get("config_json")?;
    let config = crate::secret_box::open(key, channel_aad(id).as_bytes(), &stored)
        .and_then(|plaintext| serde_json::from_str(&plaintext).ok());
    if config.is_none() {
        tracing::warn!(
            channel = %id,
            "a notification channel config does not open with OWLEE_APP_KEY; an editor must enter it again"
        );
    }
    Ok(Channel {
        id,
        workspace_id: parse_id(row, "workspace_id")?,
        name: row.try_get("name")?,
        provider: row.try_get("provider")?,
        config,
        enabled: flag(row.try_get("enabled")?),
        error_issues: flag(row.try_get("error_issues")?),
        created_at: millis(row, "created_at")?,
    })
}

fn parse_status(value: &str) -> Result<CheckStatus, sqlx::Error> {
    CheckStatus::parse(value).ok_or_else(|| corrupt(format!("check status {value}")))
}

fn parse_incident_status(value: &str) -> Result<IncidentStatus, sqlx::Error> {
    IncidentStatus::parse(value).ok_or_else(|| corrupt(format!("incident status {value}")))
}

pub(crate) fn parse_id(row: &sqlx::any::AnyRow, name: &str) -> Result<Id, sqlx::Error> {
    let value: String = row.try_get(name)?;
    value
        .parse()
        .map_err(|error: ParseIdError| corrupt(error.to_string()))
}

fn optional_id(row: &sqlx::any::AnyRow, name: &str) -> Result<Option<Id>, sqlx::Error> {
    let value: Option<String> = row.try_get(name)?;
    value
        .map(|value| {
            value
                .parse()
                .map_err(|error: ParseIdError| corrupt(error.to_string()))
        })
        .transpose()
}

pub(crate) fn millis(row: &sqlx::any::AnyRow, name: &str) -> Result<TimestampMillis, sqlx::Error> {
    Ok(TimestampMillis::from_millis(row.try_get(name)?))
}

fn optional_millis(
    row: &sqlx::any::AnyRow,
    name: &str,
) -> Result<Option<TimestampMillis>, sqlx::Error> {
    let value: Option<i64> = row.try_get(name)?;
    Ok(value.map(TimestampMillis::from_millis))
}

fn flag(value: i64) -> bool {
    value != 0
}

fn bit(value: bool) -> i64 {
    if value { 1 } else { 0 }
}

fn json<T: serde::Serialize>(value: &T) -> String {
    serde_json::to_string(value).unwrap_or_else(|_| "[]".to_owned())
}

fn parse_json<T: DeserializeOwned + Default>(value: &str) -> T {
    serde_json::from_str(value).unwrap_or_default()
}

fn corrupt(message: String) -> sqlx::Error {
    sqlx::Error::Protocol(message)
}

#[derive(serde::Serialize)]
pub struct AuditEvent {
    pub id: Id,
    /// `None` when the actor's account is gone.
    pub actor: Option<AuditActor>,
    pub action: String,
    pub resource_type: String,
    pub resource_id: Option<String>,
    pub occurred_at: TimestampMillis,
}

#[derive(serde::Serialize)]
pub struct AuditActor {
    pub id: Id,
    pub email: String,
    pub display_name: String,
}

/// A workspace's audit events, newest first, after `(occurred_at, id)` of the previous page.
pub async fn audit_page(
    db: &Database,
    workspace_id: Id,
    after: Option<(i64, &str)>,
    fetch: i64,
) -> Result<Vec<AuditEvent>, sqlx::Error> {
    let (before_at, before_id) = after.unwrap_or((i64::MAX, ""));
    let rows = sqlx::query(
        "SELECT a.id, a.action, a.resource_type, a.resource_id, a.occurred_at, \
                u.id AS actor_id, u.email, u.display_name FROM audit_events a \
         LEFT JOIN users u ON u.id = a.actor_id \
         WHERE a.workspace_id = $1 \
           AND (a.occurred_at < $2 OR (a.occurred_at = $2 AND a.id < $3)) \
         ORDER BY a.occurred_at DESC, a.id DESC LIMIT $4",
    )
    .bind(workspace_id.to_string())
    .bind(before_at)
    .bind(before_id)
    .bind(fetch)
    .fetch_all(db.pool())
    .await?;
    rows.iter()
        .map(|row| {
            let actor = match optional_id(row, "actor_id")? {
                Some(id) => Some(AuditActor {
                    id,
                    email: row.try_get("email")?,
                    display_name: row.try_get("display_name")?,
                }),
                None => None,
            };
            Ok(AuditEvent {
                id: parse_id(row, "id")?,
                actor,
                action: row.try_get("action")?,
                resource_type: row.try_get("resource_type")?,
                resource_id: row.try_get("resource_id")?,
                occurred_at: millis(row, "occurred_at")?,
            })
        })
        .collect()
}

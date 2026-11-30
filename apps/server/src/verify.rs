//! DNS TXT ownership for the workspace domain registry (`domains`).
//!
//! Record: `_owlee-verify.example.com` TXT `owlee-verify=<token>`.
//!
//! A site or short-link hostname is verified when a verified domain in the
//! same workspace covers it. Unverified hosts may collect and redirect only
//! while `OWLEE_ENV` is development (or unset, which is development). A later
//! re-check clears `verified` when DNS answers and the token is gone. A lookup
//! error leaves the flag alone so a resolver blip does not drop traffic.

use owlee_insights::now_secs;
use owlee_platform::Database;
use sqlx::Row;

use crate::error::AppError;
use crate::state::AppState;

pub fn record_name(domain: &str) -> String {
    format!("_owlee-verify.{domain}")
}

pub fn record_value(token: &str) -> String {
    format!("owlee-verify={token}")
}

pub fn txt_matches(records: &[String], token: &str) -> bool {
    let expected = record_value(token);
    records.iter().any(|record| {
        let record = record.trim().trim_matches('"');
        record == expected || record.split_whitespace().any(|part| part == expected)
    })
}

/// A verified `domain` covers itself and every subdomain. Only the zone owner
/// can write `_owlee-verify.<domain>`, and that owner controls the subdomains.
pub fn covers(domain: &str, host: &str) -> bool {
    host == domain
        || host
            .strip_suffix(domain)
            .is_some_and(|prefix| prefix.ends_with('.'))
}

/// The verified domains of a workspace.
pub async fn verified_domains(
    db: &Database,
    workspace_id: &str,
) -> Result<Vec<String>, sqlx::Error> {
    sqlx::query_scalar("SELECT domain FROM domains WHERE workspace_id = $1 AND verified = 1")
        .bind(workspace_id)
        .fetch_all(db.pool())
        .await
}

/// Whether a verified domain in the workspace covers `host`.
pub async fn covered(db: &Database, workspace_id: &str, host: &str) -> Result<bool, sqlx::Error> {
    Ok(verified_domains(db, workspace_id)
        .await?
        .iter()
        .any(|domain| covers(domain, host)))
}

/// Adds `host` to the workspace's domains, unverified, unless a domain there
/// already covers it. Runs when a site or link host is saved.
pub async fn ensure_domain(
    db: &Database,
    workspace_id: &str,
    host: &str,
) -> Result<(), sqlx::Error> {
    let domains: Vec<String> =
        sqlx::query_scalar("SELECT domain FROM domains WHERE workspace_id = $1")
            .bind(workspace_id)
            .fetch_all(db.pool())
            .await?;
    if domains.iter().any(|domain| covers(domain, host)) {
        return Ok(());
    }
    sqlx::query(
        "INSERT INTO domains (id, workspace_id, domain, verify_token, created_at) \
         VALUES ($1, $2, $3, $4, $5) ON CONFLICT (workspace_id, domain) DO NOTHING",
    )
    .bind(owlee_platform::Id::new().to_string())
    .bind(workspace_id)
    .bind(host)
    .bind(owlee_platform::generate_token())
    .bind(now_secs())
    .execute(db.pool())
    .await?;
    Ok(())
}

pub async fn verify(state: &AppState, id: &str) -> Result<bool, AppError> {
    let row = sqlx::query("SELECT domain, verify_token FROM domains WHERE id = $1")
        .bind(id)
        .fetch_optional(state.db.pool())
        .await?
        .ok_or(AppError::NotFound)?;
    let domain: String = row.try_get("domain")?;
    let token: String = row.try_get("verify_token")?;
    let name = record_name(&domain);
    let records = state.dns.lookup_txt(&name).await.map_err(|error| {
        tracing::warn!(%error, %name, "domain verification lookup failed");
        AppError::BadRequest(format!("DNS lookup for {name} failed."))
    })?;
    let ok = txt_matches(&records, &token);
    if ok {
        sqlx::query("UPDATE domains SET verified = 1, verified_at = $1 WHERE id = $2")
            .bind(now_secs())
            .bind(id)
            .execute(state.db.pool())
            .await?;
    } else {
        clear(state, id).await?;
    }
    Ok(ok)
}

async fn clear(state: &AppState, id: &str) -> Result<(), sqlx::Error> {
    sqlx::query("UPDATE domains SET verified = 0, verified_at = NULL WHERE id = $1")
        .bind(id)
        .execute(state.db.pool())
        .await?;
    Ok(())
}

/// Hourly pass. Lookup failures are logged and do not clear a verified domain.
pub async fn recheck_verified(state: &AppState) -> Result<usize, sqlx::Error> {
    let rows = sqlx::query("SELECT id, domain, verify_token FROM domains WHERE verified = 1")
        .fetch_all(state.db.pool())
        .await?;
    let mut cleared = 0;
    for row in &rows {
        let id: String = row.try_get("id")?;
        let domain: String = row.try_get("domain")?;
        let token: String = row.try_get("verify_token")?;
        let name = record_name(&domain);
        match state.dns.lookup_txt(&name).await {
            Ok(records) if txt_matches(&records, &token) => {}
            Ok(_) => {
                clear(state, &id).await?;
                cleared += 1;
                tracing::info!(%domain, "domain verification lapsed");
            }
            Err(error) => {
                tracing::warn!(%error, %domain, "skipped domain re-check");
            }
        }
    }
    Ok(cleared)
}

#[cfg(test)]
mod tests {
    use super::covers;

    #[test]
    fn a_domain_covers_itself_and_its_subdomains_only() {
        assert!(covers("example.com", "example.com"));
        assert!(covers("example.com", "www.example.com"));
        assert!(covers("example.com", "a.b.example.com"));
        assert!(!covers("example.com", "notexample.com"));
        assert!(!covers("www.example.com", "example.com"));
        assert!(!covers("example.com", "example.com.evil.test"));
    }
}

package ops

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/errortrack"
	"github.com/coollabsio/owlee/internal/insights"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/telemetry"
)

// SampleActivity refreshes the short time windows without changing the
// empty-database contract of Seed. Only the original demo owner may qualify.
func SampleActivity(ctx context.Context, a *app.App) error {
	if a.Config.Environment != platform.Development {
		return fmt.Errorf("sample activity requires development mode")
	}
	var owner, workspace, project platform.ID
	var site, link, checkout string
	err := a.DB.QueryRowContext(ctx, `
 SELECT u.id,p.workspace_id,p.id,s.id,l.id,e.id
 FROM users u JOIN memberships m ON m.user_id=u.id AND m.role='owner'
 JOIN projects p ON p.workspace_id=m.workspace_id
 JOIN insight_sites s ON s.project_id=p.id AND s.public_id='pub_coollabs_demo'
 JOIN insight_links l ON l.project_id=p.id AND l.slug='coolify'
 JOIN error_apps e ON e.project_id=p.id AND e.slug='checkout'
 WHERE u.normalized_email=$1 AND EXISTS (
 SELECT 1 FROM audit_events WHERE action='seed.created' AND actor_id=u.id)`, app.DemoEmail).Scan(&owner, &workspace, &project, &site, &link, &checkout)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("original demo records missing, run scripts/dev seed on an empty development database first")
	}
	if err != nil {
		return err
	}
	now := platform.Now()
	var recent int64
	if err := a.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_events WHERE actor_id=$1 AND action='seed.activity' AND occurred_at>$2", owner, now.Millis()-2*minMs).Scan(&recent); err != nil {
		return err
	}
	if recent > 0 {
		return nil
	}

	// Never expose a usable credential for the token and agent examples.
	token := app.TokenPrefix + platform.GenerateToken()
	if _, err := a.DB.ExecContext(ctx, `INSERT INTO api_tokens (id,workspace_id,user_id,name,token_prefix,token_hash,scopes_json,created_at,paused_at)
 SELECT $1,$2,$3,'Demo status reader',$4,$5,'["status:read"]',$6,$6
 WHERE NOT EXISTS (SELECT 1 FROM api_tokens WHERE workspace_id=$2 AND user_id=$3 AND name='Demo status reader')`,
		platform.NewID(), workspace, owner, token[:12], platform.HashToken(token), now.Millis()); err != nil {
		return err
	}
	if _, err := a.DB.ExecContext(ctx, `INSERT INTO agents (id,project_id,name,token_hash,created_at)
 SELECT $1,$2,'Demo edge probe',$3,$4 WHERE NOT EXISTS (SELECT 1 FROM agents WHERE project_id=$2 AND name='Demo edge probe')`,
		platform.NewID(), project, platform.HashToken(platform.GenerateToken()), now.Millis()); err != nil {
		return err
	}
	if err := insights.SampleTraffic(ctx, a, site, link, now); err != nil {
		return err
	}
	trace, err := telemetry.SampleRequests(ctx, a, project, now)
	if err != nil {
		return err
	}
	if err := errortrack.SampleReplay(ctx, a, checkout, trace, now); err != nil {
		return err
	}
	return app.InsertAudit(ctx, a.DB, &owner, "seed.activity", "installation", nil, now)
}

package storage

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/lib/pq"
)

// DashboardServiceData resolves membership, authority and report visibility
// server-side. Monitoring another person's account never grants key access.
func (s *Store) DashboardServiceData(ctx context.Context, login string, visible bool, start time.Time) (json.RawMessage, error) {
	tenant, actor, err := s.personalOwner(ctx, login)
	if err != nil {
		return nil, err
	}
	scope, manager, err := s.PartnerManagerScope(ctx, login)
	if err != nil {
		return nil, err
	}
	var data json.RawMessage
	err = s.db.QueryRowContext(ctx, serviceScopeSQL+serviceOverviewSQL, tenant, actor, pq.Array(scope), login, visible, start, start.AddDate(0, 1, 0), manager).Scan(&data)
	return data, err
}

const serviceScopeSQL = `WITH viewer AS (
 SELECT p.subject_id,u.role IN ('admin','super_admin') AS admin,u.role='super_admin' AS unrestricted,u.tags,
 $5::boolean AND (u.role='super_admin' OR NOT EXISTS (SELECT FROM dashboard_blocked_countries WHERE country=upper(trim(u.tags->>'country')))) AS usage
 FROM policy_subjects p JOIN partner_users u ON u.user_id::text=p.external_id
 WHERE p.tenant_id=$1 AND p.subject_id=$2 AND p.principal_type='partner_user' AND p.status='active' AND u.active AND NOT u.key_revocation_pending
), people AS (
 SELECT p.subject_id,l.username,u.tags,u.user_id,u.key_revocation_pending,
 v.usage AND (v.unrestricted OR NOT EXISTS (SELECT FROM dashboard_blocked_countries WHERE country=upper(trim(u.tags->>'country')))) AND
 (v.admin OR l.username=ANY($3::text[])) AS report
 FROM policy_subjects p JOIN partner_users u ON p.external_id=u.user_id::text
 JOIN partner_user_logins l ON l.user_id=u.user_id AND l.is_current CROSS JOIN viewer v
 WHERE p.tenant_id=$1 AND p.principal_type='partner_user' AND p.status='active' AND u.active AND NOT u.key_revocation_pending
), accounts AS (
 SELECT a.*,p.status,p.display_name,CASE WHEN o.source='service_budget' THEN '' ELSE coalesce(h.username,o.external_id) END AS owner,
 CASE WHEN q.dedicated_subject_id IS NOT NULL THEN 'This account only' ELSE q.name END AS policy,q.monthly_cents AS pool_cents,
 q.dedicated_subject_id IS NOT NULL AS dedicated,q.monthly_tokens AS budget_tokens,q.revision AS budget_revision,
 a.owner_id=v.subject_id AS mine, v.admin, v.usage AND (a.owner_kind='group' OR h.report) AS usage,
 a.owner_id=v.subject_id OR (a.owner_kind='group' AND (v.admin OR
 (o.status='active' AND EXISTS(SELECT FROM service_account_managers m WHERE m.tenant_id=$1 AND m.subject_id=a.subject_id AND m.manager_id=$2
 AND (m.direct_assignment OR (jsonb_typeof(v.tags->'groups')='array' AND (v.tags->'groups') ? o.external_id)))))) AS manage,
 h.report
 FROM service_accounts a JOIN policy_subjects p USING(tenant_id,subject_id)
 JOIN policy_subjects o ON o.subject_id=a.owner_id AND o.tenant_id=$1
 LEFT JOIN people h ON h.subject_id=a.owner_id
 LEFT JOIN service_account_policies q ON q.tenant_id=$1 AND q.policy_id=a.policy_id
 CROSS JOIN viewer v WHERE a.tenant_id=$1
)`

const serviceOverviewSQL = `, usage_by_model AS (
 SELECT d.subject_id,d.model,date_trunc('day',d.settled_at AT TIME ZONE 'UTC') AS day,
 CASE WHEN a.manage AND d.owner_kind='group' THEN d.payer_id END AS policy_id,
 CASE WHEN a.manage THEN d.cost_center END AS cost_center,
 sum(d.spent_usd) AS spend,sum(d.tokens) AS tokens,count(*) AS requests,max(d.settled_at) AS last
 FROM service_admissions d JOIN accounts a USING(subject_id)
 WHERE d.tenant_id=$1 AND a.usage AND (a.manage OR a.report) AND d.settled_at>=$6 AND d.settled_at<$7
 GROUP BY 1,2,3,4,5
)
SELECT json_build_object('login',$4::text,'admin',v.admin,'manager',$8::boolean,'visible',v.usage,
'direct',CASE WHEN v.usage THEN (SELECT coalesce(sum(e.cost_usd),0) FROM usage_events e JOIN partner_user_logins l ON l.username=e.username
 JOIN people h ON h.user_id=l.user_id WHERE h.report AND e.timestamp>=$6 AND e.timestamp<$7
 AND NOT EXISTS(SELECT FROM service_admissions d WHERE d.event_id=e.event_id)) END,
'members', CASE WHEN v.admin THEN (SELECT json_agg(json_build_object('id',h.subject_id,'name',h.username,
 'display',btrim(concat_ws(' ',h.tags->>'first_name',h.tags->>'last_name')),
 'groups',CASE WHEN jsonb_typeof(h.tags->'groups')='array' THEN h.tags->'groups' ELSE '[]'::jsonb END) ORDER BY h.username)
 FROM people h WHERE NOT h.key_revocation_pending) END,
'centers', CASE WHEN v.admin THEN (SELECT json_agg(c ORDER BY c.code) FROM (
 SELECT btrim(tags->>'cost_center') AS code,max(nullif(btrim(tags->>'cost_center_description'),'')) AS description
 FROM partner_users WHERE active AND nullif(btrim(tags->>'cost_center'),'') IS NOT NULL GROUP BY 1
) c) END,
'policies',CASE WHEN v.admin THEN (SELECT json_agg(json_build_object('id',q.policy_id,'name',q.name,'revision',q.revision,'monthly_usd',q.monthly_cents/100.0,'monthly_tokens',q.monthly_tokens,'free_only',q.free_only,
 'models',ARRAY(SELECT model_id FROM service_account_policy_models WHERE tenant_id=$1 AND policy_id=q.policy_id),
 'groups',ARRAY(SELECT g.external_id FROM service_account_policy_groups pg JOIN policy_subjects g ON pg.group_id=g.subject_id WHERE pg.tenant_id=$1 AND pg.policy_id=q.policy_id AND g.source<>'service_budget' AND g.status='active'),
 'spent',CASE WHEN v.usage THEN (SELECT coalesce(sum(d.spent_usd),0) FROM service_admissions d WHERE d.tenant_id=$1 AND d.payer_id=q.policy_id AND d.settled_at>=date_trunc('month',now())) END,
 'tokens',CASE WHEN v.usage THEN (SELECT coalesce(sum(d.tokens),0) FROM service_admissions d WHERE d.tenant_id=$1 AND d.payer_id=q.policy_id AND d.settled_at>=date_trunc('month',now())) END) ORDER BY q.name)
 FROM service_account_policies q WHERE q.tenant_id=$1 AND q.retired_at IS NULL AND q.dedicated_subject_id IS NULL) END,
'accounts',(SELECT json_agg(json_build_object('id',a.subject_id,'name',a.display_name,'owner',a.owner,'mine',a.mine,'manage',a.manage,'kind',a.owner_kind,'status',a.status,
 'purpose',CASE WHEN a.manage THEN a.purpose END,'cost_center',CASE WHEN a.manage THEN a.cost_center END,'policy',a.policy,'policy_id',a.policy_id,
 'created_by',CASE WHEN a.manage THEN (SELECT coalesce(l.username,nullif(c.display_name,'')) FROM policy_subjects c
 LEFT JOIN partner_user_logins l ON l.user_id::text=c.external_id AND l.is_current
 WHERE c.tenant_id=$1 AND c.subject_id=a.created_by AND c.principal_type='partner_user') END,
 'active_keys',CASE WHEN a.manage THEN (SELECT count(*) FROM service_account_keys k WHERE k.tenant_id=$1
 AND k.subject_id=a.subject_id AND k.state='active' AND k.expires_at>now()) END,
 'dedicated',a.dedicated,'budget_revision',a.budget_revision,'monthly_usd',CASE WHEN a.admin THEN a.pool_cents/100.0 END,'monthly_tokens',CASE WHEN a.admin THEN a.budget_tokens END,
 'revision',a.revision,'free_only',a.free_only,'cap',a.monthly_cap_cents/100.0,
 'current_spend',CASE WHEN a.usage THEN (SELECT coalesce(sum(d.spent_usd),0) FROM service_admissions d WHERE d.tenant_id=$1 AND d.subject_id=a.subject_id AND d.settled_at>=date_trunc('month',now())) END,
 'pool_remaining',CASE WHEN a.usage AND a.manage AND a.policy_id IS NOT NULL THEN a.pool_cents/100.0-(SELECT coalesce(sum(d.spent_usd),0) FROM service_admissions d WHERE d.tenant_id=$1 AND d.payer_id=a.policy_id AND d.settled_at>=date_trunc('month',now())) END,
 'managers',CASE WHEN a.admin THEN ARRAY(SELECT manager_id FROM service_account_managers WHERE subject_id=a.subject_id AND tenant_id=$1) END,
 'direct_managers',CASE WHEN a.admin THEN ARRAY(SELECT manager_id FROM service_account_managers WHERE subject_id=a.subject_id AND tenant_id=$1 AND direct_assignment) END,
 'models',ARRAY(SELECT model_id FROM service_account_models WHERE tenant_id=$1 AND subject_id=a.subject_id ORDER BY model_id),
 'usage',CASE WHEN a.usage THEN coalesce((SELECT json_agg(u ORDER BY u.day DESC,u.model) FROM usage_by_model u WHERE u.subject_id=a.subject_id),'[]'::json) END,
 'activity',CASE WHEN a.manage THEN (SELECT json_agg(x) FROM (SELECT action,created_at FROM org_audit WHERE target=a.subject_id::text AND action LIKE 'service_account.%' ORDER BY created_at DESC LIMIT 20)x) END
 ) ORDER BY a.created_at DESC) FROM accounts a WHERE a.manage OR a.report)) FROM viewer v`

// ServiceUsage keeps the most recent requests per filter combination distinct
// and folds older ones into daily totals. Never expose raw user agents.
func (s *Store) ServiceUsage(ctx context.Context, login, id string, start, end time.Time) ([]map[string]any, error) {
	tenant, actor, err := s.personalOwner(ctx, login)
	if err != nil {
		return nil, err
	}
	scope, _, err := s.PartnerManagerScope(ctx, login)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, serviceScopeSQL+`, allowed AS (
 SELECT subject_id,manage FROM accounts WHERE subject_id=$4 AND usage AND (manage OR report)
), events AS (
 SELECT d.settled_at,d.model,d.tokens,d.spent_usd,e.user_agent,coalesce(nullif(e.provider,''),p.provider) AS provider,e.status_code,
 (`+hostedProviderCond+`) AS hosted,
 e.prompt_tokens,e.completion_tokens,e.cached_input_tokens,e.cache_creation_tokens,e.reasoning_tokens,
 CASE WHEN a.manage THEN d.cost_center END AS center,
 CASE WHEN a.manage AND d.owner_kind='group' THEN d.payer_id END AS policy,
 row_number() OVER (PARTITION BY d.model,e.user_agent ORDER BY d.settled_at DESC,d.event_id) AS pos
 FROM allowed a JOIN service_admissions d USING(subject_id)
 LEFT JOIN usage_events e ON e.event_id=d.event_id
 LEFT JOIN model_pricing p ON p.model=d.model
 WHERE d.tenant_id=$1 AND d.settled_at>=$6 AND d.settled_at<$7
), buckets AS (
 SELECT model,provider,user_agent,center,policy,CASE WHEN pos<=30 THEN pos END AS recent,
 (settled_at AT TIME ZONE 'UTC')::date AS day,max(settled_at) AS at,max(status_code) AS status,bool_or(hosted) AS hosted,
 count(*) AS requests,sum(tokens) AS tokens,sum(spent_usd) AS spend,
 coalesce(sum(prompt_tokens),0) AS input,coalesce(sum(completion_tokens),0) AS output,
 coalesce(sum(cached_input_tokens),0) AS cached,coalesce(sum(cache_creation_tokens),0) AS written,
 coalesce(sum(reasoning_tokens),0) AS reasoning
 FROM events GROUP BY 1,2,3,4,5,6,7
)
SELECT coalesce(b.user_agent,''),to_jsonb(b)-'user_agent' FROM allowed LEFT JOIN buckets b ON true ORDER BY b.at DESC`,
		tenant, actor, pq.Array(scope), id, true, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	allowed := false
	for rows.Next() {
		var agent string
		var data []byte
		if err := rows.Scan(&agent, &data); err != nil {
			return nil, err
		}
		allowed = true
		if data == nil {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal(data, &row); err != nil {
			return nil, err
		}
		row["tool"] = dashboardTool(agent)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrServiceOwner
	}
	return out, nil
}

// MyServiceInventory includes only identities the caller can manage. Team
// reporting access alone never grants access to a key or its metadata.
func (s *Store) MyServiceInventory(ctx context.Context, login string) (json.RawMessage, error) {
	tenant, actor, err := s.personalOwner(ctx, login)
	if err != nil {
		return nil, err
	}
	var data json.RawMessage
	err = s.db.QueryRowContext(ctx, serviceScopeSQL+`
 SELECT json_build_object('login',$4::text,'accounts',coalesce(json_agg(json_build_object(
 'id',a.subject_id,'name',a.display_name,'kind',a.owner_kind,'status',a.status,
 'models',ARRAY(SELECT model_id FROM service_account_models WHERE tenant_id=$1 AND subject_id=a.subject_id ORDER BY model_id),
 'keys',coalesce((SELECT json_agg(json_build_object('id',k.key_id,'name',k.name,'status',k.state,
 'created_by',coalesce(issuer.username,nullif(creator.display_name,''),'Unknown'),
 'creationDate',k.created_at,'expirationDate',k.expires_at,'lastUsedAt',k.last_used_at))
 `+serviceKeyCreatorSQL+` WHERE k.tenant_id=$1 AND k.subject_id=a.subject_id),'[]'::json)
 ) ORDER BY a.display_name,a.subject_id),'[]'::json)) FROM accounts a WHERE a.manage`,
		tenant, actor, pq.Array([]string{}), login, false).Scan(&data)
	return data, err
}

// MyActorUsage reads each payer event once. Only the settled admission
// identifies the actor; a client cannot supply an owner or a payer login.
func (s *Store) MyActorUsage(ctx context.Context, login string, logins []string, mode string, ids []string, start, end time.Time) (json.RawMessage, error) {
	tenant, actor, err := s.personalOwner(ctx, login)
	if err != nil {
		return nil, err
	}
	if mode != "both" && mode != "user" && mode != "sa" || mode != "sa" && len(ids) > 0 {
		return nil, ErrServiceInvalid
	}
	var data json.RawMessage
	err = s.db.QueryRowContext(ctx, `WITH events AS MATERIALIZED (
 SELECT e.timestamp,e.model,e.total_tokens,e.prompt_tokens,e.completion_tokens,e.cached_input_tokens,e.cache_creation_tokens,
 e.user_agent,e.provider,e.status_code,`+costUSDExpr+` AS cost_usd,(`+hostedProviderCond+`) AS hosted,
 d.subject_id AS sa_id,ps.display_name AS sa_name
 FROM usage_events e LEFT JOIN model_pricing p ON e.model=p.model
 LEFT JOIN service_admissions d ON d.event_id=e.event_id
 LEFT JOIN policy_subjects ps ON ps.tenant_id=d.tenant_id AND ps.subject_id=d.subject_id
 WHERE e.username=ANY($1::text[]) AND e.timestamp >= $2 AND e.timestamp < $3
 AND ((d.event_id IS NULL AND $4<>'sa') OR ($4<>'user' AND d.tenant_id=$5 AND d.owner_kind='partner_user'
 AND d.payer_id=$6 AND (coalesce(cardinality($7::uuid[]),0)=0 OR d.subject_id=ANY($7::uuid[]))))
), daily AS (
 SELECT (timestamp AT TIME ZONE 'UTC')::date AS bucket,model AS series,bool_or(hosted) AS hosted,
 sum(total_tokens) AS total_tokens,sum(cost_usd) AS total_cost_usd,count(*) AS requests
 FROM events GROUP BY 1,2
), tools AS (
 SELECT user_agent,sum(total_tokens) AS total_tokens,sum(cost_usd) AS total_cost_usd,count(*) AS requests
 FROM events GROUP BY user_agent
), recent AS (SELECT * FROM events ORDER BY timestamp DESC LIMIT 30)
SELECT json_build_object('daily',coalesce((SELECT json_agg(daily) FROM daily),'[]'::json),
'tools',coalesce((SELECT json_agg(tools) FROM tools),'[]'::json),
'recent',coalesce((SELECT json_agg(recent ORDER BY timestamp DESC) FROM recent),'[]'::json),
'from',$2::timestamptz,'to',$3::timestamptz)`, pq.Array(logins), start, end, mode, tenant, actor, pq.Array(ids)).Scan(&data)
	return data, err
}

// DisablePendingService cannot transition a previously keyed identity. Lock
// the same subject as BeginServiceMint before inspecting the operation journal.
func (s *Store) DisablePendingService(ctx context.Context, login, id string, revision int64) error {
	m, err := s.ServiceKeyOwner(ctx, login, id)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	if err = tx.QueryRowContext(ctx, `SELECT status FROM policy_subjects WHERE tenant_id=$1 AND subject_id=$2 FOR UPDATE`, m.Tenant, id).Scan(&status); err != nil {
		return err
	}
	if status != "pending" {
		return ErrServiceConflict
	}
	res, err := tx.ExecContext(ctx, `UPDATE policy_subjects SET status='inactive',updated_at=now() WHERE tenant_id=$1 AND subject_id=$2
	AND EXISTS(SELECT FROM service_accounts WHERE tenant_id=$1 AND subject_id=$2 AND revision=$3)
	AND NOT EXISTS(SELECT FROM service_account_keys WHERE tenant_id=$1 AND subject_id=$2)`, m.Tenant, id, revision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrServiceConflict
	}
	if err = s.auditTx(ctx, tx, m.Actor, "service_account.disabled", id, nil); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateServiceDetails(ctx context.Context, login, id, name, purpose string, revision int64) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(purpose) == "" || len(name) > 128 || len(purpose) > 1024 {
		return ErrServiceInvalid
	}
	m, err := s.ServiceKeyOwner(ctx, login, id)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE service_accounts SET purpose=$3,revision=revision+1 WHERE tenant_id=$1 AND subject_id=$2 AND revision=$4`, m.Tenant, id, purpose, revision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrServiceConflict
	}
	if _, err = tx.ExecContext(ctx, `UPDATE policy_subjects SET display_name=$3,updated_at=now() WHERE tenant_id=$1 AND subject_id=$2`, m.Tenant, id, name); err != nil {
		return err
	}
	if err = s.auditTx(ctx, tx, m.Actor, "service_account.details", id, nil); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ServiceAdminTransition(ctx context.Context, login, id string, revision int64, retire bool) error {
	tenant, actor, err := s.personalOwner(ctx, login)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = serviceAdmin(ctx, tx, tenant, actor); err != nil {
		return err
	}
	action := "service_account.enabled"
	query := `UPDATE policy_subjects p SET status='pending',updated_at=now() FROM service_accounts a
 WHERE p.tenant_id=$1 AND p.subject_id=$2 AND p.status='inactive' AND p.subject_id=a.subject_id AND a.revision=$3
 AND NOT EXISTS(SELECT FROM service_account_keys k WHERE k.subject_id=p.subject_id AND k.state<>'revoked')
 AND (a.policy_id IS NULL OR EXISTS(SELECT FROM service_account_policies q WHERE q.policy_id=a.policy_id AND q.tenant_id=$1 AND q.retired_at IS NULL))`
	if retire {
		action = "service_account.policy_retired"
		var locked string
		if err = tx.QueryRowContext(ctx, `SELECT policy_id FROM service_account_policies WHERE tenant_id=$1 AND policy_id=$2 FOR UPDATE`, tenant, id).Scan(&locked); err != nil {
			return ErrServiceInvalid
		}
		query = `UPDATE service_account_policies q SET retired_at=now(),revision=revision+1 WHERE tenant_id=$1 AND policy_id=$2 AND revision=$3 AND retired_at IS NULL AND dedicated_subject_id IS NULL
 AND NOT EXISTS(SELECT FROM service_accounts a JOIN policy_subjects p USING(tenant_id,subject_id) WHERE a.tenant_id=$1 AND a.policy_id=$2 AND p.status<>'inactive')`
	}
	res, err := tx.ExecContext(ctx, query, tenant, id, revision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrServiceConflict
	}
	if err = s.auditTx(ctx, tx, actor, action, id, nil); err != nil {
		return err
	}
	return tx.Commit()
}

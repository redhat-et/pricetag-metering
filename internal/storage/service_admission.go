package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// The admission record retains the actor and captured rates. Write exactly
// one ordinary ledger entry under the payer for existing reports and quotas.
func bindServiceEvent(ctx context.Context, tx *sql.Tx, e *UsageEvent) (bool, error) {
	if e.EventID == "" || e.ServiceAdmissionID == "" || !IsServiceLogin(e.Username) || e.Timestamp.IsZero() {
		return false, errors.New("incomplete service event")
	}
	var payer string
	var prior sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT payer_login,event_id FROM service_admissions
		WHERE admission_id=$1 AND 'sa:'||subject_id::text=$2 AND model=$3 FOR UPDATE`,
		e.ServiceAdmissionID, e.Username, e.Model).Scan(&payer, &prior)
	if err != nil {
		return false, err
	}
	if prior.Valid {
		if prior.String != e.EventID {
			return false, errors.New("admission already settled")
		}
		return true, nil
	}
	e.Username = payer
	return false, nil
}

const ledgerCent = int64(1000000)

// Resolve directly from the writer. The human decision cache and default
// role must never apply to a service identity.
func (s *Store) AdmitService(ctx context.Context, login, keyID, model string) (UsageStats, error) {
	deny := func(reason string) (UsageStats, error) {
		budget := reason == "token_limit" || reason == "quota_exhausted" || reason == "service_account_cap"
		return UsageStats{ModelAllowed: budget, DenyReason: reason}, nil
	}
	id := strings.TrimPrefix(login, "sa:")
	if _, err := uuid.Parse(id); err != nil || model == "" || keyID == "" {
		return deny("service_account_unavailable")
	}
	tenant, err := s.EnsureDefaultTenant(ctx)
	if err != nil {
		return UsageStats{}, err
	}
	var kind, owner, center, policy, payerLogin string
	var cap sql.NullInt64
	var a ServiceAccess
	var b ServiceBudget
	err = s.db.QueryRowContext(ctx, `SELECT a.owner_kind,a.owner_id,a.cost_center,COALESCE(a.policy_id::text,''),
		a.free_only,a.revision,a.monthly_cap_cents,
		ARRAY(SELECT model_id FROM service_account_models WHERE tenant_id=a.tenant_id AND subject_id=a.subject_id),
		COALESCE(l.username,'')
		FROM service_accounts a JOIN policy_subjects p USING(tenant_id,subject_id)
		JOIN policy_subjects o ON o.tenant_id=a.tenant_id AND o.subject_id=a.owner_id
		JOIN policy_tenants t ON t.tenant_id=a.tenant_id
		LEFT JOIN partner_users u ON a.owner_kind='partner_user' AND u.user_id::text=o.external_id AND u.active AND NOT u.key_revocation_pending
		LEFT JOIN partner_user_logins l ON l.user_id=u.user_id AND l.is_current
		WHERE a.tenant_id=$1 AND a.subject_id=$2 AND p.external_id=$3 AND p.status='active' AND o.status='active' AND t.status='active'
		AND EXISTS (SELECT FROM service_account_keys k WHERE k.subject_id=a.subject_id AND k.tenant_id=a.tenant_id AND k.key_id=$4 AND k.state='active' AND k.expires_at>now())
		AND NOT EXISTS (SELECT FROM service_account_keys k WHERE k.subject_id=a.subject_id AND k.state IN ('minting','uncertain'))`,
		tenant, id, login, keyID).Scan(&kind, &owner, &center, &policy, &a.FreeOnly, &a.SelectionRevision, &cap, pq.Array(&a.Selected), &payerLogin)
	if errors.Is(err, sql.ErrNoRows) {
		return deny("service_account_unavailable")
	}
	if err != nil {
		return UsageStats{}, err
	}
	a.Actor = id
	a.Active = true
	a.Budget = &b
	if cap.Valid {
		if cap.Int64 > math.MaxInt64/ledgerCent {
			return deny("service_account_unavailable")
		}
		v := cap.Int64 * ledgerCent
		b.Cap = &v
	}
	if kind == PrincipalPartnerUser {
		if payerLogin == "" || IsServiceLogin(payerLogin) {
			return deny("service_account_unavailable")
		}
		eff, err := s.GetEffectiveModelAccess(ctx, tenant, owner, false)
		if err != nil {
			return UsageStats{}, err
		}
		q, err := s.quotaDecision(ctx, payerLogin, false)
		if err != nil {
			return UsageStats{}, err
		}
		if !q.Enforced || !eff.Active {
			return deny("service_account_unavailable")
		}
		a.Payer = owner
		a.PolicyRevision = eff.PolicyVersion
		a.Eligible = eff.EffectiveModels
		b.ParentLimit = int64(math.Round(q.LimitUSD * 1e8))
		b.ParentSpent = int64(math.Round(q.SpentUSD * 1e8))
		b.TokenLimit, b.TokensUsed = q.TokenLimit, q.TokensUsed
	} else if kind == PrincipalGroup && policy != "" {
		a.Payer = policy
		payerLogin = "sa-policy:" + tenant + ":" + policy
		err = s.db.QueryRowContext(ctx, `SELECT p.revision,p.free_only,p.monthly_cents*1000000,COALESCE(p.monthly_tokens,0),
			ARRAY(SELECT model_id FROM service_account_policy_models WHERE tenant_id=p.tenant_id AND policy_id=p.policy_id),
			(SELECT COALESCE(sum(spent_usd)*100000000,0)::bigint FROM service_admissions WHERE tenant_id=$1 AND payer_id=$2 AND settled_at>=date_trunc('month',now())),
			(SELECT COALESCE(sum(tokens),0) FROM service_admissions WHERE tenant_id=$1 AND payer_id=$2 AND settled_at>=date_trunc('month',now()))
			FROM service_account_policies p WHERE p.tenant_id=$1 AND p.policy_id=$2 AND p.retired_at IS NULL
			AND (p.dedicated_subject_id IS NULL OR p.dedicated_subject_id=$3)
			AND EXISTS(SELECT FROM service_account_managers m JOIN policy_subjects ps ON ps.subject_id=m.manager_id
			JOIN partner_users u ON u.user_id::text=ps.external_id JOIN policy_subjects g ON g.subject_id=$4
			WHERE m.tenant_id=$1 AND m.subject_id=$3 AND ps.status='active' AND u.active AND NOT u.key_revocation_pending
			AND EXISTS(SELECT FROM partner_user_logins l WHERE l.user_id=u.user_id AND l.is_current)
			AND (m.direct_assignment OR (jsonb_typeof(u.tags->'groups')='array' AND (u.tags->'groups') ? g.external_id)))`,
			tenant, policy, id, owner).Scan(&a.PolicyRevision, &a.PolicyFreeOnly, &b.ParentLimit, &b.TokenLimit, pq.Array(&a.Eligible), &b.ParentSpent, &b.TokensUsed)
		if errors.Is(err, sql.ErrNoRows) {
			return deny("service_account_unavailable")
		}
		if err != nil {
			return UsageStats{}, err
		}
	} else {
		return deny("service_account_unavailable")
	}
	var p ModelPrice
	err = s.db.QueryRowContext(ctx, `SELECT p.model,p.input_cost_per_mtok,p.output_cost_per_mtok,p.cache_read_cost_per_mtok,p.cache_write_cost_per_mtok,
		p.xmin::text::bigint,(SELECT COALESCE(sum(spent_usd)*100000000,0)::bigint FROM service_admissions
			WHERE tenant_id=$1 AND subject_id=$2 AND settled_at>=date_trunc('month',now()))
		FROM model_pricing p JOIN catalog_models c ON c.model_id=p.model AND c.tenant_id=$1
		WHERE p.model=$3 AND c.lifecycle='active' AND NOT p.deprecated`, tenant, id, model).
		Scan(&p.Model, &p.InputCost, &p.OutputCost, &p.CacheReadCost, &p.CacheWriteCost, &a.RateRevision, &b.ActorSpent)
	if errors.Is(err, sql.ErrNoRows) {
		return deny("price_unavailable")
	}
	if err != nil {
		return UsageStats{}, err
	}
	a.Prices = map[string]ModelPrice{model: p}
	if reason := a.Denial(model); reason != "" {
		return deny(reason)
	}
	admission := uuid.NewString()
	// Recheck the identity, key, policy and price revisions at the final
	// write. In-flight completions always use this captured payer and price.
	res, err := s.db.ExecContext(ctx, `INSERT INTO service_admissions(admission_id,tenant_id,subject_id,key_id,payer_id,payer_login,
		owner_kind,cost_center,selection_revision,policy_revision,model,input_cost_per_mtok,output_cost_per_mtok,cache_read_cost_per_mtok,cache_write_cost_per_mtok)
		SELECT $1,a.tenant_id,a.subject_id,k.key_id,$5,$6,a.owner_kind,a.cost_center,a.revision,$8,p.model,p.input_cost_per_mtok,p.output_cost_per_mtok,p.cache_read_cost_per_mtok,p.cache_write_cost_per_mtok
		FROM service_accounts a JOIN policy_subjects ps USING(tenant_id,subject_id)
		JOIN service_account_keys k USING(tenant_id,subject_id)
		JOIN model_pricing p ON p.model=$9 AND p.xmin::text::bigint=$10 AND NOT p.deprecated
		JOIN catalog_models c ON c.tenant_id=a.tenant_id AND c.model_id=p.model AND c.lifecycle='active'
		WHERE a.tenant_id=$2 AND a.subject_id=$3 AND k.key_id=$4 AND k.state='active' AND k.expires_at>now() AND ps.status='active' AND a.revision=$7
		AND NOT EXISTS(SELECT FROM service_account_keys blocked WHERE blocked.subject_id=a.subject_id AND blocked.state IN ('minting','uncertain'))
		AND EXISTS(SELECT FROM policy_tenants t WHERE t.tenant_id=$2 AND t.status='active')
		AND EXISTS(SELECT FROM policy_subjects o WHERE o.subject_id=a.owner_id AND o.status='active')
		AND ((a.owner_kind='partner_user' AND EXISTS(SELECT FROM policy_versions WHERE tenant_id=$2 AND version=$8)
		AND EXISTS(SELECT FROM partner_user_logins l JOIN partner_users u USING(user_id) JOIN policy_subjects o ON o.external_id=u.user_id::text
			LEFT JOIN partner_user_model_allowlists al ON al.user_id=u.user_id
			WHERE o.subject_id=a.owner_id AND l.username=$6 AND l.is_current AND u.active AND NOT u.key_revocation_pending
			AND (al.user_id IS NULL OR $9=ANY(al.models))))
		OR (a.owner_kind='group' AND a.policy_id=$5::uuid AND EXISTS(SELECT FROM service_account_policies WHERE tenant_id=$2 AND policy_id=a.policy_id AND revision=$8 AND retired_at IS NULL)))`,
		admission, tenant, id, keyID, a.Payer, payerLogin, a.SelectionRevision, a.PolicyRevision, model, a.RateRevision)
	if err != nil {
		return UsageStats{}, fmt.Errorf("record service decision: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return deny("service_account_unavailable")
	}
	return UsageStats{Allowed: true, HasAccess: true, ModelAllowed: true, ServiceAdmissionID: admission, QosSubject: a.Payer}, nil
}

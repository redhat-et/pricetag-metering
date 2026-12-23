package storage

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// The pilot uses the default tenant and the existing partner directory.
// Directory memberships are verified on the server. An admin can also
// explicitly assign a current user outside the group to a single account.
type ServicePolicyInput struct {
	Name                               string
	Groups, Models                     []string
	MonthlyCents, TokenLimit, Revision int64
	FreeOnly                           bool
}

type GroupAccountInput struct {
	Policy, Group, Name, Purpose, CostCenter string
	Managers, Models                         []string
	DirectManagers                           []string
	PolicyRevision                           int64
	CapCents                                 *int64
	FreeOnly                                 bool
	Dedicated                                *DedicatedBudget
}

type DedicatedBudget struct {
	MonthlyCents, TokenLimit int64
}

func serviceAdmin(ctx context.Context, tx *sql.Tx, tenant, actor string) error {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM policy_subjects p JOIN partner_users u ON p.external_id=u.user_id::text
		WHERE p.subject_id=$1 AND p.tenant_id=$2 AND p.principal_type='partner_user' AND p.status='active'
		AND u.active AND NOT u.key_revocation_pending AND u.role IN ('admin','super_admin'))`, actor, tenant).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrServiceOwner
	}
	return nil
}

func (s *Store) SaveServicePolicy(ctx context.Context, login, id string, in ServicePolicyInput) (string, error) {
	if strings.TrimSpace(in.Name) == "" || in.MonthlyCents < 0 || in.MonthlyCents > 999999999999 || in.TokenLimit < 0 || len(in.Models) == 0 {
		return "", ErrServiceInvalid
	}
	opts, err := s.PersonalServiceOptions(ctx, login, false)
	if err != nil {
		return "", err
	}
	// Conservative grant ceiling for the pilot: an administrator may only
	// grant currently available models within their own effective access.
	if err = opts.validate(opts.Revision, PersonalSettings{Models: in.Models, FreeOnly: in.FreeOnly}); err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	tenant, actor := opts.tenant, opts.Owner
	if err = serviceAdmin(ctx, tx, tenant, actor); err != nil {
		return "", err
	}
	id, err = s.savePolicyTx(ctx, tx, tenant, actor, id, "", in)
	if err != nil {
		return "", err
	}
	return id, tx.Commit()
}

func (s *Store) savePolicyTx(ctx context.Context, tx *sql.Tx, tenant, actor, id, dedicated string, in ServicePolicyInput) (string, error) {
	var err error
	if id == "" {
		if in.Revision != 0 {
			return "", ErrServiceInvalid
		}
		id = uuid.NewString()
		if _, err = tx.ExecContext(ctx, `INSERT INTO service_account_policies(tenant_id,policy_id,name,monthly_cents,monthly_tokens,free_only,dedicated_subject_id)
			VALUES($1,$2,$3,$4,NULLIF($5::bigint,0),$6,NULLIF($7,'')::uuid)`, tenant, id, in.Name, in.MonthlyCents, in.TokenLimit, in.FreeOnly, dedicated); err != nil {
			return "", err
		}
	} else {
		if _, err = uuid.Parse(id); err != nil {
			return "", ErrServiceInvalid
		}
		res, err := tx.ExecContext(ctx, `UPDATE service_account_policies SET name=$3,monthly_cents=$4,monthly_tokens=NULLIF($5::bigint,0),free_only=$6,revision=revision+1
			WHERE tenant_id=$1 AND policy_id=$2 AND revision=$7 AND retired_at IS NULL
			AND dedicated_subject_id IS NOT DISTINCT FROM NULLIF($8,'')::uuid
			AND EXISTS(SELECT FROM service_account_policy_groups pg JOIN policy_subjects g ON g.subject_id=pg.group_id
			 WHERE pg.tenant_id=$1 AND pg.policy_id=$2 AND (g.source='service_budget')=$9)`, tenant, id, in.Name, in.MonthlyCents, in.TokenLimit, in.FreeOnly, in.Revision, dedicated, len(in.Groups) == 0)
		if err != nil {
			return "", err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return "", ErrServiceConflict
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM service_account_policy_models WHERE tenant_id=$1 AND policy_id=$2`, tenant, id); err != nil {
			return "", err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM service_account_policy_groups g USING policy_subjects p WHERE g.group_id=p.subject_id
			AND g.tenant_id=$1 AND g.policy_id=$2 AND p.source<>'service_budget' AND NOT(p.external_id=ANY($3))`, tenant, id, pq.Array(in.Groups)); err != nil {
			return "", ErrServiceConflict
		}
	}
	// Unrestricted policies use an internal owner for the existing typed FK.
	// Only explicit assignments grant access, never a matching directory tag.
	if len(in.Groups) == 0 && in.Revision == 0 {
		var gid string
		err = tx.QueryRowContext(ctx, `INSERT INTO policy_subjects(subject_id,tenant_id,principal_type,external_id,display_name,source)
		 VALUES($1,$2,'group','sa:budget-owner','Service accounts','service_budget')
		 ON CONFLICT(tenant_id,principal_type,external_id) DO UPDATE SET updated_at=now()
		 WHERE policy_subjects.source='service_budget' AND policy_subjects.status='active' RETURNING subject_id`, uuid.NewString(), tenant).Scan(&gid)
		if err != nil {
			return "", err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO service_account_policy_groups(tenant_id,policy_id,group_id) VALUES($1,$2,$3)`, tenant, id, gid); err != nil {
			return "", err
		}
	}
	for _, group := range in.Groups {
		if strings.TrimSpace(group) == "" || group != strings.TrimSpace(group) {
			return "", ErrServiceInvalid
		}
		var gid string
		err = tx.QueryRowContext(ctx, `INSERT INTO policy_subjects(subject_id,tenant_id,principal_type,external_id,display_name,source)
			SELECT $1::uuid,$2::uuid,'group',$3::text,$3,'directory' WHERE EXISTS(SELECT FROM partner_users u
			WHERE u.active AND jsonb_typeof(u.tags->'groups')='array' AND (u.tags->'groups') ? $3)
			ON CONFLICT(tenant_id,principal_type,external_id) DO UPDATE SET updated_at=now()
			WHERE policy_subjects.status='active' AND policy_subjects.source<>'service_budget' RETURNING subject_id`, uuid.NewString(), tenant, group).Scan(&gid)
		if err == sql.ErrNoRows {
			return "", ErrServiceInvalid
		}
		if err != nil {
			return "", err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO service_account_policy_groups(tenant_id,policy_id,group_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, tenant, id, gid); err != nil {
			return "", err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO service_account_policy_models(tenant_id,policy_id,model_id) SELECT $1,$2,unnest($3::text[])`, tenant, id, pq.Array(in.Models)); err != nil {
		return "", err
	}
	if err = s.auditTx(ctx, tx, actor, "service_account.policy_saved", id, in); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Store) CreateGroupAccount(ctx context.Context, login, request string, in GroupAccountInput) (string, error) {
	return s.SaveGroupAccount(ctx, login, request, "", 0, in)
}

func (s *Store) SaveGroupAccount(ctx context.Context, login, request, id string, revision int64, in GroupAccountInput) (string, error) {
	edit := id != ""
	if edit {
		request = id
	} else {
		id = uuid.NewString()
	}
	if len(in.Managers) == 0 || len(in.Models) == 0 || strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.Purpose) == "" || strings.TrimSpace(in.CostCenter) == "" {
		return "", ErrServiceInvalid
	}
	if in.Dedicated != nil {
		if in.Policy != "" || in.Group != "" || in.CapCents != nil || in.Dedicated.MonthlyCents < 0 || in.Dedicated.MonthlyCents > 999999999999 || in.Dedicated.TokenLimit < 0 || (!edit && in.PolicyRevision != 0) {
			return "", ErrServiceInvalid
		}
	} else if _, err := uuid.Parse(in.Policy); err != nil {
		return "", ErrServiceInvalid
	}
	for _, v := range append(append([]string{request}, in.Managers...), in.DirectManagers...) {
		if _, err := uuid.Parse(v); err != nil {
			return "", ErrServiceInvalid
		}
	}
	for _, v := range in.DirectManagers {
		if !slices.Contains(in.Managers, v) {
			return "", ErrServiceInvalid
		}
	}
	if in.Group == "" {
		in.DirectManagers = in.Managers
	}
	tenant, actor, err := s.personalOwner(ctx, login)
	if err != nil {
		return "", err
	}
	if in.Dedicated != nil {
		opts, e := s.PersonalServiceOptions(ctx, login, false)
		if e != nil {
			return "", e
		}
		if opts.Owner != actor || opts.tenant != tenant {
			return "", ErrServiceOwner
		}
		if e = opts.validate(opts.Revision, PersonalSettings{Models: in.Models, FreeOnly: in.FreeOnly}); e != nil {
			return "", e
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err = serviceAdmin(ctx, tx, tenant, actor); err != nil {
		return "", err
	}
	if in.Dedicated != nil {
		if edit {
			err = tx.QueryRowContext(ctx, `SELECT policy_id FROM service_account_policies WHERE tenant_id=$1 AND dedicated_subject_id=$2`, tenant, id).Scan(&in.Policy)
			if err == sql.ErrNoRows {
				return "", ErrServiceConflict
			}
			if err != nil {
				return "", err
			}
		}
		in.Policy, err = s.savePolicyTx(ctx, tx, tenant, actor, in.Policy, id, ServicePolicyInput{Name: "sa:" + id, MonthlyCents: in.Dedicated.MonthlyCents, TokenLimit: in.Dedicated.TokenLimit, Models: in.Models, FreeOnly: in.FreeOnly, Revision: in.PolicyRevision})
		if err != nil {
			return "", err
		}
		in.PolicyRevision++
	}
	var group string
	var limit int64
	var free bool
	err = tx.QueryRowContext(ctx, `SELECT g.group_id,p.monthly_cents,p.free_only FROM service_account_policies p
		JOIN service_account_policy_groups g USING(tenant_id,policy_id)
		JOIN policy_subjects ps ON ps.subject_id=g.group_id
		WHERE p.tenant_id=$1 AND p.policy_id=$2 AND p.revision=$3 AND p.retired_at IS NULL
		AND ((ps.source='service_budget' AND $4='') OR (ps.source<>'service_budget' AND ps.external_id=$4))
		AND p.dedicated_subject_id IS NOT DISTINCT FROM CASE WHEN $5::boolean THEN $6::uuid END
		AND ps.status='active' FOR SHARE OF p`, tenant, in.Policy, in.PolicyRevision, in.Group, in.Dedicated != nil, id).Scan(&group, &limit, &free)
	if err == sql.ErrNoRows {
		return "", ErrServiceConflict
	}
	if err != nil {
		return "", err
	}
	if in.CapCents != nil && *in.CapCents > limit {
		return "", ErrServiceCapLimit
	}
	if in.CapCents != nil && *in.CapCents < 0 {
		return "", ErrServiceInvalid
	}
	var res sql.Result
	action := "service_account.group_created"
	if edit {
		action = "service_account.group_updated"
		res, err = tx.ExecContext(ctx, `UPDATE service_accounts SET revision=revision+1,policy_id=$4,purpose=$5,cost_center=$6,free_only=$7,monthly_cap_cents=$8
		WHERE tenant_id=$1 AND subject_id=$2 AND owner_id=$3 AND owner_kind='group' AND revision=$9
		AND NOT EXISTS(SELECT FROM service_account_policies q WHERE q.tenant_id=$1 AND q.dedicated_subject_id=$2 AND q.policy_id<>$4)
		AND NOT EXISTS(SELECT FROM service_account_keys WHERE subject_id=$2 AND state IN ('minting','uncertain'))`, tenant, id, group, in.Policy, in.Purpose, in.CostCenter, in.FreeOnly, in.CapCents, revision)
		if err != nil {
			return "", err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return "", ErrServiceConflict
		}
		if _, err = tx.ExecContext(ctx, `UPDATE policy_subjects SET display_name=$3,updated_at=now() WHERE tenant_id=$1 AND subject_id=$2`, tenant, id, in.Name); err != nil {
			return "", err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM service_account_managers WHERE tenant_id=$1 AND subject_id=$2`, tenant, id); err != nil {
			return "", err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM service_account_models WHERE tenant_id=$1 AND subject_id=$2`, tenant, id); err != nil {
			return "", err
		}
	} else {
		if _, err = tx.ExecContext(ctx, `INSERT INTO policy_subjects(subject_id,tenant_id,principal_type,external_id,display_name,status,source)
		VALUES($1,$2,'service_identity',$3,$4,'pending','service_account')`, id, tenant, "sa:"+id, in.Name); err != nil {
			return "", err
		}
		res, err = tx.ExecContext(ctx, `INSERT INTO service_accounts(tenant_id,subject_id,owner_id,owner_kind,policy_id,purpose,cost_center,free_only,monthly_cap_cents,created_by,request_id,request_fingerprint)
		VALUES($1,$2,$3,'group',$4,$5,$6,$7,$8,$9,$10,'group') ON CONFLICT DO NOTHING`,
			tenant, id, group, in.Policy, in.Purpose, in.CostCenter, in.FreeOnly, in.CapCents, actor, request)
		if err != nil {
			return "", err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return "", ErrServiceConflict
		}
	}
	res, err = tx.ExecContext(ctx, `INSERT INTO service_account_managers(tenant_id,subject_id,manager_id,direct_assignment)
		SELECT p.tenant_id,$1,p.subject_id,coalesce(p.subject_id=ANY($5::uuid[]),false)
		FROM policy_subjects p JOIN partner_users u ON u.user_id::text=p.external_id
		WHERE p.tenant_id=$2 AND p.subject_id=ANY($3::uuid[]) AND p.principal_type='partner_user' AND p.status='active'
		AND u.active AND NOT u.key_revocation_pending
		AND EXISTS(SELECT FROM partner_user_logins l WHERE l.user_id=u.user_id AND l.is_current)
		AND (p.subject_id=ANY($5::uuid[]) OR (jsonb_typeof(u.tags->'groups')='array' AND (u.tags->'groups') ? $4))`,
		id, tenant, pq.Array(in.Managers), in.Group, pq.Array(in.DirectManagers))
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); int(n) != len(in.Managers) {
		return "", ErrServiceInvalid
	}
	res, err = tx.ExecContext(ctx, `INSERT INTO service_account_models(tenant_id,subject_id,model_id)
		SELECT m.tenant_id,$1,m.model_id FROM service_account_policy_models m JOIN catalog_models c USING(tenant_id,model_id)
		JOIN model_pricing r ON r.model=m.model_id WHERE m.tenant_id=$2 AND m.policy_id=$3 AND m.model_id=ANY($4)
		AND c.lifecycle='active' AND NOT r.deprecated AND (NOT $5 OR
		(r.input_cost_per_mtok=0 AND r.output_cost_per_mtok=0 AND r.cache_read_cost_per_mtok=0 AND r.cache_write_cost_per_mtok=0))`,
		id, tenant, in.Policy, pq.Array(in.Models), free || in.FreeOnly)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); int(n) != len(in.Models) {
		return "", ErrServiceInvalid
	}
	if err = s.auditTx(ctx, tx, actor, action, id, map[string]any{"policy": in.Policy, "group": group, "revision": fmt.Sprint(in.PolicyRevision), "cost_center": in.CostCenter, "managers": in.Managers, "direct_managers": in.DirectManagers}); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

type ServiceKeyOwner struct {
	Tenant, Actor, Account, Login string
}

type ServiceKeyInfo struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	State      string     `json:"state"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func (s *Store) ServiceKeyOwner(ctx context.Context, login, id string) (ServiceKeyOwner, error) {
	var out ServiceKeyOwner
	if _, err := uuid.Parse(id); err != nil {
		return out, ErrServiceInvalid
	}
	tenant, actor, err := s.personalOwner(ctx, login)
	if err != nil {
		return out, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT a.subject_id,p.external_id FROM service_accounts a
		JOIN policy_subjects p USING(tenant_id,subject_id)
		JOIN policy_subjects o ON o.subject_id=a.owner_id
		JOIN policy_subjects h ON h.subject_id=$3 AND h.tenant_id=a.tenant_id
		JOIN partner_users u ON u.user_id::text=h.external_id AND u.active AND NOT u.key_revocation_pending
		WHERE a.tenant_id=$1 AND a.subject_id=$2 AND p.external_id='sa:'||a.subject_id::text AND
		(a.owner_id=$3 OR (a.owner_kind='group' AND u.role IN ('admin','super_admin')) OR
		 (a.owner_kind='group' AND o.status='active'
		 AND EXISTS(SELECT FROM service_account_managers m WHERE m.tenant_id=$1 AND m.subject_id=a.subject_id AND m.manager_id=$3
		 AND (m.direct_assignment OR (jsonb_typeof(u.tags->'groups')='array' AND (u.tags->'groups') ? o.external_id)))))`,
		tenant, id, actor).Scan(&out.Account, &out.Login)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrServiceOwner
	}
	out.Tenant, out.Actor = tenant, actor
	return out, err
}

func (s *Store) BeginServiceMint(ctx context.Context, m ServiceKeyOwner, op, name string) error {
	if _, err := uuid.Parse(op); err != nil || strings.TrimSpace(name) == "" || len(name) > 128 {
		return ErrServiceInvalid
	}
	var owner, kind, policy, login string
	var models []string
	var free bool
	var cap *int64
	err := s.db.QueryRowContext(ctx, `SELECT a.owner_id,a.owner_kind,COALESCE(a.policy_id::text,''),a.free_only,a.monthly_cap_cents,
		ARRAY(SELECT model_id FROM service_account_models WHERE subject_id=a.subject_id),COALESCE(l.username,'')
		FROM service_accounts a JOIN policy_subjects o ON o.subject_id=a.owner_id
		LEFT JOIN partner_user_logins l ON l.user_id::text=o.external_id AND l.is_current
		WHERE a.tenant_id=$1 AND a.subject_id=$2 AND o.status='active'`, m.Tenant, m.Account).
		Scan(&owner, &kind, &policy, &free, &cap, pq.Array(&models), &login)
	if err != nil {
		return err
	}
	if len(models) == 0 {
		return ErrServiceInvalid
	}
	if kind == PrincipalPartnerUser {
		opts, err := s.PersonalServiceOptions(ctx, login, false)
		if err != nil {
			return err
		}
		if opts.Owner != owner || opts.validate(opts.Revision, PersonalSettings{Models: models, FreeOnly: free, CapCents: cap}) != nil {
			return ErrServiceInvalid
		}
		q, err := s.quotaDecision(ctx, login, false)
		if err != nil {
			return err
		}
		if !q.Enforced {
			return ErrServiceInvalid
		}
	} else {
		var valid bool
		err = s.db.QueryRowContext(ctx, `SELECT count(*)=cardinality($3::text[]) FROM service_account_policies p
			JOIN service_account_policy_models m USING(tenant_id,policy_id)
			JOIN catalog_models c USING(tenant_id,model_id)
			JOIN model_pricing r ON r.model=m.model_id
			WHERE p.tenant_id=$1 AND p.policy_id=$2 AND p.retired_at IS NULL AND c.lifecycle='active' AND NOT r.deprecated
			AND (p.dedicated_subject_id IS NULL OR p.dedicated_subject_id=$5)
			AND m.model_id=ANY($3) AND (NOT (p.free_only OR $4) OR
			(r.input_cost_per_mtok=0 AND r.output_cost_per_mtok=0 AND r.cache_read_cost_per_mtok=0 AND r.cache_write_cost_per_mtok=0))`,
			m.Tenant, policy, pq.Array(models), free, m.Account).Scan(&valid)
		if err != nil {
			return err
		}
		if !valid {
			return ErrServiceInvalid
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize mint and disable. An interrupted mint stays blocked until
	// inventory reconciliation; never dispatch the same operation twice.
	var status string
	if err = tx.QueryRowContext(ctx, `SELECT status FROM policy_subjects WHERE subject_id=$1 AND tenant_id=$2 FOR UPDATE`, m.Account, m.Tenant).Scan(&status); err != nil {
		return err
	}
	if status == "inactive" {
		return ErrServiceConflict
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO service_account_keys(tenant_id,subject_id,operation_id,created_by,name,state)
		SELECT $1::uuid,$2::uuid,$3::uuid,$4::uuid,$5,'minting' WHERE NOT EXISTS
		(SELECT FROM service_account_keys WHERE subject_id=$2 AND state IN ('minting','uncertain','revoking')) ON CONFLICT DO NOTHING`,
		m.Tenant, m.Account, op, m.Actor, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrServiceConflict
	}
	if err = s.auditTx(ctx, tx, m.Actor, "service_account.mint_started", m.Account, map[string]string{"operation": op}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) FinishServiceMint(ctx context.Context, m ServiceKeyOwner, op, keyID string, expiry time.Time) error {
	if _, err := uuid.Parse(keyID); err != nil || !expiry.After(time.Now()) {
		return ErrServiceInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE policy_subjects SET status='active',updated_at=now()
		WHERE tenant_id=$1 AND subject_id=$2 AND status IN ('pending','active')`, m.Tenant, m.Account)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrServiceConflict
	}
	res, err = tx.ExecContext(ctx, `UPDATE service_account_keys SET state='active',key_id=$4,expires_at=$5
		WHERE tenant_id=$1 AND subject_id=$2 AND operation_id=$3 AND state='minting' AND created_by=$6`, m.Tenant, m.Account, op, keyID, expiry, m.Actor)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrServiceConflict
	}
	if err = s.auditTx(ctx, tx, m.Actor, "service_account.minted", m.Account, map[string]string{"key_id": keyID, "operation": op}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) BlockServiceMint(ctx context.Context, m ServiceKeyOwner, op string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE service_account_keys SET state='uncertain'
		WHERE tenant_id=$1 AND subject_id=$2 AND operation_id=$3 AND state IN ('minting','active')`, m.Tenant, m.Account, op)
	return err
}

// Resolve the recorded actor, even after they lose management access. Left
// joins keep a key visible if the creator no longer has a current login.
const serviceKeyCreatorSQL = ` FROM service_account_keys k
 LEFT JOIN policy_subjects creator ON creator.tenant_id=k.tenant_id AND creator.subject_id=k.created_by AND creator.principal_type='partner_user'
 LEFT JOIN partner_user_logins issuer ON issuer.user_id::text=creator.external_id AND issuer.is_current `

func (s *Store) ServiceKeys(ctx context.Context, m ServiceKeyOwner) ([]ServiceKeyInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(k.key_id::text,''),k.name,k.state,k.expires_at,k.last_used_at,
		coalesce(issuer.username,nullif(creator.display_name,''),'Unknown'),k.created_at`+serviceKeyCreatorSQL+`
		WHERE k.tenant_id=$1 AND k.subject_id=$2 ORDER BY k.created_at DESC`, m.Tenant, m.Account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ServiceKeyInfo{}
	for rows.Next() {
		var k ServiceKeyInfo
		if err = rows.Scan(&k.ID, &k.Name, &k.State, &k.ExpiresAt, &k.LastUsedAt, &k.CreatedBy, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) StartServiceRevocation(ctx context.Context, m ServiceKeyOwner, keyID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if keyID == "" {
		if _, err = tx.ExecContext(ctx, `UPDATE policy_subjects SET status='inactive',updated_at=now() WHERE tenant_id=$1 AND subject_id=$2`, m.Tenant, m.Account); err != nil {
			return err
		}
	} else if _, err = uuid.Parse(keyID); err != nil {
		return ErrServiceInvalid
	}
	res, err := tx.ExecContext(ctx, `UPDATE service_account_keys SET state='revoking' WHERE tenant_id=$1 AND subject_id=$2
		AND ($3='' OR key_id::text=$3) AND state IN ('active','revoking')`, m.Tenant, m.Account, keyID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 && keyID != "" {
		return ErrServiceConflict
	}
	if err = s.auditTx(ctx, tx, m.Actor, "service_account.revoke_started", m.Account, map[string]any{"disable": keyID == "", "key_id": keyID}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) FinishServiceRevocation(ctx context.Context, m ServiceKeyOwner, keyID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE service_account_keys SET state='revoked' WHERE tenant_id=$1 AND subject_id=$2 AND key_id=$3 AND state='revoking'`, m.Tenant, m.Account, keyID)
	return err
}

// Resolve only a specific intent with a matching key-service record.
// Absence alone is not proof that an in-flight mint cannot still commit.
func (s *Store) ConfirmServiceRevoked(ctx context.Context, m ServiceKeyOwner, op, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE service_account_keys SET state='revoked',key_id=$4
		WHERE tenant_id=$1 AND subject_id=$2 AND operation_id=$3 AND (key_id IS NULL OR key_id=$4)
		AND state IN ('uncertain','minting','revoking')`, m.Tenant, m.Account, op, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		if err = s.auditTx(ctx, tx, m.Actor, "service_account.reconciled", m.Account, map[string]string{"operation": op, "key_id": id}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

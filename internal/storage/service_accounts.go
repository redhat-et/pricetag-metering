package storage

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/redhat-et/pricetag-metering/internal/identity"
)

//go:embed service_accounts.sql
var serviceAccountSchema string

func IsServiceLogin(login string) bool {
	return identity.IsServiceLogin(login)
}

func (s *Store) migrateServiceAccounts(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, serviceAccountSchema); err != nil {
		return fmt.Errorf("service account schema: %w", err)
	}
	return tx.Commit()
}

var (
	ErrServiceConflict = errors.New("service account options or request changed")
	ErrServiceInvalid  = errors.New("invalid service account settings")
	ErrServiceOwner    = errors.New("active personal owner required")
)

type PersonalSettings struct {
	Name, Purpose string
	Models        []string
	FreeOnly      bool
	CapCents      *int64
}

// createPendingPersonalAccount takes a server-resolved human subject. Read the
// cost center from the directory and reserve the identity in the same transaction
// as its ownership and audit record. No grant, allocation or key is created.
func (s *Store) createPendingPersonalAccount(ctx context.Context, tenant, owner, requestID string, settings PersonalSettings) (string, error) {
	name, purpose := strings.TrimSpace(settings.Name), strings.TrimSpace(settings.Purpose)
	if name == "" || len(name) > 128 || purpose == "" || len(purpose) > 1024 {
		return "", ErrServiceInvalid
	}
	settings.Models = slices.Clone(settings.Models)
	slices.Sort(settings.Models)
	payload, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(payload))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var center string
	err = tx.QueryRowContext(ctx, `
		SELECT COALESCE(u.tags->>'cost_center','')
		FROM policy_subjects p JOIN policy_tenants t USING (tenant_id)
		JOIN partner_users u ON u.user_id::text = p.external_id
		WHERE p.tenant_id=$1 AND p.subject_id=$2 AND p.principal_type='partner_user'
		  AND p.status='active' AND t.status='active' AND u.active AND NOT u.key_revocation_pending
		FOR UPDATE OF p FOR SHARE OF t,u`, tenant, owner).Scan(&center)
	if err != nil {
		return "", fmt.Errorf("resolve active service account owner: %w", err)
	}
	var existing, prior string
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(max(subject_id::text),''), COALESCE(max(request_fingerprint),'') FROM service_accounts
		WHERE tenant_id=$1 AND created_by=$2 AND request_id=$3`, tenant, owner, requestID).Scan(&existing, &prior)
	if err != nil {
		return "", err
	}
	if existing != "" {
		if fingerprint != prior {
			return "", ErrServiceConflict
		}
		return existing, nil
	}
	id := uuid.NewString()
	if _, err = tx.ExecContext(ctx, `INSERT INTO policy_subjects
		(tenant_id,subject_id,principal_type,external_id,display_name,status,source)
		VALUES ($1,$2,'service_identity',$3,$4,'pending','service_account')`,
		tenant, id, "sa:"+id, name); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO service_accounts
		(tenant_id,subject_id,owner_kind,owner_id,created_by,request_id,purpose,cost_center,free_only,monthly_cap_cents,request_fingerprint)
		VALUES ($1,$2,'partner_user',$3,$3,$4,$5,$6,$7,$8,$9)`, tenant, id, owner, requestID, purpose, center, settings.FreeOnly, settings.CapCents, fingerprint); err != nil {
		return "", err
	}
	for _, model := range settings.Models {
		if _, err = tx.ExecContext(ctx, `INSERT INTO service_account_models(tenant_id,subject_id,model_id) VALUES ($1,$2,$3)`, tenant, id, model); err != nil {
			return "", err
		}
	}
	if err = s.auditTx(ctx, tx, owner, "service_account.create_pending", id, map[string]string{"tenant": tenant}); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

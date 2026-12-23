package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

var ErrServiceCapLimit = fmt.Errorf("%w: spending cap exceeds monthly limit", ErrServiceInvalid)

type ServiceModelOption struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	PriceClass string             `json:"price_class"`
	Rates      *ServiceModelRates `json:"usd_per_million_tokens,omitempty"`
}

type ServiceModelRates struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
}

type PersonalOptions struct {
	Owner        string               `json:"owner_subject_id"`
	Revision     string               `json:"options_revision"`
	Models       []ServiceModelOption `json:"models"`
	MonthlyUSD   float64              `json:"monthly_limit_usd"`
	TokenLimit   int64                `json:"token_limit"`
	RemainingUSD *float64             `json:"remaining_usd,omitempty"`
	TokensUsed   *int64               `json:"tokens_used,omitempty"`
	tenant       string
}

func (s *Store) personalOwner(ctx context.Context, login string) (string, string, error) {
	if IsServiceLogin(login) || strings.TrimSpace(login) == "" {
		return "", "", ErrServiceOwner
	}
	u, err := s.PartnerUserByMaaSUsername(ctx, login)
	if errors.Is(err, ErrPartnerUserNotFound) || err == nil && (!u.Active || u.KeyRevocationPending) {
		return "", "", ErrServiceOwner
	}
	if err != nil {
		return "", "", err
	}
	tenant, err := s.EnsureDefaultTenant(ctx)
	if err != nil {
		return "", "", err
	}
	// Use the existing lazy subject sync for newly provisioned users. Verify
	// that the resolved subject belongs to the current login, even if an old
	// alias also matches it.
	subject, _, err := s.ResolvePolicySubjectByUsername(ctx, tenant, login)
	if err != nil {
		return "", "", err
	}
	var current string
	err = s.db.QueryRowContext(ctx, `SELECT p.subject_id FROM policy_subjects p
		JOIN policy_tenants t USING(tenant_id)
		WHERE p.tenant_id=$1 AND p.external_id=$2 AND p.principal_type='partner_user'
		AND t.status='active' AND p.status='active' AND p.subject_id=$3`, tenant, u.UserID, subject).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrServiceOwner
	}
	if err != nil {
		return "", "", err
	}
	return tenant, current, nil
}

func (s *Store) PersonalServiceOptions(ctx context.Context, login string, showUsage bool) (PersonalOptions, error) {
	var out PersonalOptions
	tenant, owner, err := s.personalOwner(ctx, login)
	if err != nil {
		return out, err
	}
	access, err := s.GetEffectiveModelAccess(ctx, tenant, owner, false)
	if err != nil {
		return out, err
	}
	q, err := s.quotaDecision(ctx, login, false)
	if err != nil {
		return out, err
	}
	out = PersonalOptions{Owner: owner, tenant: tenant, Models: []ServiceModelOption{}, MonthlyUSD: q.LimitUSD, TokenLimit: q.TokenLimit}
	rows, err := s.db.QueryContext(ctx, `SELECT c.model_id,COALESCE(NULLIF(c.display_name,''),c.model_id),
		p.model IS NOT NULL,COALESCE(p.input_cost_per_mtok,0),COALESCE(p.output_cost_per_mtok,0),
		COALESCE(p.cache_read_cost_per_mtok,0),COALESCE(p.cache_write_cost_per_mtok,0)
		FROM catalog_models c LEFT JOIN model_pricing p ON p.model=c.model_id AND NOT p.deprecated
		WHERE c.tenant_id=$1 AND c.lifecycle='active' AND c.model_id=ANY($2)
		ORDER BY lower(COALESCE(NULLIF(c.display_name,''),c.model_id)),c.model_id`, tenant, pq.Array(access.EffectiveModels))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	// Spend changes during normal use; only changes to selectable terms
	// should require another confirmation.
	if err = enc.Encode([]any{tenant, owner, access.PolicyVersion, q.LimitUSD, q.TokenLimit, q.Month}); err != nil {
		return out, err
	}
	for rows.Next() {
		var opt ServiceModelOption
		var p ModelPrice
		var priced bool
		if err = rows.Scan(&opt.ID, &opt.Name, &priced, &p.InputCost, &p.OutputCost, &p.CacheReadCost, &p.CacheWriteCost); err != nil {
			return out, err
		}
		p.Model = opt.ID
		opt.PriceClass = "unavailable"
		if free, valid := servicePrice(p); priced && valid {
			opt.PriceClass = "paid"
			if free {
				opt.PriceClass = "free"
			}
			if err = enc.Encode(p); err != nil {
				return out, err
			}
		}
		if err = enc.Encode(opt); err != nil {
			return out, err
		}
		// The rate is already hashed above. Visibility must not change the
		// revision used by save and mint, which reload options without usage.
		if showUsage && opt.PriceClass != "unavailable" {
			opt.Rates = &ServiceModelRates{Input: p.InputCost, Output: p.OutputCost,
				CacheRead: p.CacheReadCost, CacheWrite: p.CacheWriteCost}
		}
		out.Models = append(out.Models, opt)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	slices.SortStableFunc(out.Models, func(a, b ServiceModelOption) int { return strings.Compare(a.PriceClass, b.PriceClass) })
	out.Revision = fmt.Sprintf("%x", hash.Sum(nil))
	if showUsage {
		left := max(0, q.LimitUSD-q.SpentUSD)
		out.RemainingUSD = &left
		out.TokensUsed = &q.TokensUsed
	}
	return out, nil
}

func (s *Store) SavePendingPersonal(ctx context.Context, login, request, revision string, in PersonalSettings) (string, error) {
	if _, err := uuid.Parse(request); err != nil || revision == "" {
		return "", ErrServiceInvalid
	}
	options, err := s.PersonalServiceOptions(ctx, login, false)
	if err != nil {
		return "", err
	}
	if err = options.validate(revision, in); err != nil {
		return "", err
	}
	return s.createPendingPersonalAccount(ctx, options.tenant, options.Owner, request, in)
}

func (options PersonalOptions) validate(revision string, in PersonalSettings) error {
	if options.Revision != revision {
		return ErrServiceConflict
	}
	if in.CapCents != nil && *in.CapCents > int64(math.Round(options.MonthlyUSD*100)) {
		return ErrServiceCapLimit
	}
	if in.CapCents != nil && *in.CapCents < 0 {
		return ErrServiceInvalid
	}
	allowed := map[string]bool{}
	for _, opt := range options.Models {
		allowed[opt.ID] = opt.PriceClass == "free" || (!in.FreeOnly && opt.PriceClass == "paid")
	}
	for _, id := range in.Models {
		if !allowed[id] {
			return ErrServiceInvalid
		}
		delete(allowed, id)
	}
	return nil
}

// The pilot bypasses the decision cache and checks the selection revision
// again when recording admission. Already admitted calls keep their snapshot.
func (s *Store) EditPersonalService(ctx context.Context, login, id string, revision int64, optionsRevision string, settings PersonalSettings) error {
	if _, err := uuid.Parse(id); err != nil || revision < 1 || optionsRevision == "" {
		return ErrServiceInvalid
	}
	opts, err := s.PersonalServiceOptions(ctx, login, false)
	if err != nil {
		return err
	}
	if err = opts.validate(optionsRevision, settings); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A non-nil slice means replace the exact model set, including [].
	models := settings.Models != nil
	res, err := tx.ExecContext(ctx, `UPDATE service_accounts a SET revision=revision+1,
		free_only=CASE WHEN $5 THEN $6 ELSE free_only END,
		monthly_cap_cents=CASE WHEN $5 THEN monthly_cap_cents ELSE $7 END
		FROM policy_subjects p
		WHERE a.tenant_id=$1 AND a.owner_id=$2 AND a.owner_kind='partner_user'
		AND a.subject_id=$3 AND a.revision=$4 AND p.tenant_id=a.tenant_id
		AND p.subject_id=a.subject_id AND p.status IN ('pending','active')
		AND NOT EXISTS(SELECT FROM service_account_keys k WHERE k.subject_id=a.subject_id AND k.state IN ('minting','uncertain'))`, opts.tenant, opts.Owner, id, revision, models, settings.FreeOnly, settings.CapCents)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrServiceConflict
	}
	action := "service_account.cap"
	detail := map[string]any{"revision": revision + 1}
	if models {
		action = "service_account.models"
		detail["models"] = settings.Models
		detail["free_only"] = settings.FreeOnly
		if _, err = tx.ExecContext(ctx, `DELETE FROM service_account_models WHERE tenant_id=$1 AND subject_id=$2`, opts.tenant, id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO service_account_models(tenant_id,subject_id,model_id)
			SELECT $1,$2,unnest($3::text[])`, opts.tenant, id, pq.Array(settings.Models)); err != nil {
			return err
		}
	} else {
		detail["monthly_cap_cents"] = settings.CapCents
	}
	if err = s.auditTx(ctx, tx, opts.Owner, action, id, detail); err != nil {
		return err
	}
	return tx.Commit()
}

type PersonalAccount struct {
	Revision int64        `json:"revision"`
	ID       string       `json:"id"`
	Login    string       `json:"login"`
	Name     string       `json:"display_name"`
	Purpose  string       `json:"purpose"`
	Status   string       `json:"status"`
	FreeOnly bool         `json:"free_only"`
	Cap      *json.Number `json:"monthly_cap_usd"`
	Models   []string     `json:"models"`
}

func (s *Store) ListPersonalAccounts(ctx context.Context, login string) ([]PersonalAccount, error) {
	tenant, owner, err := s.personalOwner(ctx, login)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.revision,a.subject_id,p.external_id,p.display_name,a.purpose,p.status,a.free_only,
		(a.monthly_cap_cents*0.01)::text,ARRAY(SELECT model_id FROM service_account_models m
		WHERE m.tenant_id=a.tenant_id AND m.subject_id=a.subject_id ORDER BY model_id)
		FROM service_accounts a JOIN policy_subjects p USING(tenant_id,subject_id)
		WHERE a.tenant_id=$1 AND a.owner_id=$2 AND a.owner_kind='partner_user'
		ORDER BY a.created_at DESC,a.subject_id`, tenant, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PersonalAccount{}
	for rows.Next() {
		var a PersonalAccount
		if err = rows.Scan(&a.Revision, &a.ID, &a.Login, &a.Name, &a.Purpose, &a.Status, &a.FreeOnly, &a.Cap, pq.Array(&a.Models)); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

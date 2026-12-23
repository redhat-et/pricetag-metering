package storage

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestServiceModelRatesAndFreeOnlyRepricing(t *testing.T) {
	s, ctx := openTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := s.db.ExecContext(ctx, query, args...)
		must(err)
	}
	const login = "rates@example.org"
	tenant, err := s.EnsureDefaultTenant(ctx)
	must(err)
	user := uuid.NewString()
	_, err = s.CreatePartnerUser(ctx, "test", user, map[string]any{"email": login, "first_name": "Test", "last_name": "Rates"})
	must(err)
	owner, err := s.SyncPartnerUserSubject(ctx, tenant, user)
	must(err)
	exec(`UPDATE quota_policy SET default_monthly_usd=100,enforced=true`)
	exec(`INSERT INTO catalog_models(tenant_id,model_id) VALUES ($1,'free'),($1,'paid'),($1,'unknown')`, tenant)
	exec(`INSERT INTO model_pricing(model,provider,input_cost_per_mtok,output_cost_per_mtok,cache_read_cost_per_mtok,cache_write_cost_per_mtok)
		VALUES ('free','fixture',0,0,0,0),('paid','fixture',1.25,4,0.0001,2)`)
	must(s.SetSubjectGrants(ctx, tenant, owner, "test", []string{"paid", "free", "unknown"}))
	opts, err := s.PersonalServiceOptions(ctx, login, true)
	must(err)
	if len(opts.Models) != 3 || opts.Models[0].PriceClass != "free" || opts.Models[0].Rates == nil ||
		*opts.Models[0].Rates != (ServiceModelRates{}) || opts.Models[1].Rates == nil ||
		*opts.Models[1].Rates != (ServiceModelRates{Input: 1.25, Output: 4, CacheRead: 0.0001, CacheWrite: 2}) ||
		opts.Models[2].PriceClass != "unavailable" || opts.Models[2].Rates != nil {
		t.Fatalf("unexpected options: %+v", opts.Models)
	}
	hidden, err := s.PersonalServiceOptions(ctx, login, false)
	must(err)
	if hidden.Revision != opts.Revision || hidden.Models[1].Rates != nil {
		t.Fatal("rate visibility must not affect validation")
	}
	id, err := s.SavePendingPersonal(ctx, login, uuid.NewString(), opts.Revision, PersonalSettings{
		Name: "free agent", Purpose: "test", Models: []string{"free"}, FreeOnly: true,
	})
	must(err)
	m, err := s.ServiceKeyOwner(ctx, login, id)
	must(err)
	op, key := uuid.NewString(), uuid.NewString()
	must(s.BeginServiceMint(ctx, m, op, "test"))
	must(s.FinishServiceMint(ctx, m, op, key, time.Now().Add(time.Hour)))
	check := func(allowed bool) {
		t.Helper()
		stats, err := s.AdmitService(ctx, m.Login, key, "free")
		must(err)
		if stats.Allowed != allowed || (!allowed && (stats.DenyReason != "free_only" || stats.ServiceAdmissionID != "")) {
			t.Fatalf("unexpected admission: %+v", stats)
		}
	}
	check(true)
	exec(`UPDATE model_pricing SET cache_read_cost_per_mtok=0.0001 WHERE model='free'`)
	check(false)
	exec(`UPDATE model_pricing SET cache_read_cost_per_mtok=0 WHERE model='free'`)
	check(true)
}

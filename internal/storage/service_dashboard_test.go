package storage

import (
	"encoding/json"
	"github.com/google/uuid"
	"testing"
	"time"
)

func TestServiceDashboardReconciliation(t *testing.T) {
	s, ctx := openTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, err := s.db.ExecContext(ctx, q, args...); must(err) }
	// Fixtures are timestamped by PostgreSQL, whose clock may be ahead of
	// the test runner when the database runs in a VM.
	var now time.Time
	must(s.db.QueryRowContext(ctx, `SELECT now()`).Scan(&now))
	now = now.UTC()
	start, end := now.Add(-time.Hour), now.Add(time.Hour)
	tenant, err := s.EnsureDefaultTenant(ctx)
	must(err)
	exec(`INSERT INTO catalog_models(tenant_id,model_id) VALUES($1,'fixture')`, tenant)
	exec(`INSERT INTO model_pricing(model,provider,input_cost_per_mtok) VALUES('fixture','fixture',1)`)
	const owner = "owner@example.org"
	const admin = "admin@example.org"
	const manager = "manager@example.org"
	subjects := map[string]string{}
	managerID := uuid.NewString()
	for _, login := range []string{manager, owner, admin} {
		id := uuid.NewString()
		tags := map[string]any{"email": login, "first_name": "Test", "last_name": "User", "groups": []string{"team"}, "country": "US"}
		if login == manager {
			id = managerID
		}
		if login == owner {
			tags["manager_uuid"] = managerID
		}
		_, err = s.CreatePartnerUser(ctx, "test", id, tags)
		must(err)
		if login == admin {
			exec(`UPDATE partner_users SET role='super_admin' WHERE user_id=$1`, id)
		}
		subjects[login], err = s.SyncPartnerUserSubject(ctx, tenant, id)
		must(err)
		must(s.SetSubjectGrants(ctx, tenant, subjects[login], "test", []string{"fixture"}))
	}
	exec(`UPDATE partner_users SET tags=tags||'{"cost_center":"DEV","cost_center_description":"Engineering"}'::jsonb`)
	for _, login := range []string{owner, manager, admin} {
		raw, err := s.DashboardServiceData(ctx, login, true, start)
		must(err)
		var data struct {
			Centers []struct{ Code, Description string }
			Members []struct{ Display string }
		}
		must(json.Unmarshal(raw, &data))
		if login == admin {
			if len(data.Centers) != 1 || data.Centers[0].Code != "DEV" || data.Centers[0].Description != "Engineering" ||
				len(data.Members) != 3 || data.Members[0].Display != "Test User" {
				t.Fatal("missing or duplicate directory options")
			}
		} else if data.Centers != nil || data.Members != nil {
			t.Fatal("admin directory options visible to non-admin")
		}
	}
	exec(`INSERT INTO usage_events(event_id,username,model,cost_usd,timestamp) VALUES('direct',$1,'fixture',20,now())`, owner)
	policy, err := s.SaveServicePolicy(ctx, admin, "", ServicePolicyInput{Name: "pool", Groups: []string{"team"}, Models: []string{"fixture"}, MonthlyCents: 10000})
	must(err)
	ids := map[string]string{}
	for name, cost := range map[string]int{"CI": 5, "bot": 3, "unused": 0, "group": 4} {
		var id string
		if name == "group" {
			id, err = s.CreateGroupAccount(ctx, admin, uuid.NewString(), GroupAccountInput{Policy: policy, PolicyRevision: 1, Group: "team", Name: name, Purpose: "test", CostCenter: "TEST", Managers: []string{subjects[admin]}, Models: []string{"fixture"}})
		} else {
			id, err = s.createPendingPersonalAccount(ctx, tenant, subjects[owner], uuid.NewString(), PersonalSettings{Name: name, Purpose: "test", Models: []string{"fixture"}})
		}
		must(err)
		ids[name] = id
		if cost == 0 {
			rows, err := s.ServiceUsage(ctx, owner, id, start, end)
			must(err)
			if len(rows) != 0 {
				t.Fatal("unexpected usage")
			}
			if s.DisablePendingService(ctx, manager, id, 1) == nil {
				t.Fatal("team monitor disabled account")
			}
			must(s.DisablePendingService(ctx, owner, id, 1))
			continue
		}
		exec(`INSERT INTO service_account_keys(tenant_id,subject_id,operation_id,created_by,key_id,name,state)
   SELECT tenant_id,subject_id,gen_random_uuid(),created_by,gen_random_uuid(),'fixture','revoked' FROM service_accounts WHERE subject_id=$1`, id)
		exec(`WITH settled AS (INSERT INTO service_admissions(admission_id,tenant_id,subject_id,key_id,payer_id,payer_login,owner_kind,cost_center,selection_revision,policy_revision,model,input_cost_per_mtok,output_cost_per_mtok,cache_read_cost_per_mtok,cache_write_cost_per_mtok,event_id,settled_at,spent_usd,tokens)
   SELECT gen_random_uuid(),a.tenant_id,a.subject_id,k.key_id,coalesce(a.policy_id,a.owner_id),coalesce('sa-policy:'||a.tenant_id||':'||a.policy_id,$2),a.owner_kind,a.cost_center,1,1,'fixture',1,0,0,0,$3,now(),$4,1 FROM service_accounts a JOIN service_account_keys k USING(tenant_id,subject_id) WHERE a.subject_id=$1 RETURNING *)
   INSERT INTO usage_events(event_id,username,model,cost_usd,timestamp) SELECT event_id,payer_login,model,spent_usd,settled_at FROM settled`, id, owner, name, cost)
		exec(`UPDATE usage_events SET user_agent='opencode/test',prompt_tokens=1 WHERE event_id=$1`, name)
		for _, login := range []string{owner, manager, admin} {
			rows, err := s.ServiceUsage(ctx, login, id, start, end)
			if name == "group" && login != admin {
				if err != ErrServiceOwner {
					t.Fatal("unassigned group visible")
				}
				continue
			}
			must(err)
			if len(rows) != 1 || rows[0]["tool"] != "OpenCode" || rows[0]["input"] != float64(1) || rows[0]["spend"] != float64(cost) || rows[0]["user_agent"] != nil {
				t.Fatalf("usage: %v", rows)
			}
		}
	}
	for _, tc := range []struct {
		mode     string
		selected []string
		want     float64
		count    int
	}{
		{"both", nil, 28, 3}, {"user", nil, 20, 1}, {"sa", nil, 8, 2}, {"sa", []string{ids["CI"]}, 5, 1},
		{"sa", []string{ids["CI"], ids["bot"]}, 8, 2}, {"sa", []string{ids["group"]}, 0, 0},
	} {
		data, err := s.MyActorUsage(ctx, owner, []string{owner}, tc.mode, tc.selected, start, end)
		must(err)
		var report struct {
			Daily []struct {
				Cost float64 `json:"total_cost_usd"`
			}
			Recent []json.RawMessage
		}
		must(json.Unmarshal(data, &report))
		var total float64
		for _, d := range report.Daily {
			total += d.Cost
		}
		if total != tc.want || len(report.Recent) != tc.count {
			t.Fatalf("%s: %s", tc.mode, data)
		}
	}
	for login, want := range map[string]int{owner: 3, manager: 0, admin: 1} {
		data, err := s.MyServiceInventory(ctx, login)
		must(err)
		var inventory struct{ Accounts []json.RawMessage }
		must(json.Unmarshal(data, &inventory))
		if len(inventory.Accounts) != want {
			t.Fatalf("%s inventory: %s", login, data)
		}
	}
	check := func(login string, count, total int) {
		t.Helper()
		raw, err := s.DashboardServiceData(ctx, login, true, time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC))
		must(err)
		var d struct {
			Direct   float64
			Accounts []struct {
				Manage bool
				Usage  []struct{ Spend float64 }
			}
		}
		must(json.Unmarshal(raw, &d))
		sum := d.Direct
		for _, a := range d.Accounts {
			if login == manager && a.Manage {
				t.Fatal("monitor granted management")
			}
			for _, u := range a.Usage {
				sum += u.Spend
			}
		}
		if len(d.Accounts) != count || sum != float64(total) {
			t.Fatalf("%s: %d accounts, $%v", login, len(d.Accounts), sum)
		}
	}
	check(owner, 3, 28)
	check(manager, 3, 28)
	check(admin, 4, 32)

	// A dedicated policy must never be reusable, even if the caller knows
	// its ID. Failed creation and stale edits must roll back the policy too.
	solo := GroupAccountInput{Name: "worker", Purpose: "test", CostCenter: "DEV", Managers: []string{subjects[admin]}, Models: []string{"fixture"}, Dedicated: &DedicatedBudget{MonthlyCents: 3000, TokenLimit: 12345}}
	request := uuid.NewString()
	soloID, err := s.CreateGroupAccount(ctx, admin, request, solo)
	must(err)
	if _, err = s.CreateGroupAccount(ctx, admin, request, solo); err != ErrServiceConflict {
		t.Fatalf("duplicate create: %v", err)
	}
	var payer string
	must(s.db.QueryRowContext(ctx, `SELECT policy_id FROM service_account_policies WHERE dedicated_subject_id=$1`, soloID).Scan(&payer))
	other := solo
	other.Policy, other.PolicyRevision, other.Dedicated = payer, 1, nil
	if _, err = s.CreateGroupAccount(ctx, admin, uuid.NewString(), other); err != ErrServiceConflict {
		t.Fatalf("reused dedicated policy: %v", err)
	}
	shared := ServicePolicyInput{Name: "shared", MonthlyCents: 2000, Models: solo.Models, Revision: 1}
	if _, err = s.SaveServicePolicy(ctx, admin, payer, shared); err != ErrServiceConflict {
		t.Fatalf("changed dedicated policy via shared endpoint: %v", err)
	}
	shared.Revision = 0
	other.Policy, err = s.SaveServicePolicy(ctx, admin, "", shared)
	must(err)
	if _, err = s.SaveGroupAccount(ctx, admin, "", soloID, 1, other); err != ErrServiceConflict {
		t.Fatalf("replaced dedicated payer: %v", err)
	}
	solo.PolicyRevision = 1
	solo.Dedicated.MonthlyCents = 2500
	if _, err = s.SaveGroupAccount(ctx, admin, "", soloID, 99, solo); err != ErrServiceConflict {
		t.Fatalf("stale edit: %v", err)
	}
	_, err = s.SaveGroupAccount(ctx, admin, "", soloID, 1, solo)
	must(err)
	var count int
	must(s.db.QueryRowContext(ctx, `SELECT count(*) FROM service_account_policies WHERE dedicated_subject_id IS NOT NULL`).Scan(&count))
	if count != 1 {
		t.Fatal("orphaned policy")
	}
	must(s.db.QueryRowContext(ctx, `SELECT count(*) FROM service_account_policies WHERE policy_id=$1 AND dedicated_subject_id=$2 AND monthly_cents=2500 AND monthly_tokens=12345 AND revision=2`, payer, soloID).Scan(&count))
	if count != 1 {
		t.Fatal("dedicated payer changed on edit")
	}
	raw, err := s.DashboardServiceData(ctx, admin, true, start)
	must(err)
	var view struct{ Policies []struct{ ID string } }
	must(json.Unmarshal(raw, &view))
	if len(view.Policies) != 2 {
		t.Fatal("unexpected shared policies")
	}
	for _, p := range view.Policies {
		if p.ID == payer {
			t.Fatal("dedicated policy offered for sharing")
		}
	}
	previous := time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, time.UTC)
	raw, err = s.DashboardServiceData(ctx, owner, true, previous)
	must(err)
	var historical struct {
		Direct   float64
		Accounts []struct {
			Current float64 `json:"current_spend"`
			Usage   []json.RawMessage
		}
	}
	must(json.Unmarshal(raw, &historical))
	current := 0.0
	for _, a := range historical.Accounts {
		current += a.Current
		if len(a.Usage) > 0 {
			t.Fatal("current spend leaked into previous period")
		}
	}
	if historical.Direct != 0 || current != 8 {
		t.Fatalf("historical direct %v, current SA spend %v", historical.Direct, current)
	}
	exec(`INSERT INTO dashboard_blocked_countries(country,added_by) VALUES('US','test') ON CONFLICT DO NOTHING`)
	exec(`UPDATE partner_users SET tags=tags||'{"country":"CA"}'::jsonb WHERE user_id=$1`, managerID)
	check(manager, 0, 0)
	check(admin, 5, 32)

	// An explicit account assignment does not grant access to other accounts
	// on the same policy. Existing group-bound assignments still require membership.
	exec(`UPDATE partner_users SET tags=tags-'groups' WHERE user_id=$1`, managerID)
	in := GroupAccountInput{Policy: policy, PolicyRevision: 1, Group: "team", Name: "direct", Purpose: "test",
		CostCenter: "DEV", Managers: []string{subjects[manager]}, Models: []string{"fixture"}}
	if _, err := s.CreateGroupAccount(ctx, admin, uuid.NewString(), in); err != ErrServiceInvalid {
		t.Fatalf("missing explicit assignment: %v", err)
	}
	in.DirectManagers = in.Managers
	if _, err := s.CreateGroupAccount(ctx, owner, uuid.NewString(), in); err != ErrServiceOwner {
		t.Fatalf("non-admin assignment: %v", err)
	}
	id, err := s.CreateGroupAccount(ctx, admin, uuid.NewString(), in)
	must(err)
	if _, err = s.ServiceKeyOwner(ctx, manager, ids["group"]); err != ErrServiceOwner {
		t.Fatal("assignment extended to unrelated account")
	}
	m, err := s.ServiceKeyOwner(ctx, manager, id)
	must(err)
	op, key := uuid.NewString(), uuid.NewString()
	must(s.BeginServiceMint(ctx, m, op, "direct"))
	must(s.FinishServiceMint(ctx, m, op, key, end))
	checkCreator := func() {
		t.Helper()
		adminOwner, err := s.ServiceKeyOwner(ctx, admin, id)
		must(err)
		keys, err := s.ServiceKeys(ctx, adminOwner)
		must(err)
		if len(keys) != 1 || keys[0].CreatedBy != manager || keys[0].CreatedAt.IsZero() {
			t.Fatal("key issuer or creation date missing from managed account")
		}
		raw, err := s.MyServiceInventory(ctx, admin)
		must(err)
		var inventory struct {
			Accounts []struct {
				ID   string
				Keys []struct {
					CreatedBy string `json:"created_by"`
				}
			}
		}
		must(json.Unmarshal(raw, &inventory))
		for _, a := range inventory.Accounts {
			if a.ID == id && len(a.Keys) == 1 && a.Keys[0].CreatedBy == manager {
				return
			}
		}
		t.Fatal("other manager cannot see issuer in My keys")
	}
	checkCreator()
	stats, err := s.AdmitService(ctx, m.Login, key, "fixture")
	must(err)
	if !stats.Allowed {
		t.Fatalf("active assigned manager: %s", stats.DenyReason)
	}
	exec(`UPDATE partner_users SET active=false WHERE user_id=$1`, managerID)
	checkCreator()
	stats, err = s.AdmitService(ctx, m.Login, key, "fixture")
	must(err)
	if stats.Allowed {
		t.Fatal("inactive last manager must block inference")
	}
}

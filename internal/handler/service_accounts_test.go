package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/redhat-et/pricetag-metering/internal/config"
	"github.com/redhat-et/pricetag-metering/internal/storage"
)

func TestPersonalServicePreview(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("requires postgres")
	}
	s, db := openFreshStoreWithAdmin(t, dsn)
	ctx := t.Context()
	tenant, err := s.EnsureDefaultTenant(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const alice = "alice@example.org"
	const bob = "bob@example.org"
	const origin = "https://dashboard.example.org"
	var user string
	for _, login := range []string{bob, alice} {
		user = uuid.NewString()
		if _, err = s.CreatePartnerUser(ctx, "admin", user, map[string]any{"email": login, "first_name": "Test", "last_name": "User"}); err != nil {
			t.Fatal(err)
		}
		subject, err := s.SyncPartnerUserSubject(ctx, tenant, user)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.SetSubjectGrants(ctx, tenant, subject, "admin", []string{"paid", "free", "missing", "hidden"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.SetPartnerUserModelAllowlist(ctx, "admin", user, []string{"paid", "free", "missing"}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO catalog_models(tenant_id,model_id,display_name) VALUES ($1,'free','Zulu'),($1,'paid','Alpha'),($1,'missing','Beta'),($1,'hidden','Hidden')`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE quota_policy SET default_monthly_usd=100;
		INSERT INTO model_pricing(model,provider,cache_read_cost_per_mtok) VALUES ('free','test',0),('paid','test',1),('hidden','test',0)`); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{UserHeader: "X-User", GroupsHeader: "X-Groups"}
	auth := NewAuthHandler(cfg)
	h := &AdminHandler{cfg: cfg, store: s}
	handle := auth.RequireAuth(RequireBrowserOrigin(origin, h.PersonalServiceAccounts(nil)))
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/service-accounts", handle)
	mux.HandleFunc("/api/v1/service-accounts/options", handle)
	mux.HandleFunc("PUT /api/v1/service-accounts/{id}/models", handle)
	mux.HandleFunc("PUT /api/v1/service-accounts/{id}/cap", handle)
	key := uuid.NewString()
	call := func(login, path, body, site string, want int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
			if path != "" {
				method = "PUT"
			}
		}
		r := httptest.NewRequest(method, origin+"/api/v1/service-accounts"+path, strings.NewReader(body))
		r.Header.Set("Origin", site)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", key)
		if login != "" {
			c := httptest.NewRecorder()
			if !auth.setCookie(c, login, nil, "", "oidc") {
				t.Fatal("session setup")
			}
			r.AddCookie(c.Result().Cookies()[0])
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d want %d: %s", w.Code, want, w.Body)
		}
		return strings.TrimSpace(w.Body.String())
	}
	call("", "/options", "", origin, 302)
	var opts storage.PersonalOptions
	if err = json.Unmarshal([]byte(call(alice, "/options", "", origin, 200)), &opts); err != nil {
		t.Fatal(err)
	}
	if len(opts.Models) != 3 || opts.Models[0].ID != "free" || opts.Models[1].PriceClass != "paid" || opts.Models[2].PriceClass != "unavailable" || opts.RemainingUSD != nil || opts.TokensUsed != nil {
		t.Fatalf("options: %+v", opts)
	}
	body := fmt.Sprintf(`{"owner_type":"personal","display_name":"CI","purpose":"builds","models":["free"],"free_only":true,"monthly_cap_usd":20.01,"options_revision":%q}`, opts.Revision)
	call(alice, "", body, "", 403)
	call(alice, "", body, "https://other.example.org", 403)
	call(alice, "", strings.Replace(body, `"purpose"`, `"owner_subject_id":"other","purpose"`, 1), origin, 400)
	for _, bad := range []string{"paid", "missing", "hidden", "Free"} {
		call(alice, "", strings.Replace(body, `"free"`, fmt.Sprintf("%q", bad), 1), origin, 400)
	}
	if !strings.Contains(call(alice, "", strings.Replace(body, "20.01", "100.01", 1), origin, 400), "exceeds the monthly limit") {
		t.Fatal("missing cap limit explanation")
	}
	for _, bad := range []string{"20.001", "-1", `"20"`} {
		call(alice, "", strings.Replace(body, "20.01", bad, 1), origin, 400)
	}
	first := call(alice, "", body, origin, 200)
	if call(alice, "", body, origin, 200) != first {
		t.Fatal("retry changed identity")
	}
	call(alice, "", strings.Replace(body, "CI", "different", 1), origin, 409)
	list := call(alice, "", "", origin, 200)
	if !strings.Contains(list, `"monthly_cap_usd":20.01`) || !strings.Contains(list, `"status":"pending"`) || !strings.Contains(list, `"models":["free"]`) {
		t.Fatal(list)
	}
	if got := call(bob, "", "", origin, 200); got != "[]" {
		t.Fatal(got)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err = json.Unmarshal([]byte(first), &created); err != nil {
		t.Fatal(err)
	}
	base := "/" + created.ID
	change := func(revision int, fields string) string {
		return fmt.Sprintf(`{"options_revision":%q,"revision":%d,%s}`, opts.Revision, revision, fields)
	}
	call(alice, base+"/models", change(1, `"models":["paid"],"free_only":true`), origin, 400)
	call(alice, base+"/cap", change(1, `"monthly_cap_usd":0`), origin, 200)
	call(alice, base+"/cap", change(1, `"monthly_cap_usd":null`), origin, 409)
	call(alice, base+"/models", change(2, `"models":[],"free_only":false`), origin, 200)
	list = call(alice, "", "", origin, 200)
	if !strings.Contains(list, `"revision":3`) || !strings.Contains(list, `"models":[]`) || !strings.Contains(list, `"monthly_cap_usd":0.00`) {
		t.Fatal(list)
	}
	call(alice, base+"/cap", change(3, `"monthly_cap_usd":null`), origin, 200)
	if !strings.Contains(call(alice, "", "", origin, 200), `"monthly_cap_usd":null`) {
		t.Fatal("cap not cleared")
	}
	var bobOpts storage.PersonalOptions
	if err = json.Unmarshal([]byte(call(bob, "/options", "", origin, 200)), &bobOpts); err != nil {
		t.Fatal(err)
	}
	call(bob, base+"/cap", strings.Replace(change(4, `"monthly_cap_usd":1`), opts.Revision, bobOpts.Revision, 1), origin, 409)
	if _, err = db.Exec(`UPDATE model_pricing SET cache_write_cost_per_mtok=1 WHERE model='free'`); err != nil {
		t.Fatal(err)
	}
	key = uuid.NewString()
	call(alice, "", body, origin, 409)
}

func TestReservedServiceAccountDenial(t *testing.T) {
	for _, name := range []string{"sa:ci", "SA%3Aci"} {
		r := httptest.NewRequest("GET", "/api/v1/customers/"+name+"/entitlements?model=free", nil)
		w := httptest.NewRecorder()
		new(EntitlementsHandler).HandleEntitlement(w, r)
		var stats storage.UsageStats
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &stats) != nil || stats.Allowed || stats.HasAccess || stats.ModelAllowed || stats.DenyReason != storage.PolicyReasonModelNotAllowed {
			t.Fatalf("expected explicit denial, got %d %s", w.Code, w.Body)
		}
	}
	for _, pair := range [][2]string{{"sa:ci", ""}, {"admin", "SA:ci"}} {
		w := httptest.NewRecorder()
		if new(AuthHandler).setCookie(w, pair[0], nil, pair[1], "api_key") || w.Code != 403 || w.Header().Get("Set-Cookie") != "" {
			t.Fatal("reserved account session")
		}
	}
}

package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redhat-et/pricetag-metering/internal/config"
	"github.com/redhat-et/pricetag-metering/internal/maasapi"
	"github.com/redhat-et/pricetag-metering/internal/storage"
)

// Opt in only with the local enmaas-api test database and loopback server.
func TestServicePilotLocal(t *testing.T) {
	if os.Getenv("LOCAL_SA_PILOT") != "1" || os.Getenv("DATABASE_URL") == "" {
		t.Skip("requires isolated local key service")
	}
	const base = "http://127.0.0.1:55490"
	const owner = "pilot@example.org"
	ctx := t.Context()
	s, db := openFreshStoreWithAdmin(t, os.Getenv("DATABASE_URL"))
	tenant, err := s.EnsureDefaultTenant(ctx)
	if err != nil {
		t.Fatal(err)
	}
	uid := uuid.NewString()
	if _, err = s.CreatePartnerUser(ctx, "admin", uid, map[string]any{"email": owner, "first_name": "Stage", "last_name": "Tester", "groups": []string{"team"}}); err != nil {
		t.Fatal(err)
	}
	subj, err := s.SyncPartnerUserSubject(ctx, tenant, uid)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetSubjectGrants(ctx, tenant, subj, "admin", []string{"paid", "free", "hosted-unselected"}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO catalog_models(tenant_id,model_id) VALUES ($1,'paid'),($1,'free'),($1,'hosted-unselected')`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE quota_policy SET default_monthly_usd=100,enforced=true;
		INSERT INTO model_pricing(model,provider,input_cost_per_mtok) VALUES ('paid','fixture',30),('free','hosted',0),('hosted-unselected','hosted',0)`); err != nil {
		t.Fatal(err)
	}
	opts, err := s.PersonalServiceOptions(ctx, owner, true)
	if err != nil {
		t.Fatal(err)
	}
	cap := int64(2000)
	id, err := s.SavePendingPersonal(ctx, owner, uuid.NewString(), opts.Revision, storage.PersonalSettings{Name: "CI", Purpose: "test", Models: []string{"paid", "free"}, CapCents: &cap})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{ServiceAccountPilot: true, ServiceAccountPilotUsers: []string{owner}, PartnerUserKeyGroup: "GE", UserHeader: "X-User", GroupsHeader: "X-Groups"}
	h := NewAdminHandler(nil, maasapi.NewClient(base, "models-as-a-service"), cfg)
	h.SetStore(s)
	auth := NewAuthHandler(cfg)
	const origin = "https://dashboard.example.org"
	c := httptest.NewRecorder()
	if !auth.setCookie(c, owner, nil, "", "oidc") {
		t.Fatal("fixture session")
	}
	mux := http.NewServeMux()
	for _, pattern := range []string{"POST /{id}/keys", "DELETE /{id}/keys/{key}", "POST /{id}/disable"} {
		mux.HandleFunc(pattern, auth.RequireAuth(RequireBrowserOrigin(origin, h.HandleServiceKeys)))
	}
	call := func(method, path, op string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, origin+"/"+id+path, strings.NewReader(`{"name":"test"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.Header.Set("Idempotency-Key", op)
		req.AddCookie(c.Result().Cookies()[0])
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d", method, path, w.Code, want)
		}
		return w.Body.Bytes()
	}
	var lastKey string
	mint := func() string {
		t.Helper()
		op := uuid.NewString()
		var out struct{ ID, Key string }
		if json.Unmarshal(call("POST", "/keys", op, 200), &out) != nil || out.Key == "" {
			t.Fatal("missing one-time key")
		}
		call("POST", "/keys", op, 409)
		payload, _ := json.Marshal(map[string]string{"key": out.Key})
		resp, err := http.Post(base+"/internal/v1/api-keys/validate", "application/json", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var v struct {
			Valid           bool
			Username, KeyID string
		}
		if json.NewDecoder(resp.Body).Decode(&v) != nil || !v.Valid || v.Username != "sa:"+id || v.KeyID != out.ID {
			t.Fatal("identity mismatch")
		}
		lastKey = out.Key
		return out.ID
	}
	check := func(key, model string, allow bool) string {
		t.Helper()
		stats, err := s.AdmitService(ctx, "sa:"+id, key, model)
		if err != nil || stats.Allowed != allow || (stats.ServiceAdmissionID != "") != allow {
			t.Fatalf("decision: %v reason=%s allow=%v", err, stats.DenyReason, stats.Allowed)
		}
		return stats.ServiceAdmissionID
	}
	// Fail only the mapping write, after the registry has minted a real key.
	// The response must contain no secret; the registry must show revocation.
	if _, err = db.Exec(`ALTER TABLE service_account_keys ADD CONSTRAINT simulate_record_failure CHECK(state<>'active')`); err != nil {
		t.Fatal(err)
	}
	failed := uuid.NewString()
	if bytes.Contains(call("POST", "/keys", failed, 503), []byte(`"key"`)) {
		t.Fatal("failed recording exposed credential")
	}
	call("POST", "/keys", failed, 409)
	if _, err = db.Exec(`ALTER TABLE service_account_keys DROP CONSTRAINT simulate_record_failure`); err != nil {
		t.Fatal(err)
	}
	inventory, err := h.maasClient.ListUserAPIKeys(ctx, "sa:"+id, "GE")
	if err != nil || len(inventory) != 1 || inventory[0].Status != "revoked" {
		t.Fatalf("mint compensation did not revoke key: %v", err)
	}
	first := mint()
	wantRemaining := 70.0
	if binary := os.Getenv("LOCAL_SA_PRAXIS"); binary != "" {
		testPilotGateway(t, s, cfg, binary, lastKey, uid, owner)
		// Two paid gateway responses with ten input tokens at $30 per million.
		wantRemaining -= 0.0006
	}
	check(first, "other", false)
	admission := check(first, "paid", true)
	second := mint()
	call("DELETE", "/keys/"+first, "", 204)
	check(first, "paid", false)
	if _, err = db.Exec(`UPDATE model_pricing SET input_cost_per_mtok=99 WHERE model='paid'`); err != nil {
		t.Fatal(err)
	}
	event := fmt.Sprintf(`{"specversion":"1.0","source":"pilot","type":"inference.usage","id":%q,"time":%q,"data":{"user":%q,"model":"paid","prompt_tokens":1000000,"service_admission_id":%q}}`, uuid.NewString(), time.Now().UTC().Format(time.RFC3339), "sa:"+id, admission)
	for range 2 {
		r := httptest.NewRequest("POST", "/api/v1/events", strings.NewReader(event))
		w := httptest.NewRecorder()
		NewEventsHandler(s).HandleEvent(w, r)
		if w.Code != 204 {
			t.Fatalf("settlement: %d", w.Code)
		}
	}
	check(second, "paid", false)
	check(second, "free", true)
	opts, err = s.PersonalServiceOptions(ctx, owner, true)
	if err != nil || opts.RemainingUSD == nil || math.Abs(*opts.RemainingUSD-wantRemaining) > 1e-8 {
		t.Fatalf("expected owner balance %v: %v %+v", wantRemaining, err, opts)
	}
	if err = s.EditPersonalService(ctx, owner, id, 1, opts.Revision, storage.PersonalSettings{Models: []string{"free"}, FreeOnly: true}); err != nil {
		t.Fatal(err)
	}
	check(second, "paid", false)
	if _, err = db.Exec(`UPDATE model_pricing SET cache_read_cost_per_mtok=1 WHERE model='free'`); err != nil {
		t.Fatal(err)
	}
	check(second, "free", false)
	if _, err = db.Exec(`UPDATE model_pricing SET cache_read_cost_per_mtok=0 WHERE model='free'`); err != nil {
		t.Fatal(err)
	}
	check(second, "free", true)
	if _, err = s.SetPartnerUserModelAllowlist(ctx, "admin", uid, []string{}); err != nil {
		t.Fatal(err)
	}
	check(second, "free", false)
	// Loss of the registry must never turn disable into a successful no-op.
	registry := h.maasClient
	unavailable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	h.maasClient = maasapi.NewClient(unavailable.URL, "models-as-a-service")
	call("POST", "/disable", "", 503)
	unavailable.Close()
	h.maasClient = registry
	check(second, "free", false)
	call("POST", "/disable", "", 204)
	check(second, "free", false)
	policy := storage.ServicePolicyInput{Name: "shared", MonthlyCents: 10000, Groups: []string{"team"}, Models: []string{"paid", "free"}}
	if _, err = s.SaveServicePolicy(ctx, owner, "", policy); err != storage.ErrServiceOwner && err != storage.ErrServiceInvalid {
		t.Fatal("non-admin policy")
	}
	if _, err = db.Exec(`DELETE FROM partner_user_model_allowlists; UPDATE partner_users SET role='admin'; UPDATE model_pricing SET input_cost_per_mtok=30 WHERE model='paid'`); err != nil {
		t.Fatal(err)
	}
	pid, err := s.SaveServicePolicy(ctx, owner, "", policy)
	if err != nil {
		t.Fatal(err)
	}
	group := storage.GroupAccountInput{Policy: pid, PolicyRevision: 1, Group: "team", Managers: []string{subj}, Models: []string{"paid", "free"}, Name: "CI", Purpose: "build", CostCenter: "CC"}
	groupOne, err := s.CreateGroupAccount(ctx, owner, uuid.NewString(), group)
	if err != nil {
		t.Fatal(err)
	}
	groupTwo, err := s.CreateGroupAccount(ctx, owner, uuid.NewString(), group)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE partner_users SET role='user'`); err != nil {
		t.Fatal(err)
	}
	id = groupOne
	one := mint()
	decision := check(one, "paid", true)
	if err = s.InsertEvent(ctx, storage.UsageEvent{EventID: uuid.NewString(), Timestamp: time.Now(), Username: "sa:" + id, ServiceAdmissionID: decision, Model: "paid", PromptTokens: 1000000, TotalTokens: 1000000}); err != nil {
		t.Fatal(err)
	}
	id = groupTwo
	two := mint()
	check(two, "paid", true)
	var shared int
	if err = db.QueryRow(`SELECT (p.monthly_cents/100-COALESCE(sum(a.spent_usd),0))::int FROM service_account_policies p
		JOIN service_admissions a ON a.payer_id=p.policy_id WHERE p.policy_id=$1 GROUP BY p.monthly_cents`, pid).Scan(&shared); err != nil || shared != 70 {
		t.Fatalf("shared group headroom=%d: %v", shared, err)
	}
	if _, err = db.Exec(`UPDATE partner_users SET role='admin'`); err != nil {
		t.Fatal(err)
	}
	policy.MonthlyCents = 2000
	policy.Revision = 1
	if _, err = s.SaveServicePolicy(ctx, owner, pid, policy); err != nil {
		t.Fatal(err)
	}
	check(two, "paid", false)
	check(two, "free", true)
	id = groupOne
	check(one, "paid", false)
	opts, err = s.PersonalServiceOptions(ctx, owner, true)
	if err != nil || opts.RemainingUSD == nil || math.Abs(*opts.RemainingUSD-wantRemaining) > 1e-8 {
		t.Fatal("group spend charged manager")
	}
	if _, err = db.Exec(`UPDATE partner_users SET tags=tags-'groups',role='user'`); err != nil {
		t.Fatal(err)
	}
	check(one, "free", false)
	call("POST", "/disable", "", 403)
	if _, err = db.Exec(`UPDATE partner_users SET role='admin'`); err != nil {
		t.Fatal(err)
	}
	call("POST", "/disable", "", 204)
	id = groupTwo
	call("POST", "/disable", "", 204)
}

func testPilotGateway(t *testing.T, s *storage.Store, cfg config.Config, binary, key, uid, owner string) {
	t.Helper()
	var calls atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("client credential reached provider")
		}
		w.Header().Set("Content-Type", "application/json")
		var input struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		fmt.Fprintf(w, `{"id":"fixture","object":"chat.completion","model":%q,"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`, input.Model)
	}))
	defer provider.Close()
	cfg.M2MAuthRequired = true
	cfg.M2MSharedSecret = uuid.NewString()
	cfg.ModelAccessEnforcement = "enforce"
	cfg.ModelPolicyAPISecrets = []string{uuid.NewString()}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/model-policies/users/", RequirePartnerAPIAuthAny(cfg.ModelPolicyAPISecrets, NewUserModelPolicyHandler(s).HandleUserModelPolicy))
	mux.HandleFunc("/api/v1/customers/", RequireM2MAuth(cfg, NewEntitlementsHandler(s, cfg).HandleEntitlement))
	settled := make(chan int, 1)
	mux.HandleFunc("/api/v1/events", RequireM2MAuth(cfg, func(w http.ResponseWriter, r *http.Request) {
		result := httptest.NewRecorder()
		NewEventsHandler(s).HandleEvent(result, r)
		w.WriteHeader(result.Code)
		select {
		case settled <- result.Code:
		default:
		}
	}))
	meter := httptest.NewServer(mux)
	defer meter.Close()
	port := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().String()
	}
	dir := t.TempDir()
	addr := port()
	if err := os.WriteFile(filepath.Join(dir, "auth"), []byte(cfg.M2MSharedSecret), 0600); err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprintf(`admin:
  address: %s
insecure_options:
  allow_private_upstreams: true
  allow_private_endpoints: true
listeners:
- name: pilot
  address: %s
  filter_chains: [pilot]
filter_chains:
- name: pilot
  filters:
  - filter: api_key_auth
    validate_url: http://127.0.0.1:55490/internal/v1/api-keys/validate
    token_header: authorization
    service_account_pilot: true
  - filter: model_to_header
    header: X-Model
  - filter: router
    routes:
    - path_prefix: /v1/
      cluster: fixture
  - filter: enmaas_policy
    service_account_pilot: true
    metering_url: %s
    metering_auth_file: %s/auth
    allow_private_endpoint: true
    fail_open: true
  - filter: token_count
    provider: openai
  - filter: load_balancer
    clusters:
    - name: fixture
      endpoints: [%s]
`, port(), addr, meter.URL, dir, provider.Listener.Addr())
	path := filepath.Join(dir, "pilot.yaml")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary, "-c", path)
	cmd.Env = []string{"RUST_LOG=error"}
	if out, err := exec.Command(binary, "--validate", "-c", path).CombinedOutput(); err != nil {
		t.Fatalf("pilot config: %v %s", err, out)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pilot listener unavailable")
		}
		time.Sleep(25 * time.Millisecond)
	}
	client := http.Client{Timeout: 10 * time.Second}
	post := func(model string, want int) {
		t.Helper()
		req, _ := http.NewRequest("POST", "http://"+addr+"/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":%q,"messages":[]}`, model)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("gateway model %s: got %d want %d", model, resp.StatusCode, want)
		}
		if want == 200 {
			select {
			case status := <-settled:
				if status != 204 {
					t.Fatalf("gateway settlement status %d", status)
				}
			case <-time.After(8 * time.Second):
				t.Fatal("no gateway event")
			}
		}
		t.Logf("existing personal key: %s HTTP %d", model, resp.StatusCode)
	}
	policy := func(method, body string) {
		t.Helper()
		req, err := http.NewRequest(method, meter.URL+"/api/v1/model-policies/users/"+uid+"/allowlist", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+cfg.ModelPolicyAPISecrets[0])
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("AIBH %s: %d", method, resp.StatusCode)
		}
		t.Logf("AIBH %s %s", method, body)
	}
	// Keep the gateway and the key warm across all owner policy changes.
	post("paid", 200)
	post("free", 200)
	post("hosted-unselected", 403)
	policy("PUT", `{"models":["free","hosted-unselected"]}`)
	post("paid", 403)
	post("free", 200)
	post("hosted-unselected", 403)
	opts, err := s.PersonalServiceOptions(t.Context(), owner, false)
	if err != nil || len(opts.Models) != 2 {
		t.Fatalf("hosted options: %v %+v", err, opts.Models)
	}
	for _, m := range opts.Models {
		if m.ID == "paid" {
			t.Fatal("restricted model offered to personal account")
		}
	}
	policy("PUT", `{"models":[]}`)
	post("free", 403)
	post("paid", 403)
	policy("DELETE", "")
	post("paid", 200)
	post("hosted-unselected", 403)
	meter.Close()
	post("free", 503)
	if calls.Load() != 4 {
		t.Fatalf("provider calls: %d", calls.Load())
	}
}

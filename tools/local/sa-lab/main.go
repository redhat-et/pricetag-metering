// Command sa-lab is an isolated loopback fixture, never part of the service
// binary. Only use with an empty, disposable sa_lab DB and no network access.
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redhat-et/pricetag-metering/internal/config"
	"github.com/redhat-et/pricetag-metering/internal/handler"
	"github.com/redhat-et/pricetag-metering/internal/maasapi"
	"github.com/redhat-et/pricetag-metering/internal/storage"
)

//go:embed index.html
var page []byte

const (
	host     = "127.0.0.1:18787"
	origin   = "http://" + host
	registry = "http://127.0.0.1:55490"
)

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func serve(addr string, h http.Handler) {
	must((&http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second}).ListenAndServe())
}

func main() {
	ctx := context.Background()
	dsn := os.Getenv("DATABASE_URL")
	u, err := url.Parse(dsn)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Path != "/sa_lab" || os.Getenv("LAB_M2M") == "" {
		log.Fatal("requires isolated loopback fixtures")
	}
	s, err := storage.New(dsn, 100000000, storage.PoolConfig{})
	must(err)
	s.SetServicePilot(true)
	db, err := sql.Open("postgres", dsn)
	must(err)
	tenant, err := s.EnsureDefaultTenant(ctx)
	must(err)
	_, err = db.Exec(`INSERT INTO catalog_models(tenant_id,model_id) SELECT $1,unnest(ARRAY['free','free-mini','paid']) ON CONFLICT DO NOTHING`, tenant)
	must(err)
	_, err = db.Exec(`UPDATE quota_policy SET default_monthly_usd=100,enforced=true;
 INSERT INTO model_pricing(model,provider,input_cost_per_mtok) VALUES ('paid','fixture',30),('free','fixture',0),('free-mini','fixture',0) ON CONFLICT DO NOTHING`)
	must(err)
	cfg := config.Config{ServiceAccountPilot: true, PartnerUserKeyGroup: "GE", UserHeader: "X-User", GroupsHeader: "X-Groups", M2MAuthRequired: true, M2MSharedSecret: os.Getenv("LAB_M2M"), MaaSValidateURL: registry + "/internal/v1/api-keys/validate", KeyLoginEnabled: true, ModelAccessEnforcement: "enforce", QuotaEnforcementEnabled: true}
	client := maasapi.NewClient(registry, "models-as-a-service")
	users := map[string]string{}
	subjects := map[string]string{}
	for _, name := range []string{"admin", "manager", "user"} {
		login := name + "@example.invalid"
		uid := uuid.NewSHA1(uuid.NameSpaceURL, []byte(login)).String()
		var exists bool
		must(db.QueryRow(`SELECT EXISTS(SELECT FROM partner_users WHERE user_id=$1)`, uid).Scan(&exists))
		if !exists {
			_, err = s.CreatePartnerUser(ctx, "fixture", uid, map[string]any{"email": login, "first_name": name, "last_name": "Tester", "groups": []string{"team"}})
			must(err)
		}
		if name == "admin" {
			_, err = db.Exec(`UPDATE partner_users SET role='admin' WHERE user_id=$1`, uid)
			must(err)
		}
		id, err := s.SyncPartnerUserSubject(ctx, tenant, uid)
		must(err)
		must(s.SetSubjectGrants(ctx, tenant, id, "fixture", []string{"free", "free-mini", "paid"}))
		subjects[name] = id
		cfg.ServiceAccountPilotUsers = append(cfg.ServiceAccountPilotUsers, login)
		k, err := client.CreateUserAPIKey(ctx, login, "GE", maasapi.CreateKeyRequest{Name: "lab session", ExpiresIn: "24h"})
		must(err)
		users[name] = k.Key
	}
	h := handler.NewAdminHandler(nil, client, cfg)
	h.SetStore(s)
	auth := handler.NewAuthHandler(cfg)
	meter := http.NewServeMux()
	meter.HandleFunc("/api/v1/customers/", handler.RequireM2MAuthStrict(cfg, handler.NewEntitlementsHandler(s, cfg).HandleEntitlement))
	meter.HandleFunc("/api/v1/events", handler.RequireM2MAuthStrict(cfg, handler.NewEventsHandler(s).HandleEvent))
	go serve("127.0.0.1:18788", meter)
	go serve("127.0.0.1:18789", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		if json.NewDecoder(r.Body).Decode(&body) != nil || r.Header.Get("Authorization") != "" {
			w.WriteHeader(400)
			return
		}
		tokens := 10
		if body.Model == "paid" {
			tokens = 1000000
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"fixture","object":"chat.completion","model":%q,"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":0,"total_tokens":%d}}`, body.Model, tokens, tokens)
	}))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("POST /persona/{name}", func(w http.ResponseWriter, r *http.Request) {
		key, ok := users[r.PathValue("name")]
		if !ok {
			w.WriteHeader(400)
			return
		}
		r.Form = url.Values{"api_key": {key}}
		auth.HandleLogin(w, r)
	})
	mux.HandleFunc("GET /dashboard", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/", 302) })
	for _, p := range []string{"GET /api/v1/service-accounts/options", "POST /api/v1/service-accounts", "GET /api/v1/service-accounts", "PUT /api/v1/service-accounts/{id}/models", "PUT /api/v1/service-accounts/{id}/cap"} {
		mux.HandleFunc(p, auth.RequireAuth(h.PersonalServiceAccounts(nil)))
	}
	for _, p := range []string{"GET /api/v1/service-accounts/{id}/keys", "POST /api/v1/service-accounts/{id}/keys", "DELETE /api/v1/service-accounts/{id}/keys/{key}", "POST /api/v1/service-accounts/{id}/disable"} {
		mux.HandleFunc(p, auth.RequireAuth(h.HandleServiceKeys))
	}
	mux.HandleFunc("POST /api/v1/admin/service-account-policies", auth.RequireAuth(h.HandleServicePolicy))
	mux.HandleFunc("GET /lab", auth.RequireAuth(func(w http.ResponseWriter, r *http.Request) {
		login := auth.AuthenticatedUser(r)
		var data string
		err := db.QueryRow(`SELECT json_build_object('manager',$1::text,'login',$2::text,
   'policies',(SELECT json_agg(json_build_object('id',policy_id,'name',name,'revision',revision,'budget',monthly_cents/100.0,'spent',(SELECT COALESCE(sum(spent_usd),0) FROM service_admissions WHERE payer_id=p.policy_id))) FROM service_account_policies p WHERE $2='admin@example.invalid' AND tenant_id=$3),
   'accounts',(SELECT json_agg(json_build_object('name',p.display_name,'id',a.subject_id,'kind',a.owner_kind,'status',p.status,'policy',q.name,'cap',monthly_cap_cents/100.0,
   'models',(SELECT json_agg(model_id) FROM service_account_models WHERE subject_id=a.subject_id),
   'spent',(SELECT COALESCE(sum(spent_usd),0) FROM service_admissions WHERE subject_id=a.subject_id),
   'tokens',(SELECT COALESCE(sum(tokens),0) FROM service_admissions WHERE subject_id=a.subject_id)) ORDER BY a.created_at DESC)
   FROM service_accounts a JOIN policy_subjects p USING(tenant_id,subject_id) LEFT JOIN service_account_policies q USING(tenant_id,policy_id)
   WHERE a.tenant_id=$3 AND (a.owner_id=$4 OR (a.owner_kind='group' AND $2 IN ('admin@example.invalid','manager@example.invalid')))))`,
			subjects["manager"], login, tenant, subjects[strings.Split(login, "@")[0]]).Scan(&data)
		if err != nil {
			log.Print(err)
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, data)
	}))
	mux.HandleFunc("POST /v1/chat/completions", auth.RequireAuth(func(w http.ResponseWriter, r *http.Request) {
		req, err := http.NewRequestWithContext(r.Context(), "POST", "http://127.0.0.1:18790/v1/chat/completions", r.Body)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", r.Header.Get("Authorization"))
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
	}))
	serve(host, handler.RequireBrowserOrigin(origin, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		r.Body = http.MaxBytesReader(w, r.Body, 16384)
		mux.ServeHTTP(w, r)
	}))
}

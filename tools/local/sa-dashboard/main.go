// Command sa-dashboard runs the real metering binary with a disposable
// loopback directory, mock IdP and synthetic provider. Never expose via Route.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/redhat-et/pricetag-metering/internal/storage"
)

const origin = "http://127.0.0.1:18880"
const issuer = "http://127.0.0.1:18882"
const registry = "http://127.0.0.1:55490"
const users = "new-user@example.com,returning-user@example.com,manager-user@example.com,local-admin@example.com"

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func start(name string, env ...string) {
	exe, err := os.Executable()
	must(err)
	cmd := exec.Command(filepath.Join(filepath.Dir(exe), name))
	cmd.Env = append(os.Environ(), env...)
	cmd.Stderr = os.Stderr
	must(cmd.Start())
	go func() { log.Fatal(name, " stopped: ", cmd.Wait()) }()
}
func seed(dsn string) {
	ctx := context.Background()
	s, err := storage.New(dsn, 100000000, storage.PoolConfig{})
	must(err)
	defer s.Close()
	db, err := sql.Open("postgres", dsn)
	must(err)
	defer db.Close()
	tenant, err := s.EnsureDefaultTenant(ctx)
	must(err)
	_, err = db.Exec(`INSERT INTO catalog_models(tenant_id,model_id) SELECT $1,unnest(ARRAY['free','free-mini','paid']) ON CONFLICT DO NOTHING`, tenant)
	must(err)
	_, err = db.Exec(`UPDATE quota_policy SET default_monthly_usd=100,enforced=true;
 INSERT INTO model_pricing(model,provider,input_cost_per_mtok) VALUES ('paid','fixture',30),('free','fixture',0),('free-mini','fixture',0) ON CONFLICT DO NOTHING`)
	must(err)
	for _, p := range [][4]string{
		{"55555555-5555-4555-8555-555555555555", "manager-user@example.com", "Maya", "Manager"},
		{"11111111-1111-4111-8111-111111111111", "new-user@example.com", "Nina", "New"},
		{"22222222-2222-4222-8222-222222222222", "returning-user@example.com", "Ravi", "Return"},
		{"00000000-0000-4000-8000-000000000001", "local-admin@example.com", "Local", "Admin"},
	} {
		var exists bool
		must(db.QueryRow(`SELECT EXISTS(SELECT FROM partner_users WHERE user_id=$1)`, p[0]).Scan(&exists))
		if !exists {
			center := "DEV"
			groups := []string{"GE"}
			if p[2] == "Ravi" {
				center = "DEV-2"
				groups = nil
			}
			_, err = s.CreatePartnerUser(ctx, "fixture", p[0], map[string]any{"email": p[1], "first_name": p[2], "last_name": p[3], "country": "US", "groups": groups, "cost_center": center, "cost_center_description": "Engineering " + center})
			must(err)
		}
		sub, err := s.SyncPartnerUserSubject(ctx, tenant, p[0])
		must(err)
		must(s.SetSubjectGrants(ctx, tenant, sub, "fixture", []string{"free", "free-mini", "paid"}))
	}
	_, err = db.Exec(`UPDATE partner_users SET role='super_admin' WHERE user_id='00000000-0000-4000-8000-000000000001';
 UPDATE partner_users SET manager_user_id='55555555-5555-4555-8555-555555555555',
 tags=tags || '{"manager_uuid":"55555555-5555-4555-8555-555555555555"}'::jsonb WHERE user_id='11111111-1111-4111-8111-111111111111'`)
	must(err)
}
func proxy(address string) *httputil.ReverseProxy {
	u, err := url.Parse(address)
	must(err)
	return httputil.NewSingleHostReverseProxy(u)
}
func main() {
	dsn := os.Getenv("DATABASE_URL")
	u, err := url.Parse(dsn)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Path != "/sa_dashboard" || os.Getenv("M2M_SHARED_SECRET") == "" {
		log.Fatal("requires disposable loopback database")
	}
	start("mock", "MOCK_OIDC_LISTEN=127.0.0.1:18882", "MOCK_OIDC_ISSUER="+issuer)
	seed(dsn)
	client := http.Client{Timeout: time.Second}
	for _, endpoint := range []string{issuer + "/.well-known/openid-configuration", registry + "/health"} {
		deadline := time.Now().Add(60 * time.Second)
		for {
			resp, err := client.Get(endpoint)
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == 200 {
					break
				}
			}
			if time.Now().After(deadline) {
				log.Fatal("fixture dependency unavailable: ", endpoint)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	start("meter", "PORT=18788", "SESSION_COOKIE_SECURE=false", "OIDC_ENABLED=true", "OIDC_ISSUER_URL="+issuer,
		"OIDC_CLIENT_ID=local-dashboard", "OIDC_REDIRECT_URL="+origin+"/oauth/callback", "OIDC_SCOPES=openid profile email",
		"OIDC_DEVELOPMENT_MODE=true", "OIDC_TEST_LOGIN=true", "KEY_LOGIN_ENABLED=false", "M2M_AUTH_REQUIRED=true",
		"MAAS_API_URL="+registry, "MAAS_VALIDATE_URL="+registry+"/internal/v1/api-keys/validate", "MAAS_VALIDATE_ALLOW_HTTP=true",
		"SUPERADMIN_USERS=local-admin@example.com", "PARTNER_USER_KEY_GROUP=GE", "MODEL_ACCESS_ENFORCEMENT=enforce",
		"SERVICE_ACCOUNT_PREVIEW_ORIGIN="+origin, "SERVICE_ACCOUNT_PILOT=true", "SERVICE_ACCOUNT_PILOT_USERS="+users,
		"SERVICE_ACCOUNT_DASHBOARD=true", "WELCOME_DASHBOARD_URL="+origin, "WELCOME_GATEWAY_URL="+origin)
	go func() {
		must(http.ListenAndServe("127.0.0.1:18789", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct{ Model string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				w.WriteHeader(400)
				return
			}
			n := 10
			if body.Model == "paid" {
				n = 1000000
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":"fixture","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"Dev inference succeeded"},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":0,"total_tokens":%d}}`, body.Model, n, n)
		})))
	}()
	meter, gateway := proxy("http://127.0.0.1:18788"), proxy("http://127.0.0.1:18790")
	srv := http.Server{Addr: "127.0.0.1:18880", ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1:18880" {
			w.WriteHeader(403)
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			if r.Header.Get("Origin") != "" && r.Header.Get("Origin") != origin {
				w.WriteHeader(403)
				return
			}
			r.Header.Del("Cookie")
			gateway.ServeHTTP(w, r)
			return
		}
		meter.ServeHTTP(w, r)
	})}
	must(srv.ListenAndServe())
}

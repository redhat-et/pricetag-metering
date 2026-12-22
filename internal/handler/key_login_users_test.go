package handler

import (
	"net/http/httptest"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/redhat-et/pricetag-metering/internal/config"
)

func TestRestrictedKeyLogin(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("requires Postgres")
	}
	s, db := openFreshStoreWithAdmin(t, dsn)
	const login = "test@example.invalid"
	id := uuid.NewString()
	ctx := t.Context()
	_, err := s.CreatePartnerUser(ctx, "test", id, map[string]any{"email": login, "first_name": "Test", "last_name": "Person"})
	if err != nil {
		t.Fatal(err)
	}
	h := NewAuthHandler(config.Config{KeyLoginEnabled: true, KeyLoginUsers: []string{login}})
	if h.allowedKeyLogin(ctx, login) {
		t.Fatal("missing directory")
	}
	h.SetOrgStore(s)
	if !h.allowedKeyLogin(ctx, login) || h.allowedKeyLogin(ctx, "other@example.invalid") {
		t.Fatal("unexpected login scope")
	}
	rec := httptest.NewRecorder()
	if !h.setCookie(rec, login, nil, "", "api_key") {
		t.Fatal("session")
	}
	req := httptest.NewRequest("GET", "https://dashboard.example.org/account", nil)
	req.AddCookie(rec.Result().Cookies()[0])
	if h.readCookie(req) == nil {
		t.Fatal("active user")
	}
	for _, change := range []string{"role='admin'", "role='super_admin'", "role='user',key_revocation_pending=true", "active=false,key_revocation_pending=false"} {
		if _, err := db.Exec(`UPDATE partner_users SET `+change+` WHERE user_id=$1`, id); err != nil {
			t.Fatal(err)
		}
		if h.allowedKeyLogin(ctx, login) || h.readCookie(req) != nil {
			t.Fatal("ineligible key login", change)
		}
	}
}

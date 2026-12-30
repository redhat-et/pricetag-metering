package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/redhat-et/pricetag-metering/internal/config"
)

// The shared per-session ModelColors registry must be served inline on every
// page that draws model charts, with no-store caching because the injected
// scope token is personalized to the effective caller.
func TestUsagePagesServeSharedModelColors(t *testing.T) {
	t.Setenv("SESSION_SECRET", "test-model-color-secret")
	for _, mode := range []config.DeploymentMode{config.DeploymentModeCluster, config.DeploymentModeStandalone} {
		cfg := config.Config{DeploymentMode: mode, UserHeader: "X-User"}
		for name, serve := range map[string]http.HandlerFunc{
			"dashboard": NewDashboardHandler(nil, cfg).ServeDashboard,
			"manager":   NewPartnerOrgHandler(nil, cfg).ServeManager,
			"account":   NewAccountHandler(cfg).ServeAccount,
		} {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/"+name, nil)
			request.Header.Set("X-User", "alice")
			serve(recorder, request)
			if recorder.Code != http.StatusOK {
				t.Fatalf("%s mode=%s: status %d", name, mode, recorder.Code)
			}
			body := recorder.Body.String()
			if strings.Contains(body, "/* MODEL_COLORS */") {
				t.Errorf("%s mode=%s: model color marker was not replaced", name, mode)
			}
			if !strings.Contains(body, "const ModelColors = ((scope) => {") {
				t.Errorf("%s mode=%s: shared ModelColors registry is missing", name, mode)
			}
			if strings.Contains(body, `"__MODEL_COLOR_SCOPE__"`) {
				t.Errorf("%s mode=%s: scope placeholder was not replaced", name, mode)
			}
			if !strings.Contains(recorder.Header().Get("Cache-Control"), "no-store") {
				t.Errorf("%s mode=%s: personalized page Cache-Control = %q, want no-store", name, mode, recorder.Header().Get("Cache-Control"))
			}
			if recorder.Header().Get("Pragma") != "no-cache" {
				t.Errorf("%s mode=%s: Pragma = %q, want no-cache", name, mode, recorder.Header().Get("Pragma"))
			}
		}
	}
}

// The scope token must be a keyed HMAC of the effective user (RequireAuth
// swaps the identity header for admin view-as), never an unsalted hash or
// raw username, and empty when no user is present.
func TestModelColorScopeFollowsEffectiveUser(t *testing.T) {
	t.Setenv("SESSION_SECRET", "test-model-color-secret")
	h := NewDashboardHandler(nil, config.Config{UserHeader: "X-User"})
	render := func(user string) string {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
		if user != "" {
			request.Header.Set("X-User", user)
		}
		h.ServeDashboard(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%q: status %d", user, recorder.Code)
		}
		return recorder.Body.String()
	}
	scopeRE := regexp.MustCompile(`return \{color, register, clear, OTHER_COLOR\};\s*\}\)\("([^"]*)"\);`)
	aliceBody := render("alice")
	alice := scopeRE.FindStringSubmatch(aliceBody)
	aliceAgain := scopeRE.FindStringSubmatch(render("alice"))
	bob := scopeRE.FindStringSubmatch(render("bob"))
	anon := scopeRE.FindStringSubmatch(render(""))
	if alice == nil || aliceAgain == nil || bob == nil || anon == nil {
		t.Fatal("model color scope literal is missing")
	}
	if alice[1] == "" || alice[1] != aliceAgain[1] {
		t.Errorf("same user must get a stable non-empty scope: %q vs %q", alice[1], aliceAgain[1])
	}
	if alice[1] == bob[1] {
		t.Error("different users must get different scope tokens")
	}
	if anon[1] != "" {
		t.Errorf("missing user must get empty scope, got %q", anon[1])
	}
	rawHash := sha256.Sum256([]byte("alice"))
	if alice[1] == hex.EncodeToString(rawHash[:8]) {
		t.Error("scope must be a keyed HMAC, not an unsalted SHA-256")
	}
	if strings.Contains(aliceBody, `)("alice")`) {
		t.Error("raw identity leaked into scope literal")
	}

	// Whitespace-only SESSION_SECRET is treated as unset, matching cmd/main.go.
	t.Setenv("SESSION_SECRET", "   ")
	wsKey := modelColorScopeKey()
	if strings.TrimSpace(string(wsKey)) == "" || len(wsKey) < 32 {
		t.Errorf("whitespace SESSION_SECRET must fall back to random key, got len=%d", len(wsKey))
	}
}

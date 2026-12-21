package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/redhat-et/pricetag-metering/internal/storage"
)

type provisioningStore struct {
	oidcCallbackStore
	created map[string]any
	id      string
}

func (s *provisioningStore) CreatePartnerUser(_ context.Context, _, userID string, tags map[string]any) (storage.PartnerUser, error) {
	s.created, s.id = tags, userID
	s.user = storage.PartnerUser{UserID: userID, Active: true, Tags: tags}
	s.lookupErr = nil
	return s.user, nil
}

func TestOIDCLoginWithoutRhatUUID(t *testing.T) {
	inactive := storage.PartnerUser{Active: false}
	for _, tt := range []struct {
		name      string
		claim     string
		provision bool
		verified  any
		domains   []string
		lookupErr error
		user      storage.PartnerUser
		want      int
		created   bool
	}{
		{"default contract still needs rhatUUID", "", true, nil, []string{"example.com"}, nil, storage.PartnerUser{}, 401, false},
		{"unsupported claim", "email", false, nil, nil, nil, storage.PartnerUser{}, 401, false},
		{"unknown user without provisioning", "sub", false, nil, nil, storage.ErrPartnerUserNotFound, storage.PartnerUser{}, 403, false},
		{"unknown user, allowed domain", "sub", true, nil, []string{"Example.com"}, storage.ErrPartnerUserNotFound, storage.PartnerUser{}, 302, true},
		{"unknown user, other domain", "sub", true, nil, []string{"ibm.com"}, storage.ErrPartnerUserNotFound, storage.PartnerUser{}, 403, false},
		{"unknown user, no domain list", "sub", true, nil, nil, storage.ErrPartnerUserNotFound, storage.PartnerUser{}, 403, false},
		{"unknown user, verified email", "sub", true, true, []string{"example.com"}, storage.ErrPartnerUserNotFound, storage.PartnerUser{}, 302, true},
		{"unknown user, unverified email", "sub", true, false, []string{"example.com"}, storage.ErrPartnerUserNotFound, storage.PartnerUser{}, 403, false},
		{"unknown user, unverified email as text", "sub", true, "false", []string{"example.com"}, storage.ErrPartnerUserNotFound, storage.PartnerUser{}, 403, false},
		{"deactivated user is not recreated", "sub", true, nil, []string{"example.com"}, nil, inactive, 403, false},
		{"directory outage does not provision", "sub", true, nil, []string{"example.com"}, context.DeadlineExceeded, storage.PartnerUser{}, 403, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &provisioningStore{oidcCallbackStore: oidcCallbackStore{user: tt.user, lookupErr: tt.lookupErr}}
			h, fixture := newOIDCCallbackHandler(t, oidcCallbackScenario{
				userinfoSub: testOIDCSubject, omitRhatUUID: true,
				userinfoData: map[string]any{"email": "Person@Example.com", "given_name": "Pat", "email_verified": tt.verified},
			}, &store.oidcCallbackStore)
			h.setOIDCPartnerStore(store)
			h.cfg.OIDC.SubjectClaim = tt.claim
			h.cfg.OIDC.AutoProvision = tt.provision
			h.cfg.OIDC.AllowedEmailDomains = tt.domains

			state := oidcState{State: "expected-state", Nonce: "expected-nonce", CodeVerifier: "test-code-verifier", Exp: time.Now().Add(time.Minute).Unix()}
			cookie := httptest.NewRecorder()
			if err := h.setOIDCState(cookie, state); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "/oauth/callback?"+url.Values{"state": {state.State}, "code": {"test-code"}}.Encode(), nil)
			req.AddCookie(cookie.Result().Cookies()[0])
			res := httptest.NewRecorder()
			h.HandleOIDCCallback(res, req)

			if res.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", res.Code, tt.want, res.Body.String())
			}
			if (store.created != nil) != tt.created {
				t.Fatalf("created = %v, want %v", store.created, tt.created)
			}
			if tt.created && store.created["email"] != "person@example.com" {
				t.Fatalf("email = %v, want it in lower case", store.created["email"])
			}
			if tt.created && store.id != OIDCUserID(fixture.server.URL, testOIDCSubject) {
				t.Fatalf("created id %q is not derived from issuer and subject", store.id)
			}
		})
	}
}

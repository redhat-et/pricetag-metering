package handler

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/redhat-et/pricetag-metering/internal/storage"
)

type personalCreate struct {
	Group          string   `json:"group"`
	Managers       []string `json:"manager_subject_ids"`
	DirectManagers []string `json:"direct_manager_subject_ids"`
	Policy         string   `json:"sa_policy_id"`
	PolicyRevision int64    `json:"policy_revision"`
	Dedicated      *struct {
		MonthlyUSD json.RawMessage `json:"monthly_usd"`
		Tokens     int64           `json:"monthly_tokens"`
	} `json:"dedicated_budget"`
	CostCenter string          `json:"cost_center"`
	OwnerType  string          `json:"owner_type"`
	Name       string          `json:"display_name"`
	Purpose    string          `json:"purpose"`
	Models     []string        `json:"models"`
	FreeOnly   bool            `json:"free_only"`
	Cap        json.RawMessage `json:"monthly_cap_usd"`
	Revision   string          `json:"options_revision"`
}

func (in personalCreate) groupInput(cap *int64) (storage.GroupAccountInput, error) {
	g := storage.GroupAccountInput{Policy: in.Policy, Group: in.Group, Name: in.Name, Purpose: in.Purpose, CostCenter: in.CostCenter, Managers: in.Managers, DirectManagers: in.DirectManagers, Models: in.Models, PolicyRevision: in.PolicyRevision, CapCents: cap, FreeOnly: in.FreeOnly}
	if in.Dedicated != nil {
		cents, err := personalCap(in.Dedicated.MonthlyUSD)
		if err != nil || cents == nil {
			return g, storage.ErrServiceInvalid
		}
		g.Dedicated = &storage.DedicatedBudget{MonthlyCents: *cents, TokenLimit: in.Dedicated.Tokens}
	}
	return g, nil
}

// Parse exact cents without rounding a submitted fractional cent.
func personalCap(raw json.RawMessage) (*int64, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	dollars, fraction, _ := strings.Cut(string(raw), ".")
	if len(fraction) > 2 || strings.Trim(dollars+fraction, "0123456789") != "" {
		return nil, storage.ErrServiceInvalid
	}
	cents, err := strconv.ParseInt(dollars+(fraction + "00")[:2], 10, 64)
	if err != nil {
		return nil, storage.ErrServiceInvalid
	}
	return &cents, nil
}

func readPersonalJSON(w http.ResponseWriter, r *http.Request, in any) bool {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" {
		http.Error(w, "JSON required", http.StatusUnsupportedMediaType)
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(in) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid JSON request", http.StatusBadRequest)
		return false
	}
	return true
}

// Registered behind RequireAuth, onboarding and RequireBrowserOrigin. There
// is intentionally no activation or key endpoint in this preview.
func (h *AdminHandler) PersonalServiceAccounts(gate *DashboardCountryGate) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		login := caller(r, h.cfg)
		if login == "" || storage.IsServiceLogin(login) || r.Header.Get(realUserHeader) != "" {
			http.Error(w, "personal session required", http.StatusForbidden)
			return
		}
		var result any
		var err error
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/service-accounts/options":
			result, err = h.store.PersonalServiceOptions(r.Context(), login, gate != nil && gate.Visible(r.Context(), r))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/service-accounts":
			result, err = h.store.ListPersonalAccounts(r.Context(), login)
		case r.Method == http.MethodPut && r.PathValue("id") != "":
			var in struct {
				Revision int64           `json:"revision"`
				Options  string          `json:"options_revision"`
				Models   json.RawMessage `json:"models"`
				FreeOnly json.RawMessage `json:"free_only"`
				Cap      json.RawMessage `json:"monthly_cap_usd"`
			}
			if !readPersonalJSON(w, r, &in) {
				return
			}
			var settings storage.PersonalSettings
			switch {
			case strings.HasSuffix(r.URL.Path, "/models") && in.Cap == nil:
				if json.Unmarshal(in.Models, &settings.Models) != nil || settings.Models == nil ||
					(string(in.FreeOnly) != "true" && string(in.FreeOnly) != "false") {
					err = storage.ErrServiceInvalid
				}
				settings.FreeOnly = string(in.FreeOnly) == "true"
			case strings.HasSuffix(r.URL.Path, "/cap") && in.Cap != nil && in.Models == nil && in.FreeOnly == nil:
				settings.CapCents, err = personalCap(in.Cap)
			default:
				err = storage.ErrServiceInvalid
			}
			if err == nil {
				err = h.store.EditPersonalService(r.Context(), login, r.PathValue("id"), in.Revision, in.Options, settings)
			}
			result = map[string]int64{"revision": in.Revision + 1}
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/service-accounts":
			var in personalCreate
			if !readPersonalJSON(w, r, &in) {
				return
			}
			if in.Models == nil || (in.OwnerType != "group" && in.OwnerType != "personal") {
				http.Error(w, "invalid personal account request", http.StatusBadRequest)
				return
			}
			capCents, capErr := personalCap(in.Cap)
			if capErr != nil {
				http.Error(w, "invalid monthly cap", http.StatusBadRequest)
				return
			}
			var id string
			if in.OwnerType == "group" {
				group, e := in.groupInput(capCents)
				if e != nil {
					serviceFailure(w, e)
					return
				}
				id, err = h.store.CreateGroupAccount(r.Context(), login, r.Header.Get("Idempotency-Key"), group)
				result = map[string]string{"id": id, "login": "sa:" + id, "status": "pending"}
				break
			}
			if in.Dedicated != nil || in.Policy != "" || in.CostCenter != "" || in.Managers != nil || in.DirectManagers != nil || in.Group != "" || in.PolicyRevision != 0 {
				http.Error(w, "personal ownership is server managed", 400)
				return
			}
			id, err = h.store.SavePendingPersonal(r.Context(), login, r.Header.Get("Idempotency-Key"), in.Revision, storage.PersonalSettings{
				Name: in.Name, Purpose: in.Purpose, Models: in.Models, FreeOnly: in.FreeOnly, CapCents: capCents,
			})
			result = map[string]string{"id": id, "login": "sa:" + id, "status": "pending"}
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		switch {
		case err == nil:
			writeJSON(w, result)
		case errors.Is(err, storage.ErrServiceConflict):
			http.Error(w, "reload options or check the idempotency key", http.StatusConflict)
		case errors.Is(err, storage.ErrServiceOwner), errors.Is(err, storage.ErrModelAccessSubjectInactive), errors.Is(err, storage.ErrModelAccessTenantSuspended):
			http.Error(w, "active personal owner required", http.StatusForbidden)
		case errors.Is(err, storage.ErrServiceCapLimit):
			http.Error(w, "Spending cap exceeds the monthly limit. Lower the cap or leave it blank.", http.StatusBadRequest)
		case errors.Is(err, storage.ErrServiceInvalid):
			http.Error(w, "invalid service account settings", http.StatusBadRequest)
		default:
			http.Error(w, "service account data unavailable", http.StatusServiceUnavailable)
		}
	}
}

func (h *AdminHandler) HandleServicePolicy(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(realUserHeader) != "" || !IsPartnerAdmin(r.Context(), h.cfg, h.store, r) {
		http.Error(w, "administrator required", 403)
		return
	}
	var in struct {
		Name       string          `json:"name"`
		Groups     []string        `json:"groups"`
		Models     []string        `json:"models"`
		MonthlyUSD json.RawMessage `json:"monthly_usd"`
		Tokens     int64           `json:"monthly_tokens"`
		FreeOnly   bool            `json:"free_only"`
		Revision   int64           `json:"revision"`
	}
	if !readPersonalJSON(w, r, &in) {
		return
	}
	cents, err := personalCap(in.MonthlyUSD)
	if err != nil || cents == nil {
		http.Error(w, "monthly budget required", 400)
		return
	}
	id, err := h.store.SaveServicePolicy(r.Context(), caller(r, h.cfg), r.PathValue("id"), storage.ServicePolicyInput{
		Name: in.Name, Groups: in.Groups, Models: in.Models, MonthlyCents: *cents, TokenLimit: in.Tokens, FreeOnly: in.FreeOnly, Revision: in.Revision,
	})
	if err != nil {
		serviceFailure(w, err)
		return
	}
	writeJSON(w, map[string]any{"id": id, "revision": in.Revision + 1})
}

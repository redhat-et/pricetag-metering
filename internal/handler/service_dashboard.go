package handler

import (
	"bytes"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/redhat-et/pricetag-metering/internal/dashboard"
	"github.com/redhat-et/pricetag-metering/internal/storage"
)

func (h *AdminHandler) ServicePage(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(realUserHeader) != "" {
		http.Error(w, "personal session required", 403)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	page := dashboard.ServicePage
	if h.cfg.ServiceAccountSetupOnly {
		page = bytes.Replace(page, []byte(`data-setup-only="false"`), []byte(`data-setup-only="true"`), 1)
	}
	w.Write(page)
}

func (h *AdminHandler) ServiceDashboard(g *DashboardCountryGate) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(realUserHeader) != "" {
			http.Error(w, "personal session required", 403)
			return
		}
		month := r.URL.Query().Get("month")
		if month == "" {
			month = time.Now().UTC().Format("2006-01")
		}
		start, err := time.Parse("2006-01", month)
		if err != nil || start.After(time.Now()) || start.Year() < 2000 {
			http.Error(w, "invalid reporting month", 400)
			return
		}
		data, err := h.store.DashboardServiceData(r.Context(), caller(r, h.cfg), g != nil && g.Visible(r.Context(), r), start)
		if err != nil {
			serviceFailure(w, err)
			return
		}
		writeJSON(w, data)
	}
}

func (h *AdminHandler) ServiceUsage(g *DashboardCountryGate) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get(realUserHeader) != "" || g == nil || !g.Visible(r.Context(), r) {
			http.Error(w, "usage unavailable", 403)
			return
		}
		q := r.URL.Query()
		start, e1 := time.Parse(time.RFC3339, q.Get("from"))
		end, e2 := time.Parse(time.RFC3339, q.Get("to"))
		id := r.PathValue("id")
		if uuid.Validate(id) != nil || e1 != nil || e2 != nil || !end.After(start) || end.Sub(start) > 366*24*time.Hour {
			http.Error(w, "invalid account or date range", 400)
			return
		}
		rows, err := h.store.ServiceUsage(r.Context(), caller(r, h.cfg), id, start, end)
		if err != nil {
			serviceFailure(w, err)
			return
		}
		writeJSON(w, rows)
	}
}

func (h *AdminHandler) MyServiceInventory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get(realUserHeader) != "" {
		http.Error(w, "personal session required", 403)
		return
	}
	data, err := h.store.MyServiceInventory(r.Context(), caller(r, h.cfg))
	if err != nil {
		serviceFailure(w, err)
		return
	}
	canMint := h.cfg.ServiceAccountPilot && slices.Contains(h.cfg.ServiceAccountPilotUsers, caller(r, h.cfg))
	writeJSON(w, map[string]any{"inventory": data, "setup": h.cfg.ServiceAccountSetupOnly, "pilot": canMint})
}

func (h *AdminHandler) MyActorUsage(g *DashboardCountryGate) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get(realUserHeader) != "" || g == nil || !g.Visible(r.Context(), r) {
			http.Error(w, "usage unavailable", 403)
			return
		}
		q := r.URL.Query()
		for _, id := range q["sa"] {
			if uuid.Validate(id) != nil {
				http.Error(w, "invalid account", 400)
				return
			}
		}
		start, end := parseTimeWindow(r)
		me := caller(r, h.cfg)
		data, err := h.store.MyActorUsage(r.Context(), me, selfScope(r.Context(), h.store, me), q.Get("actor"), q["sa"], start, end)
		if err != nil {
			serviceFailure(w, err)
			return
		}
		writeJSON(w, data)
	}
}

type serviceChange struct {
	Revision int64  `json:"revision"`
	Name     string `json:"display_name"`
	Purpose  string `json:"purpose"`
}

func (h *AdminHandler) DisablePendingService(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.ServiceAccountSetupOnly || h.cfg.ServiceAccountPilot || r.Header.Get(realUserHeader) != "" {
		http.Error(w, "unavailable", 403)
		return
	}
	var in serviceChange
	if !readPersonalJSON(w, r, &in) {
		return
	}
	if err := h.store.DisablePendingService(r.Context(), caller(r, h.cfg), r.PathValue("id"), in.Revision); err != nil {
		serviceFailure(w, err)
		return
	}
	w.WriteHeader(204)
}

func (h *AdminHandler) UpdateServiceDetails(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(realUserHeader) != "" {
		http.Error(w, "personal session required", 403)
		return
	}
	var in serviceChange
	if !readPersonalJSON(w, r, &in) {
		return
	}
	if err := h.store.UpdateServiceDetails(r.Context(), caller(r, h.cfg), r.PathValue("id"), in.Name, in.Purpose, in.Revision); err != nil {
		serviceFailure(w, err)
		return
	}
	w.WriteHeader(204)
}

func (h *AdminHandler) UpdateGroup(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(realUserHeader) != "" {
		http.Error(w, "personal session required", 403)
		return
	}
	var in struct {
		personalCreate
		Version int64 `json:"revision"`
	}
	if !readPersonalJSON(w, r, &in) {
		return
	}
	cap, err := personalCap(in.Cap)
	if err != nil || in.OwnerType != "group" {
		http.Error(w, "invalid group settings", 400)
		return
	}
	_, err = h.store.SaveGroupAccount(r.Context(), caller(r, h.cfg), "", r.PathValue("id"), in.Version, storage.GroupAccountInput{Policy: in.Policy, Group: in.Group, Name: in.Name, Purpose: in.Purpose, CostCenter: in.CostCenter, Managers: in.Managers, DirectManagers: in.DirectManagers, Models: in.Models, PolicyRevision: in.PolicyRevision, CapCents: cap, FreeOnly: in.FreeOnly})
	if err != nil {
		serviceFailure(w, err)
		return
	}
	w.WriteHeader(204)
}

func (h *AdminHandler) EnableService(w http.ResponseWriter, r *http.Request) {
	h.serviceTransition(w, r, false)
}
func (h *AdminHandler) RetireServicePolicy(w http.ResponseWriter, r *http.Request) {
	h.serviceTransition(w, r, true)
}
func (h *AdminHandler) serviceTransition(w http.ResponseWriter, r *http.Request, retire bool) {
	if r.Header.Get(realUserHeader) != "" {
		http.Error(w, "personal session required", 403)
		return
	}
	var in serviceChange
	if !readPersonalJSON(w, r, &in) {
		return
	}
	if err := h.store.ServiceAdminTransition(r.Context(), caller(r, h.cfg), r.PathValue("id"), in.Revision, retire); err != nil {
		serviceFailure(w, err)
		return
	}
	w.WriteHeader(204)
}

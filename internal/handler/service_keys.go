package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/redhat-et/pricetag-metering/internal/storage"
)

func serviceFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrServiceOwner):
		http.Error(w, "management access required", 403)
	case errors.Is(err, storage.ErrServiceConflict):
		http.Error(w, "check service account state before retrying", 409)
	case errors.Is(err, storage.ErrServiceCapLimit):
		http.Error(w, "Spending cap exceeds the monthly limit. Lower the cap or leave it blank.", http.StatusBadRequest)
	case errors.Is(err, storage.ErrServiceInvalid):
		http.Error(w, "invalid service account settings", 400)
	default:
		http.Error(w, "service account operation unavailable", 503)
	}
}

func (h *AdminHandler) HandleServiceKeys(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.cfg.ServiceAccountPilot || h.maasClient == nil || r.Header.Get(realUserHeader) != "" {
		http.Error(w, "unavailable", 403)
		return
	}
	ctx := r.Context()
	if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/keys") && !slices.Contains(h.cfg.ServiceAccountPilotUsers, caller(r, h.cfg)) {
		http.Error(w, "pilot enrollment required", 403)
		return
	}
	m, err := h.store.ServiceKeyOwner(ctx, caller(r, h.cfg), r.PathValue("id"))
	if err != nil {
		serviceFailure(w, err)
		return
	}
	group := h.cfg.PartnerUserKeyGroup
	switch {
	case r.Method == "GET":
		keys, err := h.store.ServiceKeys(ctx, m)
		if err != nil {
			serviceFailure(w, err)
			return
		}
		writeJSON(w, keys)
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/keys"):
		var in struct {
			Name string `json:"name"`
		}
		if !readPersonalJSON(w, r, &in) {
			return
		}
		op := r.Header.Get("Idempotency-Key")
		if err = h.store.BeginServiceMint(ctx, m, op, in.Name); err != nil {
			serviceFailure(w, err)
			return
		}
		key, err := h.maasClient.CreateServiceKey(ctx, m.Login, group, in.Name, m.Actor, op)
		if err == nil {
			var expiry time.Time
			expiry, err = time.Parse(time.RFC3339, key.MintExpiresAt)
			if err == nil {
				err = h.store.FinishServiceMint(ctx, m, op, key.ID, expiry)
			}
		}
		if err != nil {
			// The client may already be gone. Persist the block and compensate
			// independently of the caller; never log the create response.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			blockErr := h.store.BlockServiceMint(cleanup, m, op)
			revoked := false
			if key != nil && key.ID != "" {
				status, revokeErr := h.maasClient.RevokeUserAPIKey(cleanup, key.ID, m.Login, group)
				revoked = revokeErr == nil && status >= 200 && status < 300
				if revoked && blockErr == nil && key.Labels["enmaas.operation_id"] == op {
					blockErr = h.store.ConfirmServiceRevoked(cleanup, m, op, key.ID)
				}
			}
			slog.Error("service mint needs reconciliation", "account", m.Account, "operation", op, "blocked", blockErr == nil, "compensated", revoked)
			http.Error(w, "mint requires reconciliation", 503)
			return
		}
		writeJSON(w, map[string]string{"id": key.ID, "key": key.Key, "expires_at": key.MintExpiresAt})
	case r.Method == "DELETE" || (r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/disable")):
		id := r.PathValue("key")
		if r.Method == "DELETE" && id == "" {
			http.Error(w, "key required", 400)
			return
		}
		if err = h.store.StartServiceRevocation(ctx, m, id); err != nil {
			serviceFailure(w, err)
			return
		}
		keys, err := h.store.ServiceKeys(ctx, m)
		if err != nil {
			serviceFailure(w, err)
			return
		}
		pending := false
		for _, k := range keys {
			if id != "" && id != k.ID {
				continue
			}
			if k.State == "uncertain" || k.State == "minting" {
				continue
			}
			if k.State != "revoking" {
				continue
			}
			status, err := h.maasClient.RevokeUserAPIKey(ctx, k.ID, m.Login, group)
			if err != nil || status < 200 || status >= 300 || h.store.FinishServiceRevocation(ctx, m, k.ID) != nil {
				pending = true
			}
		}
		if id == "" {
			inventory, err := h.maasClient.ListUserAPIKeys(ctx, m.Login, group)
			if err != nil {
				pending = true
			}
			for _, k := range inventory {
				if k.Username != m.Login || k.ID == "" {
					pending = true
					continue
				}
				if k.Status != "revoked" && k.Status != "expired" {
					status, err := h.maasClient.RevokeUserAPIKey(ctx, k.ID, m.Login, group)
					if err != nil || status < 200 || status >= 300 {
						pending = true
						continue
					}
				}
				if op := k.Labels["enmaas.operation_id"]; op != "" {
					if err := h.store.ConfirmServiceRevoked(ctx, m, op, k.ID); err != nil {
						pending = true
					}
				}
			}
			final, err := h.store.ServiceKeys(ctx, m)
			if err != nil {
				pending = true
			}
			for _, k := range final {
				if k.State != "revoked" {
					pending = true
				}
			}
		}
		if pending {
			http.Error(w, "revocation pending reconciliation", 503)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", 405)
	}
}

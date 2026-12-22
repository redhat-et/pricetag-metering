package storage

import (
	"math"
	"slices"
)

// ServiceAccess is a server-side snapshot for one request, never a client
// payload. The resolver must supply the current catalog/grant intersection
// after restrictions, including AIBH, and the settled spend across all keys.
// Keep admission disabled until those reads and rate pinning are wired.
type ServiceAccess struct {
	Actor, Payer                                    string
	Active                                          bool
	SelectionRevision, PolicyRevision, RateRevision int64
	Selected, Eligible                              []string
	FreeOnly, PolicyFreeOnly                        bool
	Prices                                          map[string]ModelPrice
	Budget                                          *ServiceBudget
}

// Use the ledger's eight decimal places so sub-cent calls accumulate.
type ServiceBudget struct {
	ParentLimit, ParentSpent, ActorSpent int64
	Cap                                  *int64
	TokenLimit, TokensUsed               int64
}

func (b ServiceBudget) Headroom() int64 {
	left := b.ParentLimit - b.ParentSpent
	if b.Cap != nil {
		left = min(left, *b.Cap-b.ActorSpent)
	}
	return max(0, left)
}

// A missing row must never look like a zero-priced model. Reasoning is
// billed at the output rate in v1; list prices are for savings only.
func (a ServiceAccess) modelAccess(model string) (free bool, denial string) {
	if model == "" || !slices.Contains(a.Eligible, model) {
		return false, PolicyReasonModelNotAllowed
	}
	p, ok := a.Prices[model]
	if !ok || p.Model != model || p.Deprecated || a.RateRevision <= 0 {
		return false, "price_unavailable"
	}
	free, valid := servicePrice(p)
	if !valid {
		return false, "price_unavailable"
	}
	if !free && (a.FreeOnly || a.PolicyFreeOnly) {
		return false, "free_only"
	}
	return free, ""
}

func servicePrice(p ModelPrice) (free, valid bool) {
	free = true
	for _, cost := range []float64{p.InputCost, p.OutputCost, p.CacheReadCost, p.CacheWriteCost} {
		if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 {
			return false, false
		}
		free = free && cost == 0
	}
	return free, true
}

func (a ServiceAccess) Denial(model string) string {
	b := a.Budget
	if !a.Active || a.Actor == "" || a.Payer == "" || a.PolicyRevision <= 0 || a.SelectionRevision <= 0 ||
		b == nil || b.ParentLimit < 0 || b.ParentSpent < 0 || b.ActorSpent < 0 ||
		b.TokenLimit < 0 || b.TokensUsed < 0 || (b.Cap != nil && *b.Cap < 0) {
		return "service_account_unavailable"
	}
	if !slices.Contains(a.Selected, model) {
		return PolicyReasonModelNotAllowed
	}
	free, reason := a.modelAccess(model)
	if reason != "" {
		return reason
	}
	if b.TokenLimit > 0 && b.TokensUsed >= b.TokenLimit {
		return "token_limit"
	}
	if !free && b.Headroom() == 0 {
		if b.ParentSpent >= b.ParentLimit {
			return "quota_exhausted"
		}
		return "service_account_cap"
	}
	return ""
}

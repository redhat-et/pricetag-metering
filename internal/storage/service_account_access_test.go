package storage

import "testing"

func TestServiceAccountAccess(t *testing.T) {
	const usd int64 = 100000000
	cap := 20 * usd
	b := ServiceBudget{ParentLimit: 100 * usd, ParentSpent: 88 * usd, ActorSpent: 5 * usd, Cap: &cap, TokenLimit: 10}
	a := ServiceAccess{
		Actor: "ci", Payer: "owner", Active: true, SelectionRevision: 1, PolicyRevision: 2, RateRevision: 3,
		Selected: []string{"free", "paid"}, Eligible: []string{"free", "paid", "new"},
		Prices: map[string]ModelPrice{"free": {Model: "free"}, "paid": {Model: "paid", CacheWriteCost: 0.001}, "new": {Model: "new"}},
		Budget: &b,
	}
	check := func(model, want string) {
		t.Helper()
		if got := a.Denial(model); got != want {
			t.Fatalf("%s: got %q want %q", model, got, want)
		}
	}
	if b.Headroom() != 12*usd {
		t.Fatal("parent must constrain actor")
	}
	check("paid", "")
	check("new", "model_not_allowed")
	check("Paid", "model_not_allowed")
	a.Eligible = []string{"free"}
	check("paid", "model_not_allowed")
	a.Eligible = []string{"free", "paid"}
	a.PolicyFreeOnly = true
	check("paid", "free_only")
	a.PolicyFreeOnly = false
	a.FreeOnly = true
	a.Prices["free"] = ModelPrice{Model: "free", CacheReadCost: 1}
	check("free", "free_only")
	delete(a.Prices, "free")
	check("free", "price_unavailable")
	a.Prices["free"] = ModelPrice{Model: "free"}
	a.FreeOnly = false
	b.ActorSpent = cap - 1
	check("paid", "")
	b.ActorSpent++
	check("paid", "service_account_cap")
	// Relinking to a fresh pool does not clear the actor's period spend.
	b.ParentSpent = 0
	check("paid", "service_account_cap")
	check("free", "")
	cap = 0
	check("paid", "service_account_cap")
	b.Cap = nil
	check("paid", "")
	b.ParentSpent = b.ParentLimit
	check("paid", "quota_exhausted")
	check("free", "")
	b.TokensUsed = 10
	check("free", "token_limit")
	a.Budget = nil
	check("free", "service_account_unavailable")
}

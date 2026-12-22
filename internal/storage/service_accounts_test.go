package storage

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestServiceLoginReservation(t *testing.T) {
	for _, login := range []string{"sa:", "sa:ci", " SA:ci\t"} {
		var s Store
		ctx := context.Background()
		if _, err := s.ProvisionLogin(ctx, "admin", LoginProvision{Subject: login}); err == nil {
			t.Fatal("provisioned reserved login")
		}
		if _, err := s.EnsureServiceIdentity(ctx, "", login, "CI"); err == nil {
			t.Fatal("legacy identity claimed reserved login")
		}
		stats, err := s.GetMonthlyUsageWithModelAllowed(ctx, login, "free", true, true)
		if err != nil || stats.Allowed || stats.HasAccess || stats.ModelAllowed || stats.DenyReason != PolicyReasonModelNotAllowed {
			t.Fatalf("reserved login: %+v %v", stats, err)
		}
	}
	for _, login := range []string{"sa", "sarah@example.org", "team:sa:ci", "service:ci"} {
		if IsServiceLogin(login) {
			t.Fatalf("blocked %s", login)
		}
	}
}

func TestServiceAccountPending(t *testing.T) {
	s, ctx := openTestStore(t)
	if err := s.migrateServiceAccounts(ctx); err != nil {
		t.Fatal(err)
	}
	tenant, err := s.EnsureDefaultTenant(ctx)
	if err != nil {
		t.Fatal(err)
	}
	user := uuid.NewString()
	_, err = s.CreatePartnerUser(ctx, "admin", user, map[string]any{
		"email": "owner@example.org", "first_name": "Test", "last_name": "Owner", "cost_center": "CC42",
	})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := s.SyncPartnerUserSubject(ctx, tenant, user)
	if err != nil {
		t.Fatal(err)
	}
	request := uuid.NewString()
	create := func() (string, error) {
		return s.createPendingPersonalAccount(ctx, tenant, owner, request, PersonalSettings{Name: "CI", Purpose: "builds"})
	}
	id, err := create()
	if err != nil {
		t.Fatal(err)
	}
	if again, err := create(); err != nil || again != id {
		t.Fatalf("retry: %s %v", again, err)
	}
	var ok bool
	err = s.db.QueryRowContext(ctx, `SELECT p.status='pending' AND p.external_id='sa:'||p.subject_id::text
		AND a.cost_center='CC42' AND a.policy_id IS NULL AND a.monthly_cap_cents IS NULL
		AND NOT EXISTS(SELECT FROM service_account_models WHERE subject_id=a.subject_id)
		FROM policy_subjects p JOIN service_accounts a USING(tenant_id,subject_id)
		WHERE a.subject_id=$1 AND a.owner_id=$2`, id, owner).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("pending account: %v %v", ok, err)
	}
	for _, bad := range [][2]string{{tenant, id}, {uuid.NewString(), owner}} {
		if _, err := s.createPendingPersonalAccount(ctx, bad[0], bad[1], uuid.NewString(), PersonalSettings{Name: "CI", Purpose: "builds"}); err == nil {
			t.Fatal("accepted nonhuman or cross-tenant owner")
		}
	}
	if _, err := s.db.Exec(`UPDATE partner_users SET active=false WHERE user_id=$1`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := create(); err == nil {
		t.Fatal("inactive owner")
	}
}

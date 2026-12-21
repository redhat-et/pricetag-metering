package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/redhat-et/pricetag-metering/internal/storage"
)

type oidcProvisioner interface {
	CreatePartnerUser(ctx context.Context, actor, userID string, tags map[string]any) (storage.PartnerUser, error)
}

// OIDCUserID derives the directory UUID of a person whose provider issues none.
// An import of existing users must use the same derivation, so that a first
// login finds the imported row.
func OIDCUserID(issuer, subject string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(issuer+"#"+strings.ToLower(strings.TrimSpace(subject)))).String()
}

func (h *AuthHandler) deriveOIDCIdentity(claims *oidcClaims) error {
	var subject string
	switch h.cfg.OIDC.SubjectClaim {
	case "":
		return nil
	case "sub":
		subject = claims.Subject
	case "preferred_username":
		subject = claims.Username
	default:
		return fmt.Errorf("unsupported OIDC_SUBJECT_CLAIM %q", h.cfg.OIDC.SubjectClaim)
	}
	if strings.TrimSpace(subject) == "" {
		return fmt.Errorf("claim %q is empty", h.cfg.OIDC.SubjectClaim)
	}
	// The email becomes the login that keys and spend are recorded under, so
	// its letter case must not change between logins.
	claims.Email = strings.ToLower(strings.TrimSpace(claims.Email))
	claims.RhatUUID = OIDCUserID(h.cfg.OIDC.IssuerURL, subject)
	return nil
}

func (h *AuthHandler) provisionOIDCUser(ctx context.Context, claims oidcClaims) (storage.PartnerUser, error) {
	store, ok := h.oidcStore.(oidcProvisioner)
	if !ok {
		return storage.PartnerUser{}, errors.New("the directory cannot create users")
	}
	// The email domain decides who gets an account, so an address the provider
	// reports as unverified is refused. Some providers send no such claim.
	if v := claims.EmailVerified; v != nil && !strings.EqualFold(fmt.Sprint(v), "true") {
		return storage.PartnerUser{}, errors.New("email is not verified")
	}
	email := strings.TrimSpace(claims.Email)
	_, domain, found := strings.Cut(email, "@")
	if !found || !containsFold(h.cfg.OIDC.AllowedEmailDomains, domain) {
		return storage.PartnerUser{}, errors.New("email domain is not allowed")
	}
	first, last := strings.TrimSpace(claims.GivenName), strings.TrimSpace(claims.FamilyName)
	if first == "" {
		first = email
	}
	if last == "" {
		last = "-"
	}
	return store.CreatePartnerUser(ctx, "oidc", claims.RhatUUID, map[string]any{
		"email": email, "first_name": first, "last_name": last,
	})
}

func containsFold(values []string, want string) bool {
	for _, v := range values {
		if strings.EqualFold(strings.TrimSpace(v), want) {
			return true
		}
	}
	return false
}

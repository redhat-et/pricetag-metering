package identity

import "strings"

// IsServiceLogin reserves even malformed or case-variant workload names.
func IsServiceLogin(login string) bool {
	login = strings.TrimSpace(login)
	return strings.HasPrefix(strings.ToLower(login), "sa:") || strings.HasPrefix(strings.ToLower(login), "sa-policy:")
}

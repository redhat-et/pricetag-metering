package dashboard

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// clusterGoldenHashes retains the pre-theme cluster baseline. Strip only the
// intentional theme hooks and literal-color wrappers before comparison so this
// still guards unrelated changes to the unified cluster pages.
var clusterGoldenHashes = map[string]string{
	"account.html":   "92ed24e51539135839d96a7bb82da669856922934551d60bd5ff334d22688d43",
	"admin.html":     "bdcdcbe4b52c87f77c49b08d9ce4e2fc75b8ee53d82e54579f85e68587f95f00",
	"dashboard.html": "cb84b28c486c654020d4b30e72412c4d397e0a1188f0e3d06b954ab70c036bc5",
	"manager.html":   "e61803baa41434fb090bd7122e4278ff8d2994be744f364a833dacc7ea5dfff5",
}

// TestClusterModeBytesMatchMain guards non-theme cluster markup.
func TestClusterModeBytesMatchMain(t *testing.T) {
	for name, want := range clusterGoldenHashes {
		cluster := readMode(t, name, false)
		baseline := strings.ReplaceAll(string(cluster), "<script src=\"/assets/theme/theme.js\"></script>\n", "")
		baseline = strings.ReplaceAll(baseline, "<link rel=\"stylesheet\" href=\"/assets/theme/theme.css\">\n", "")
		baseline = regexp.MustCompile(`var\(--theme-[a-f0-9]{6},(#[a-fA-F0-9]{6})\)`).ReplaceAllString(baseline, "$1")
		got := fmt.Sprintf("%x", sha256.Sum256([]byte(baseline)))
		if got != want {
			t.Errorf("%s: cluster-mode bytes drifted from origin/main (sha256 %s != golden %s)", name, got, want)
		}
	}
}

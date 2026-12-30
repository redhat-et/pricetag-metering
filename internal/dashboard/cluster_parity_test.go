package dashboard

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

// clusterGoldenHashes pins each unified template's cluster-mode render to the
// exact bytes origin/main served for that page. The PR contract is that
// cluster output stays byte-identical to main, so a correctly marked but
// whitespace- or content-drifted cluster block must fail CI instead of
// silently shipping a divergent page. The marker scan in mode_test.go cannot
// catch that class of drift; only a byte compare can.
var clusterGoldenHashes = map[string]string{
	"account.html":   "36859a6abdaea68d3561336b10adc9a1aa0e8288b8d65decb482d03f33deea90",
	"admin.html":     "bdcdcbe4b52c87f77c49b08d9ce4e2fc75b8ee53d82e54579f85e68587f95f00",
	"dashboard.html": "1efdbfd7e4867562e1f5967457c54102baa9697938d71e507653bc68b3372626",
	"manager.html":   "e3590885d64b2bbd2fc7983df3d348109974d67257dab47ec7fc6d63016f0b9f",
}

// TestClusterModeBytesMatchMain guards the byte-identical guarantee.
func TestClusterModeBytesMatchMain(t *testing.T) {
	for name, want := range clusterGoldenHashes {
		cluster := readMode(t, name, false)
		got := fmt.Sprintf("%x", sha256.Sum256(cluster))
		if got != want {
			t.Errorf("%s: cluster-mode bytes drifted from origin/main (sha256 %s != golden %s)", name, got, want)
		}
	}
}

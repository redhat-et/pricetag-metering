package dashboard

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestThemeAssets(t *testing.T) {
	for _, tc := range []struct {
		path        string
		status      int
		contentType string
	}{
		{"/assets/theme/theme.js", 200, "javascript"},
		{"/assets/theme/theme.css", 200, "text/css"},
		{"/assets/theme/", 404, ""},
		{"/assets/theme/dashboard.html", 404, ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			ServeThemeAsset(w, httptest.NewRequest("GET", tc.path, nil))
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d", w.Code, tc.status)
			}
			if tc.status == 200 {
				if !strings.Contains(w.Header().Get("Content-Type"), tc.contentType) {
					t.Fatal(w.Header())
				}
				if w.Header().Get("Cache-Control") != "public, max-age=0, must-revalidate" {
					t.Fatal("missing cache policy")
				}
			}
		})
	}
}

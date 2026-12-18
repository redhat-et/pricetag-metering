package dashboard

import (
	"bytes"
	"net/http"
	"time"
)

// ServeThemeAsset exposes only the two public appearance assets, without listings.
func ServeThemeAsset(w http.ResponseWriter, r *http.Request) {
	var name string
	switch r.URL.Path {
	case "/assets/theme/theme.js":
		name = "theme.js"
	case "/assets/theme/theme.css":
		name = "theme.css"
	default:
		http.NotFound(w, r)
		return
	}
	data, err := ThemeFS.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

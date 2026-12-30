package dashboard

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
)

//go:embed model-colors.js
var modelColors []byte

// ModelColorsStorageKey is the sessionStorage key shared between the registry
// and session-boundary clear hooks (login.html, session-view-dialog.html).
const ModelColorsStorageKey = "enmaas-model-colors-v1"

var (
	modelColorsMarker      = []byte("/* MODEL_COLORS */")
	modelColorsScopeHolder = []byte(`"__MODEL_COLOR_SCOPE__"`)
)

// WithModelColors injects the shared per-session ModelColors registry into a
// dashboard template, binding it to the caller's opaque scope token. The
// marker lives inside an inline <script> so the unmodified template still
// parses; a missing marker is an error so template drift cannot silently ship
// charts with per-visualization colors.
func WithModelColors(page []byte, scope string) ([]byte, error) {
	idx := bytes.Index(page, modelColorsMarker)
	if idx < 0 {
		return nil, errors.New("dashboard: model color marker not found")
	}
	scopeIdx := bytes.Index(modelColors, modelColorsScopeHolder)
	if scopeIdx < 0 {
		return nil, errors.New("dashboard: model color scope placeholder not found")
	}
	scopeLit, err := json.Marshal(scope)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(page)-len(modelColorsMarker)+len(modelColors)-len(modelColorsScopeHolder)+len(scopeLit))
	out = append(out, page[:idx]...)
	out = append(out, modelColors[:scopeIdx]...)
	out = append(out, scopeLit...)
	out = append(out, modelColors[scopeIdx+len(modelColorsScopeHolder):]...)
	out = append(out, page[idx+len(modelColorsMarker):]...)
	return out, nil
}

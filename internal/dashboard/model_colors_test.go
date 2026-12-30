package dashboard

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestWithModelColorsInjectsRegistry(t *testing.T) {
	page := []byte("<html><script>/* MODEL_COLORS */</script></html>")
	out, err := WithModelColors(page, "deadbeef01234567")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, modelColorsMarker) {
		t.Fatal("model color marker was not replaced")
	}
	if bytes.Contains(out, modelColorsScopeHolder) {
		t.Fatal("scope placeholder was not replaced")
	}
	if !bytes.Contains(out, []byte("const ModelColors = ((scope) => {")) {
		t.Fatal("shared ModelColors registry was not injected")
	}
	if !bytes.Contains(out, []byte(`})("deadbeef01234567");`)) {
		t.Fatal("scope literal was not bound to the registry IIFE")
	}

	// Empty scope stays an empty JS string literal.
	emptyOut, err := WithModelColors(page, "")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(emptyOut, []byte(`})("");`)) {
		t.Fatal("empty scope must bind an empty string literal")
	}

	// Arbitrary characters in scope must be JSON-escaped so they can never
	// break out of the string literal.
	trickyOut, err := WithModelColors(page, `a"b\c`+"\n")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(trickyOut, []byte(`})("a\"b\\c\n");`)) {
		t.Fatalf("scope was not safely quoted: %s", trickyOut)
	}

	if _, err := WithModelColors([]byte("<html>no marker</html>"), "scope"); err == nil {
		t.Fatal("missing marker must be an error")
	}
}

func TestModelColorStorageKeyMatchesClearHooks(t *testing.T) {
	want := "'" + ModelColorsStorageKey + "'"
	if !bytes.Contains(modelColors, []byte(want)) {
		t.Errorf("model-colors.js does not use storage key %s", want)
	}
	for _, name := range []string{"login.html", "session-view-dialog.html"} {
		data, err := FS.ReadFile(name)
		if err != nil && name == "session-view-dialog.html" {
			data = sessionViewDialog
			err = nil
		}
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(data, []byte("sessionStorage.removeItem("+want+")")) {
			t.Errorf("%s must clear %s on session boundary", name, want)
		}
	}
}

func TestModelColorRegistryIsSharedAcrossPagesAndModes(t *testing.T) {
	for _, name := range []string{"dashboard.html", "manager.html", "account.html"} {
		data, err := FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, standalone := range []bool{false, true} {
			page, err := ForMode(data, standalone)
			if err != nil {
				t.Fatalf("%s standalone=%v: %v", name, standalone, err)
			}
			injected, err := WithModelColors(page, "test-scope")
			if err != nil {
				t.Fatalf("%s standalone=%v: %v", name, standalone, err)
			}
			if bytes.Contains(injected, modelColorsMarker) {
				t.Errorf("%s standalone=%v: marker survived injection", name, standalone)
			}
			if !bytes.Contains(injected, []byte("const ModelColors = ((scope) => {")) {
				t.Errorf("%s standalone=%v: registry missing from page", name, standalone)
			}
		}
	}
}

func TestModelChartsUseSharedColorRegistry(t *testing.T) {
	checks := map[string][]string{
		"dashboard.html": {
			"const OTHER_SLICE_COLOR=ModelColors.OTHER_COLOR;",
			"ModelColors.register(top)",
			"other?OTHER_SLICE_COLOR:ModelColors.color(name)",
			"d.item===null?OTHER_SLICE_COLOR:ModelColors.color(d.label)",
		},
		"manager.html": {
			"ModelColors.register(top)",
			"const color=other?ModelColors.OTHER_COLOR:ModelColors.color(n)",
			"d.other?ModelColors.OTHER_COLOR:ModelColors.color(d.name)",
		},
		"account.html": {
			"ModelColors.register(top)",
			"var color=other?ModelColors.OTHER_COLOR:ModelColors.color(n)",
			"var color = r._other ? ModelColors.OTHER_COLOR : ModelColors.color(r.model)",
			"var c=ModelColors.color(model);",
		},
	}
	for name, wants := range checks {
		for _, standalone := range []bool{false, true} {
			data := readMode(t, name, standalone)
			for _, want := range wants {
				if !bytes.Contains(data, []byte(want)) {
					t.Errorf("%s standalone=%v no longer uses the shared registry: missing %q", name, standalone, want)
				}
			}
		}
	}

	// The old per-visualization palettes must not come back: those were the
	// source of the same model changing color between charts.
	for _, tc := range []struct{ name, unwanted string }{
		{"dashboard.html", "var palette=['#4da0f8','#eba830'"},
		{"manager.html", "const palette=['#4da0f8','#3dcc6e'"},
		{"account.html", "var MODEL_PALETTE="},
	} {
		if bytes.Contains(readMode(t, tc.name, false), []byte(tc.unwanted)) {
			t.Errorf("%s still declares the old per-chart palette %q", tc.name, tc.unwanted)
		}
	}
}

// Injecting the registry must leave every page's inline scripts syntactically
// valid in both deployment modes.
func TestModelColorInjectionParses(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available; injected dashboard scripts are parsed in CI where node exists")
	}
	for _, name := range []string{"dashboard.html", "manager.html", "account.html"} {
		data, err := FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, standalone := range []bool{false, true} {
			page, err := ForMode(data, standalone)
			if err != nil {
				t.Fatalf("%s standalone=%v: %v", name, standalone, err)
			}
			injected, err := WithModelColors(page, "test-scope")
			if err != nil {
				t.Fatalf("%s standalone=%v: %v", name, standalone, err)
			}
			src := string(injected)
			for i := 0; ; i++ {
				start := strings.Index(src, "<script")
				if start < 0 {
					break
				}
				openEnd := strings.Index(src[start:], ">")
				if openEnd < 0 {
					t.Fatalf("%s: unterminated script tag", name)
				}
				openEnd += start
				closeRel := strings.Index(src[openEnd+1:], "</script>")
				if closeRel < 0 {
					t.Fatalf("%s: unterminated inline script", name)
				}
				body := src[openEnd+1 : openEnd+1+closeRel]
				src = src[openEnd+1+closeRel+len("</script>"):]
				if strings.TrimSpace(body) == "" {
					continue
				}
				path := filepath.Join(t.TempDir(), "inline.js")
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				if out, err := exec.Command(nodePath, "--check", path).CombinedOutput(); err != nil {
					t.Fatalf("%s standalone=%v: inline script %d does not parse: %v\n%s", name, standalone, i, err, out)
				}
			}
		}
	}
}

// /account loads models, timeline and recent activity in parallel. The
// timeline and recent renderers must wait for the models response to seed
// the registry and ignore superseded range fetches.
func TestAccountCoordinatesInitialColorAssignment(t *testing.T) {
	data := readMode(t, "account.html", false)
	for _, want := range []string{
		"var usageGeneration = 0, recentGeneration = 0;",
		"var colorsReady = api('/api/v1/me/usage/models?'+rangeQuery())",
		"modelColorsReady = colorsReady;",
		"state.timeline = Array.isArray(buckets) ? buckets : [];\n        renderSelfTimeline();",
		"if(rgen !== recentGeneration) return;",
		"loadRecent(colorsReady);",
		"ModelColors.register(rows.map(function(e){ return e.model; }));",
	} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("account.html no longer coordinates model color assignment: missing %q", want)
		}
	}
	// The success path must not be overwritten by a duplicated error block.
	if got := bytes.Count(data, []byte("Could not load transactions.")); got != 1 {
		t.Errorf("account.html has %d recent-transaction error blocks, want 1", got)
	}
}

// Every manager data-load path that draws the timeline must seed the
// token-ranked model list first so the timeline's metric-specific top 7
// cannot claim colors ahead of it.
func TestManagerSeedsModelColorsBeforeTimeline(t *testing.T) {
	for _, standalone := range []bool{false, true} {
		src := string(readMode(t, "manager.html", standalone))
		for _, call := range []string{"renderTimeline(d.timeline||[]);", "renderTimeline(chartsCache.timeline);"} {
			idx := strings.Index(src, call)
			if idx < 0 {
				if standalone && call == "renderTimeline(chartsCache.timeline);" {
					continue
				}
				t.Fatalf("manager.html standalone=%v: missing %q", standalone, call)
			}
			windowStart := idx - 260
			if windowStart < 0 {
				windowStart = 0
			}
			if !strings.Contains(src[windowStart:idx], "registerChartModelColors();") {
				t.Errorf("manager.html standalone=%v: %q is not preceded by registerChartModelColors()", standalone, call)
			}
		}
	}
}

// The registry palette is the source of truth for model colors. The pages'
// remaining categorical palettes color non-model slices, so they must not
// drift from it.
func TestSharedModelPaletteMatchesChartPalettes(t *testing.T) {
	paletteRE := regexp.MustCompile(`const PALETTE = \[([^\]]+)\]`)
	hexRE := regexp.MustCompile(`#[0-9a-fA-F]{6}`)
	shared := paletteRE.FindSubmatch(modelColors)
	if shared == nil {
		t.Fatal("model-colors.js: palette not found")
	}
	want := strings.Join(hexRE.FindAllString(string(shared[1]), -1), ",")
	for _, name := range []string{"dashboard.html", "manager.html", "user-dashboard.html"} {
		data := readMode(t, name, false)
		chartRE := regexp.MustCompile(`(?m)(?:const|var) (?:COLORS|PIE_COLORS)\s*=\s*\[([^\]]+)\]`)
		m := chartRE.FindSubmatch(data)
		if m == nil {
			t.Fatalf("%s: categorical palette not found", name)
		}
		if got := strings.Join(hexRE.FindAllString(string(m[1]), -1), ","); got != want {
			t.Errorf("%s: palette drifted from model-colors.js", name)
		}
	}
}

// The registry's actual contract, exercised in the same JS engine the pages
// run in: distinct colors, order-independent lookups, session persistence,
// scope isolation, and safe behavior when storage is absent or corrupted.
func TestModelColorRegistryBehavior(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available; model color behavior is exercised in CI where node exists")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "model-colors.js"), modelColors, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const rawSource = fs.readFileSync('./model-colors.js', 'utf8');
const PALETTE = ['#4da0f8','#eba830','#a88cf8','#38d4c2','#e8554e','#f778ba','#b8d94a','#6e7bf2','#b07a48','#ff8c69','#79c0ff','#d2a8ff','#56d4dd','#e3b341','#8090a8'];
const KEY = 'enmaas-model-colors-v1';
function makeStorage(initial) {
  const data = Object.assign(Object.create(null), initial || {});
  return {
    getItem(k) { return Object.prototype.hasOwnProperty.call(data, k) ? data[k] : null; },
    setItem(k, v) { data[k] = String(v); },
    removeItem(k) { delete data[k]; },
  };
}
function load(storage, scope = '', winExtra = {}) {
  const src = rawSource.replace('"__MODEL_COLOR_SCOPE__"', JSON.stringify(scope));
  const loc = winExtra.location;
  const ctx = vm.createContext({URL, location: loc, window: Object.assign({sessionStorage: storage}, winExtra)});
  vm.runInContext(src + '\nglobalThis.registry = ModelColors;', ctx);
  return ctx.registry;
}

const storage = makeStorage();
const first = load(storage);
const models = ['claude-opus-4-8','claude-sonnet-4-6','gpt-5.5','rits/zai-org/glm-5-3','rits/Amazon-FMR/Ergo','m6','m7','m8','m9','m10','m11','m12','m13','m14','m15'];
first.register(models);
const assigned = models.map(m => first.color(m));
assert.deepEqual(assigned, PALETTE, 'first 15 models must get distinct palette colors in order');
for (const c of assigned) {
  assert.match(c, /^#[0-9a-f]{6}$/);
  assert.notEqual(c, first.OTHER_COLOR);
}
assert.equal(first.color('__other__'), '#5b6b82');
assert.equal(first.color('Other'), '#5b6b82');
assert.equal(first.color('Other (3)'), '#5b6b82');
assert.equal(first.color('Other — 3 models'), '#5b6b82');
assert.equal(first.color(''), '#5b6b82');
assert.deepEqual(models.slice().reverse().map(m => first.color(m)), assigned.slice().reverse());
assert.equal(first.color('extra-model'), assigned[0]);
assert.equal(first.color('extra-model-2'), assigned[1]);

// Restoring in a new page keeps every color, including past the 15-color wrap.
const second = load(storage);
assert.deepEqual(models.map(m => second.color(m)), assigned);
assert.equal(second.color('extra-model-2'), assigned[1]);
assert.equal(second.color('extra-model'), assigned[0]);

// Batch registration persists once, not once per model.
let writes = 0;
const counting = makeStorage();
const rawSet = counting.setItem;
counting.setItem = (k, v) => { writes++; rawSet(k, v); };
load(counting).register(['alpha', 'beta', 'gamma']);
assert.equal(writes, 1);

// Stored names are normalized; non-strings and corrupt payloads are ignored/purged.
const padded = load(makeStorage({[KEY]: JSON.stringify({scope: '', order: [123, {}, null, ' alpha ']})} ));
assert.equal(padded.color('alpha'), PALETTE[0]);
const tricky = load(makeStorage({[KEY]: JSON.stringify({scope: '', order: ['a', 'b'], colors: {a: '#4da0f8', b: '#4da0f8'}})}));
assert.equal(tricky.color('a'), '#4da0f8');
assert.equal(tricky.color('b'), '#eba830');
const brokenStorage = makeStorage({[KEY]: '{not json'});
const broken = load(brokenStorage);
assert.equal(brokenStorage.getItem(KEY), null);
assert.equal(broken.color('x'), PALETTE[0]);
const noStorage = load(null);
assert.equal(noStorage.color('x'), PALETTE[0]);
noStorage.register('not-an-array');
noStorage.register([123, {}, null, 'after-non-strings']);
assert.equal(noStorage.color('after-non-strings'), PALETTE[1]);

// Different effective user purges stale storage and starts fresh.
const scopedStorage = makeStorage();
load(scopedStorage, 'alice-hash').register(['a', 'b']);
assert.equal(load(scopedStorage, 'alice-hash').color('b'), PALETTE[1]);
const bob = load(scopedStorage, 'bob-hash');
assert.equal(scopedStorage.getItem(KEY), null);
assert.equal(bob.color('b'), PALETTE[0]);

// clear() resets both storage and in-memory state.
const clearStorage = makeStorage();
const clearUser = load(clearStorage, 'alice-hash');
clearUser.register(['a', 'b']);
clearUser.clear();
assert.equal(clearStorage.getItem(KEY), null);
assert.equal(clearUser.color('b'), PALETTE[0]);

// Bubble-phase click listener attaches to window (so document-level handlers
// such as session-view-dialog.html run first), respects preventDefault and
// modifiers, and matches same-origin /logout and /admin/impersonate URLs.
const winListeners = [];
const loc = {origin: 'https://dashboard.example', href: 'https://dashboard.example/dashboard'};
const clickStorage = makeStorage();
const clickRegistry = load(clickStorage, 'alice-hash', {
  location: loc,
  addEventListener(type, fn, capture) { winListeners.push({type, fn, capture}); },
});
clickRegistry.register(['a', 'b']);
const clickListener = winListeners.find(l => l.type === 'click');
assert.ok(clickListener && clickListener.capture === false);
function makeTarget(href, target = '') {
  const link = {tagName: 'A', href, target, hasAttribute: () => false, getAttribute: attr => attr === 'href' ? href : ''};
  return {closest: sel => sel === 'a[href]' ? link : null};
}
function dispatchBubble(target, extra = {}) {
  const ev = Object.assign({defaultPrevented: false, button: 0, target, preventDefault() { this.defaultPrevented = true; }}, extra);
  // Simulate session-view-dialog.html on document running before window.
  if (extra._docPrevent) ev.preventDefault();
  clickListener.fn(ev);
}
dispatchBubble(makeTarget('/admin/impersonate?as=bob'), {_docPrevent: true});
assert.notEqual(clickStorage.getItem(KEY), null);
dispatchBubble(makeTarget('/logout'), {ctrlKey: true});
assert.notEqual(clickStorage.getItem(KEY), null);
dispatchBubble(makeTarget('/logout', '_blank'));
assert.notEqual(clickStorage.getItem(KEY), null);
dispatchBubble(makeTarget('https://other.example/logout'));
assert.notEqual(clickStorage.getItem(KEY), null);
dispatchBubble(makeTarget('/logout#top'));
assert.equal(clickStorage.getItem(KEY), null);
clickRegistry.register(['a', 'b']);
dispatchBubble(makeTarget('https://dashboard.example/admin/impersonate?as=bob'));
assert.equal(clickStorage.getItem(KEY), null);
`
	scriptPath := filepath.Join(dir, "model-colors.test.cjs")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(nodePath, scriptPath)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("model color registry behavior failed: %v\n%s", err, out)
	}
}

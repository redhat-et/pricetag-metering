// Shared per-session model color registry.
//
// Model colors are assigned in first-seen order from one categorical palette
// and persisted in sessionStorage, so every chart and table across the
// dashboard uses the same color for the same model for the life of the tab.
// The first 15 distinct models never collide; after that colors repeat
// deterministically by position.
const ModelColors = ((scope) => {
  const PALETTE = ['#4da0f8','#eba830','#a88cf8','#38d4c2','#e8554e','#f778ba','#b8d94a','#6e7bf2','#b07a48','#ff8c69','#79c0ff','#d2a8ff','#56d4dd','#e3b341','#8090a8'];
  const OTHER_COLOR = '#5b6b82';
  const STORAGE_KEY = 'enmaas-model-colors-v1';
  const SCOPE = typeof scope === 'string' ? scope : '';
  let colors = Object.create(null);
  let order = [];

  const normalize = name => String(name ?? '').trim();
  function isOther(name) {
    const n = normalize(name).toLowerCase();
    return !n || n === '__other__' || n === 'other' ||
      n.startsWith('other (') || n.startsWith('other —') || n.startsWith('other -');
  }
  function storage() {
    try { return window.sessionStorage; } catch (_) { return null; }
  }
  function removeStored(store) {
    if (!store) return;
    try { store.removeItem(STORAGE_KEY); } catch (_) {}
  }
  function persist() {
    const store = storage();
    if (!store) return;
    try { store.setItem(STORAGE_KEY, JSON.stringify({scope: SCOPE, order})); } catch (_) {}
  }
  function assign(key) {
    if (!key || isOther(key) || colors[key]) return false;
    colors[key] = PALETTE[order.length % PALETTE.length];
    order.push(key);
    return true;
  }
  // Color is a pure function of position in order, so deriving colors on
  // restore keeps >15-model sessions stable and repairs corrupt entries.
  function load() {
    const store = storage();
    if (!store) return;
    try {
      const raw = store.getItem(STORAGE_KEY);
      if (!raw) return;
      const saved = JSON.parse(raw);
      if (!saved || saved.scope !== SCOPE || !Array.isArray(saved.order)) {
        removeStored(store);
        return;
      }
      for (const name of saved.order) {
        if (typeof name === 'string') assign(normalize(name));
      }
    } catch (_) {
      removeStored(store);
    }
  }
  function color(name) {
    if (isOther(name)) return OTHER_COLOR;
    const key = normalize(name);
    if (assign(key)) persist();
    return colors[key];
  }
  function register(names) {
    if (!Array.isArray(names)) return;
    let changed = false;
    for (const name of names) {
      if (typeof name === 'string' && assign(normalize(name))) changed = true;
    }
    if (changed) persist();
  }
  function clear() {
    colors = Object.create(null);
    order = [];
    removeStored(storage());
  }
  function isSessionBoundary(link) {
    const raw = link.getAttribute('href') || '';
    if (typeof location !== 'undefined' && location && location.href) {
      try {
        const url = new URL(link.href || raw, location.href);
        return url.origin === location.origin &&
          (url.pathname === '/logout' || url.pathname === '/admin/impersonate');
      } catch (_) {}
    }
    return raw === '/logout' || raw.startsWith('/logout?') || raw.startsWith('/logout#') ||
      raw === '/admin/impersonate' || raw.startsWith('/admin/impersonate?') || raw.startsWith('/admin/impersonate#');
  }
  // OIDC logout redirects off-site before /login can clear the registry.
  // Attach in the bubble phase on window (not document) so document-level
  // handlers such as session-view-dialog.html run first and can preventDefault
  // without losing this tab's colors if the confirmation modal is cancelled.
  if (typeof window !== 'undefined' && window.addEventListener) {
    window.addEventListener('click', event => {
      if (event.defaultPrevented || event.button !== 0 ||
          event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
      const link = event.target && typeof event.target.closest === 'function'
        ? event.target.closest('a[href]') : null;
      if (!link || link.hasAttribute('download') || (link.target && link.target !== '_self')) return;
      if (isSessionBoundary(link)) clear();
    }, false);
  }

  load();
  return {color, register, clear, OTHER_COLOR};
})("__MODEL_COLOR_SCOPE__");
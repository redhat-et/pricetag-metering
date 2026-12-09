(function () {
  'use strict';
  const key = 'enmaas-theme';
  const media = window.matchMedia('(prefers-color-scheme: light)');
  let preference = 'system';
  try { preference = localStorage.getItem(key) || 'system'; } catch (_) {}
  if (!['light', 'dark', 'system'].includes(preference)) preference = 'system';
  function apply() {
    const light = preference === 'light' || (preference === 'system' && media.matches);
    document.documentElement.dataset.theme = light ? 'light' : 'dark';
    document.documentElement.style.colorScheme = light ? 'light' : 'dark';
    if (window.Chart) Object.values(Chart.instances).forEach(chart => chart.update('none'));
  }
  apply();
  // Older Safari exposes only the legacy MediaQueryList listener API.
  if (media.addEventListener) media.addEventListener('change', apply);
  else media.addListener(apply);
  window.addEventListener('storage', function (event) {
    if (event.key !== key) return;
    preference = ['light', 'dark'].includes(event.newValue) ? event.newValue : 'system';
    const select = document.getElementById('theme-preference');
    if (select) select.value = preference;
    apply();
  });
  document.addEventListener('DOMContentLoaded', function () {
    const label = document.createElement('label');
    label.className = 'theme-picker';
    label.htmlFor = 'theme-preference';
    label.textContent = 'Appearance';
    const select = document.createElement('select');
    select.id = 'theme-preference';
    ['system', 'light', 'dark'].forEach(value => {
      const option = document.createElement('option');
      option.value = value;
      option.textContent = value[0].toUpperCase() + value.slice(1);
      select.appendChild(option);
    });
    select.value = preference;
    select.addEventListener('change', function () {
      preference = select.value;
      try { localStorage.setItem(key, preference); } catch (_) {}
      apply();
    });
    label.appendChild(select);
    const header = document.querySelector('.ab-right') || document.querySelector('.top .shell') || document.querySelector('.appbar');
    if (header) header.prepend(label);
    else {
      const container = document.createElement('div');
      container.className = 'theme-picker-standalone';
      container.appendChild(label);
      document.body.prepend(container);
    }
    if (window.Chart) {
      Chart.register({id:'enmaasTheme', beforeUpdate(chart) {
        const light = document.documentElement.dataset.theme === 'light';
        const color = light ? '#506176' : '#8b949e';
        if (chart.options.plugins && chart.options.plugins.legend && chart.options.plugins.legend.labels) chart.options.plugins.legend.labels.color = color;
        Object.values(chart.options.scales || {}).forEach(scale => {
          if (scale.ticks) scale.ticks.color = color;
          if (scale.title) scale.title.color = color;
          if (scale.grid) scale.grid.color = light ? '#d8e0e9' : '#2c3138';
        });
      }});
      apply();
    }
  });
})();

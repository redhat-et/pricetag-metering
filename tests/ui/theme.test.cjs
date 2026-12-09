'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const fs = require('node:fs');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, '../../internal/dashboard/theme.js'), 'utf8');
function setup(saved, systemLight = false, storageBlocked = false, legacyMedia = false) {
  const events = {}, elements = {}, storage = new Map();
  if (saved) storage.set('enmaas-theme', saved);
  function element() { return {style:{},children:[],appendChild(child){this.children.push(child);if(child.id)elements[child.id]=child;},prepend(child){this.children.unshift(child);},addEventListener(name,fn){this[name]=fn;}}; }
  const header = element(), body = element();
  const document = {documentElement:{dataset:{},style:{}},body,createElement:element,getElementById:id=>elements[id],querySelector:s=>s==='.ab-right'?header:null,addEventListener:(name,fn)=>events[name]=fn};
  const media = {matches:systemLight};
  if (legacyMedia) media.addListener=fn=>events.media=fn;
  else media.addEventListener=(name,fn)=>events.media=fn;
  const localStorage = {getItem:k=>{if(storageBlocked)throw Error('blocked');return storage.get(k);},setItem:(k,v)=>{if(storageBlocked)throw Error('blocked');storage.set(k,v);}};
  const chart = {options:{plugins:{legend:{labels:{}}},scales:{x:{ticks:{},title:{},grid:{}}}},update(){if(Chart.plugin)Chart.plugin.beforeUpdate(this);}};
  const Chart = {instances:{chart},register:plugin=>Chart.plugin=plugin};
  const window = {Chart,matchMedia:()=>media,addEventListener:(name,fn)=>events[name]=fn};
  vm.runInNewContext(source,{document,window,localStorage,Chart});
  const firstTheme = document.documentElement.dataset.theme;
  events.DOMContentLoaded();
  return {document,firstTheme,events,media,storage,header,chart,select:elements['theme-preference'],choose(value){this.select.value=value;this.select.change();},theme(){return document.documentElement.dataset.theme;}};
}
test('uses system appearance before paint and follows system changes',()=>{
 const app=setup(null,true);assert.equal(app.firstTheme,'light');assert.equal(app.select.value,'system');
 app.media.matches=false;app.events.media();assert.equal(app.theme(),'dark');
});
test('persists explicit appearance and ignores system changes',()=>{
 const app=setup('light');assert.equal(app.firstTheme,'light');assert.equal(app.header.children[0].className,'theme-picker');
 app.choose('dark');assert.equal(app.storage.get('enmaas-theme'),'dark');
 app.media.matches=true;app.events.media();assert.equal(app.theme(),'dark');
 assert.equal(setup(app.storage.get('enmaas-theme')).firstTheme,'dark');
 app.choose('system');assert.equal(app.theme(),'light');
});
test('syncs preferences across tabs and handles removed or invalid values',()=>{
 const app=setup('dark');app.events.storage({key:'enmaas-theme',newValue:'light'});
 assert.equal(app.theme(),'light');assert.equal(app.select.value,'light');
 app.events.storage({key:'enmaas-theme',newValue:null});assert.equal(app.theme(),'dark');assert.equal(app.select.value,'system');
 assert.equal(setup('invalid',true).firstTheme,'light');
});
test('works when local storage is blocked',()=>{
 const app=setup(null,true,true);assert.equal(app.theme(),'light');app.choose('dark');assert.equal(app.theme(),'dark');
});
test('recolors existing chart labels and grids when appearance changes',()=>{
 const app=setup('dark');app.choose('light');
 assert.equal(app.chart.options.plugins.legend.labels.color,'#506176');assert.equal(app.chart.options.scales.x.grid.color,'#d8e0e9');
 app.choose('dark');assert.equal(app.chart.options.scales.x.ticks.color,'#8b949e');
});

test('follows system appearance with legacy Safari media listeners',()=>{
 const app=setup(null,false,false,true);app.media.matches=true;app.events.media();assert.equal(app.theme(),'light');
});

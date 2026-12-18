'use strict';
// Run against the local mock-OIDC stack only:
// NODE_PATH=/path/to/playwright/node_modules node tests/ui/theme-browser.cjs
const {chromium}=require('playwright');
const assert=require('node:assert/strict');
const base=process.env.LOCAL_DASHBOARD_URL || 'http://localhost:8082';
if(!['localhost','127.0.0.1'].includes(new URL(base).hostname))throw Error('Use a local dashboard with mock OIDC');
// WCAG relative luminance; computed RGB values avoid assuming CSS variables resolved.
function contrast(foreground,background){
 const luminance=color=>{
  const rgb=color.match(/[\d.]+/g).slice(0,3).map(Number).map(v=>{v/=255;return v<=.04045?v/12.92:((v+.055)/1.055)**2.4;});
  return rgb[0]*.2126+rgb[1]*.7152+rgb[2]*.0722;
 };
 const a=luminance(foreground),b=luminance(background);
 return (Math.max(a,b)+.05)/(Math.min(a,b)+.05);
}
async function checkContrast(page,selector){
 const styles=await page.locator(selector).evaluateAll(elements=>elements.map(el=>{
  const style=getComputedStyle(el);let parent=el,background=style.backgroundColor;
  while(background==='rgba(0, 0, 0, 0)' && parent.parentElement){parent=parent.parentElement;background=getComputedStyle(parent).backgroundColor;}
  return {color:style.color,background};
 }));
 assert.ok(styles.length,selector+' exists');
 for(const style of styles)assert.ok(contrast(style.color,style.background)>=4.5,selector+' contrast '+JSON.stringify(style));
}
(async()=>{
 const browser=await chromium.launch({channel:process.env.BROWSER_CHANNEL || 'chrome',headless:true});
 try {
  const context=await browser.newContext({viewport:{width:1440,height:1000},colorScheme:'dark'});
  const page=await context.newPage(),errors=[];
  page.on('pageerror',error=>errors.push(error.message));
  await page.goto(base+'/login');
  assert.equal(await page.locator('html').getAttribute('data-theme'),'dark');
  await page.getByLabel('Appearance').selectOption('light');
  await page.reload();
  assert.equal(await page.getByLabel('Appearance').inputValue(),'light');
  assert.equal(await page.locator('html').getAttribute('data-theme'),'light');
  const second=await context.newPage();await second.goto(base+'/login');
  await page.getByLabel('Appearance').selectOption('dark');
  await second.waitForFunction(()=>document.documentElement.dataset.theme==='dark');
  await second.close();
  await page.getByLabel('Appearance').selectOption('system');
  await page.emulateMedia({colorScheme:'light'});
  await page.waitForFunction(()=>document.documentElement.dataset.theme==='light');
  await page.getByLabel('Appearance').selectOption('light');
  await page.locator('a[href="/oauth/login?persona=admin"]').click();
  await page.waitForURL('**/dashboard');
  for(const route of ['/account','/dashboard','/admin','/manager','/routing','/onboarding','/legal/terms']){
   await page.goto(base+route);await page.getByLabel('Appearance').waitFor();
   assert.equal(await page.locator('html').getAttribute('data-theme'),'light',route);
   assert.equal(await page.evaluate(()=>getComputedStyle(document.body).color),'rgb(24, 35, 51)',route);
   if(route==='/routing'){
    assert.ok(await page.locator('div#flow').isVisible(),'routing diagram remains visible');
    const flow=await page.locator('div#flow').boundingBox();
    assert.ok(flow && flow.width>0 && flow.height>0,'routing diagram has layout');
    assert.match(await page.locator('.gw').evaluate(el=>getComputedStyle(el).backgroundImage),/rgb\(255, 255, 255\)/,'gateway uses a light surface');
   }
   if(route==='/onboarding'){
    await page.locator('#continue').waitFor({state:'visible'});
    await checkContrast(page,'#continue');
    await checkContrast(page,'.badge, .version');
    assert.equal(await page.locator('canvas#flow').isVisible(),false,'decorative canvas stays hidden');
   }
   if(route==='/admin'){
    await checkContrast(page,'#ma-role-retire');
    const viewas=page.locator('.viewas').first();
    if(await viewas.count()){
     await viewas.hover();await checkContrast(page,'.viewas:hover');
    }
   }
   if(route==='/dashboard'){
    await page.waitForFunction(()=>window.Chart && Object.values(Chart.instances).some(c=>c.width>0));
    const colors=()=>page.evaluate(()=>Object.values(Chart.instances).filter(c=>c.width>0).map(c=>c.options.plugins.legend.labels.color));
    assert.ok((await colors()).every(c=>c==='#506176'),'rendered dashboard charts use light labels');
    await page.getByLabel('Appearance').selectOption('dark');
    assert.ok((await colors()).every(c=>c==='#8b949e'),'rendered dashboard charts update dark labels');
    await page.getByLabel('Appearance').selectOption('light');
   }
   await page.getByLabel('Appearance').selectOption('dark');
   assert.equal(await page.locator('html').getAttribute('data-theme'),'dark',route);
   await page.getByLabel('Appearance').selectOption('light');
   await page.setViewportSize({width:390,height:844});
   const box=await page.getByLabel('Appearance').boundingBox();
   assert.ok(box && box.x>=0 && box.x+box.width<=390,route+' appearance control fits mobile');
   await page.setViewportSize({width:1440,height:1000});
   console.log('PASS '+route+' light/dark and mobile appearance control');
  }
  // Real Chart.js instance created before the theme plugin is registered.
  // This catches late-registration behavior that a mocked beforeUpdate cannot prove.
  await page.route(base+'/theme-chart-test',route=>route.fulfill({contentType:'text/html',body:`<!doctype html>
   <html><head><meta charset="utf-8"><script src="https://cdn.jsdelivr.net/npm/chart.js@4.4.4/dist/chart.umd.min.js"></script>
   <script src="/assets/theme/theme.js"></script></head><body><div style="width:600px;height:300px"><canvas id="existing-chart"></canvas></div>
   <script>window.chartBeforeTheme = new Chart(document.getElementById('existing-chart'),{type:'bar',data:{labels:['Example'],datasets:[{label:'Usage',data:[1]}]},options:{animation:false}});
   window.pluginWasRegistered = !!Chart.registry.plugins.items.enmaasTheme;</script></body></html>`}));
  await page.goto(base+'/theme-chart-test');
  await page.getByLabel('Appearance').waitFor();
  assert.equal(await page.evaluate(()=>window.pluginWasRegistered),false,'chart predates theme plugin');
  for(const [theme,color] of [['light','#506176'],['dark','#8b949e'],['light','#506176']]){
   await page.getByLabel('Appearance').selectOption(theme);
   const chart=await page.evaluate(()=>({width:chartBeforeTheme.width,tick:chartBeforeTheme.scales.x.options.ticks.color,legend:chartBeforeTheme.legend.legendItems[0].fontColor}));
   assert.ok(chart.width>0,'real chart is rendered');assert.equal(chart.tick,color);assert.equal(chart.legend,color);
  }
  console.log('PASS existing Chart.js instance recolors rendered legend and ticks');
  assert.deepEqual(errors,[],'no browser JavaScript errors');
  console.log('PASS persistence, cross-tab sync, system appearance and local navigation');
 } finally {await browser.close();}
})().catch(error=>{console.error(error);process.exitCode=1;});

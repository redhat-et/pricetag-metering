'use strict';
// Run against the local mock-OIDC stack only:
// NODE_PATH=/path/to/playwright/node_modules node tests/ui/theme-browser.cjs
const {chromium}=require('playwright');
const assert=require('node:assert/strict');
const base=process.env.LOCAL_DASHBOARD_URL || 'http://localhost:8082';
if(!['localhost','127.0.0.1'].includes(new URL(base).hostname))throw Error('Use a local dashboard with mock OIDC');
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
   await page.getByLabel('Appearance').selectOption('dark');
   assert.equal(await page.locator('html').getAttribute('data-theme'),'dark',route);
   await page.getByLabel('Appearance').selectOption('light');
   await page.setViewportSize({width:390,height:844});
   const box=await page.getByLabel('Appearance').boundingBox();
   assert.ok(box && box.x>=0 && box.x+box.width<=390,route+' appearance control fits mobile');
   await page.setViewportSize({width:1440,height:1000});
   console.log('PASS '+route+' light/dark and mobile appearance control');
  }
  assert.deepEqual(errors,[],'no browser JavaScript errors');
  console.log('PASS persistence, cross-tab sync, system appearance and local navigation');
 } finally {await browser.close();}
})().catch(error=>{console.error(error);process.exitCode=1;});

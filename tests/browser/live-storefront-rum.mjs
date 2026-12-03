// Controlled stage acceptance against the installed asset and real tenant storage.
// Creates only temporary DOM elements and diagnostic browser errors in this session.
import assert from 'node:assert/strict';
import {readFile,writeFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE_PATH || '../../tools/browser/node_modules/playwright/index.mjs');
const config=JSON.parse(await readFile(process.env.STOREFRONT_ACCEPTANCE_CONFIG,'utf8'));
const output=process.env.TEST_OUTPUT || '/out';
assert(new URL(config.origin).protocol==='https:','Use the actual HTTPS storefront');
const browser=await chromium.launch({headless:true});
const report={status:'running',project:config.project,origin:config.origin,
 captured_at:new Date().toISOString(),settings_changed:false,metrics_mocked:false,
 diagnostic_browser_events:true,certificate_validation:'normal Chromium validation',pages:[],privacy:[]};
const expectedVitals=['CLS','FCP','INP','LCP','TTFB'];
const marker='observability-acceptance-'+Date.now();
async function records(view){
 const query=`_time:15m project:${JSON.stringify(config.project)} "deployment.environment.name":${JSON.stringify(config.environment)} "browser.view.id":${JSON.stringify(view)}`;
 const res=await fetch(config.logsUrl,{method:'POST',headers:{Authorization:'Bearer '+config.readToken,
  'Content-Type':'application/x-www-form-urlencoded'},body:new URLSearchParams({query,limit:'100'}),signal:AbortSignal.timeout(10000)});
 assert(res.ok,'Tenant query HTTP '+res.status);
 return (await res.text()).trim().split('\n').filter(Boolean).map(JSON.parse);
}
async function context(){
 return browser.newContext({viewport:{width:1280,height:900},
  httpCredentials:{...config.httpCredentials,origin:config.origin}});
}
try {
 for(const [kind,path] of Object.entries(config.paths)){
  const ctx=await context();
  try{
   const page=await ctx.newPage(),beacons=[],statuses=[],assets=new Map();
   ctx.on('request',r=>{
    if(new URL(r.url()).pathname==='/__observability/rum')beacons.push(r.postDataJSON());
   });
   ctx.on('response',r=>{
    if(new URL(r.url()).pathname==='/__observability/rum')statuses.push(r.status());
    if(new URL(r.url()).pathname.endsWith('/Perspective_Observability/js/rum.js'))
     assets.set(r.url(),r.body().then(b=>createHash('sha256').update(b).digest('hex')));
   });
   const response=await page.goto(config.origin+path+'?acceptance_token=PRIVATE_QUERY#private-fragment',
     {waitUntil:'domcontentloaded',timeout:60000});
   assert.equal(response.status(),200,kind+' HTTP response');
   await page.waitForFunction(()=>window.__perspectiveRumLoaded,{timeout:30000});
   const state=await page.evaluate(()=>({
    script:document.querySelector('script[data-observability-config]')?.src,
    config:JSON.parse(document.querySelector('script[data-observability-config]').dataset.observabilityConfig),
    version:window.__perspectiveRumVersion,started:!!window.__perspectiveRumStarted,path:location.pathname,
   }));
   assert.equal(state.version,2);assert.equal(state.path,path);
   assert.equal(state.config.sampleRate,1,'Controlled acceptance requires sampling 1 already configured; do not change it automatically');
   if(state.config.requireConsent){
    assert.equal(state.started,false);assert.equal(beacons.length,0,'Sent before consent');
    await page.evaluate(()=>{window.perspectiveObservabilityConsent=true;window.dispatchEvent(new Event('perspective:observability-consent'));});
   }
   await page.waitForFunction(()=>window.__perspectiveRumStarted,{timeout:10000});
   await page.waitForFunction(()=>performance.getEntriesByName('first-contentful-paint').length,{timeout:20000});
   // Exercise actual error observers and browser measurements; no direct beacons.
   await page.evaluate(marker=>{
    console.error(marker+' console email@example.invalid token=PRIVATE_ERROR');
    setTimeout(()=>{throw new TypeError(marker+' runtime');},0);
    Promise.reject(new RangeError(marker+' rejection'));
    const image=new Image();image.id='observability-acceptance-image';
    image.onerror=()=>image.dataset.failed='yes';
    image.src='/static/observability-acceptance-missing.png?token=PRIVATE_RESOURCE';
    document.body.append(image);
   },marker);
   await page.waitForTimeout(900);
   await page.evaluate(()=>{
    const banner=document.createElement('div');banner.style.cssText='height:120px;background:#acd';
    banner.textContent='Observability acceptance — browser-local layout change';
    const button=document.createElement('button');button.id='observability-acceptance-interaction';button.textContent='Test interaction';
    button.onclick=()=>{const until=performance.now()+100;while(performance.now()<until){}};
    banner.append(button);document.body.prepend(banner);
   });
   await page.waitForTimeout(500);await page.click('#observability-acceptance-interaction');
   await page.waitForTimeout(1800);
   const assetSha256=await assets.get(state.script);assert(assetSha256,'Actual installed asset response missing');
   await page.goto('about:blank');
   await page.waitForTimeout(1500);
   const views=[...new Set(beacons.map(b=>b.view))];assert.equal(views.length,1);
   assert(beacons.every(b=>b.path===path),'Wrong URL attribution');
   assert(!JSON.stringify(beacons).includes('PRIVATE_'),'Client redaction failed');
   const deadline=Date.now()+60000;let stored=[],vitals=[],errors=[];
   while(Date.now()<deadline){
    stored=await records(views[0]);
    vitals=[...new Set(stored.filter(r=>r['event.name']==='browser.web_vital').map(r=>r['browser.metric.name']))].sort();
    errors=[...new Set(stored.filter(r=>r['event.name']==='browser.error' &&
     (r['browser.error.message']?.includes(marker) || r['browser.error.source']?.includes('observability-acceptance-missing')))
     .map(r=>r['browser.error.kind']))].sort();
    if(expectedVitals.every(v=>vitals.includes(v)) && ['runtime','unhandledrejection','console','resource'].every(k=>errors.includes(k)))break;
    await page.waitForTimeout(1000);
   }
   const result={kind,path,view:views[0],config:state.config,asset:state.script,assetSha256,
    browserBeacons:beacons.length,statuses,storedRecords:stored.length,vitals,diagnosticErrors:errors,
    storedPaths:[...new Set(stored.map(r=>r['url.path']))],
    pageViews:stored.filter(r=>r['event.name']==='browser.page_view').length};
   report.pages.push(result);console.log(JSON.stringify(result));
   assert.deepEqual(vitals,expectedVitals,kind+' incomplete Web Vitals');
   assert.deepEqual(errors,['console','resource','runtime','unhandledrejection'],kind+' diagnostic errors missing');
   assert.equal(result.pageViews,1);assert.deepEqual(result.storedPaths,[path]);
   assert(statuses.length && statuses.every(s=>s===202));
   assert(!JSON.stringify(stored).includes('PRIVATE_'),'Storage contains test secrets');
  }finally{await ctx.close();}
 }
 for(const signal of ['dnt','gpc']){
  const ctx=await context();
  try{
   await ctx.addInitScript(signal=>Object.defineProperty(Navigator.prototype,
     signal==='dnt'?'doNotTrack':'globalPrivacyControl',{get:()=>signal==='dnt'?'1':true,configurable:true}),signal);
   let sent=0;ctx.on('request',r=>{if(new URL(r.url()).pathname==='/__observability/rum')sent++;});
   const page=await ctx.newPage();const res=await page.goto(config.origin,{waitUntil:'domcontentloaded',timeout:60000});
   assert.equal(res.status(),200);await page.waitForFunction(()=>window.__perspectiveRumLoaded,{timeout:30000});
   await page.evaluate(()=>{window.perspectiveObservabilityConsent=true;window.dispatchEvent(new Event('perspective:observability-consent'));});
   await page.waitForTimeout(5500);const started=await page.evaluate(()=>!!window.__perspectiveRumStarted);
   await page.goto('about:blank');await page.waitForTimeout(1000);
   report.privacy.push({signal,emulatedNavigatorSetting:true,started,beacons:sent});
   assert.equal(started,false);assert.equal(sent,0,signal+' permitted a beacon');
  }finally{await ctx.close();}
 }
 report.status='passed';
}catch(error){report.status='failed';report.error=String(error);throw error;}
finally{
 await writeFile(output+'/live-rum-report.json',JSON.stringify(report,null,2)+'\n');
 await browser.close();
}

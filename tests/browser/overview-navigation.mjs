// Read-only acceptance: real dropdown changes, scoped requests and cross-page navigation.
import assert from 'node:assert/strict';
import {readFile,writeFile} from 'node:fs/promises';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE_PATH || '../../tools/browser/node_modules/playwright/index.mjs');
const origin=process.env.GRAFANA_URL;
const [manifestFile,output]=process.argv.slice(2);
const manifest=JSON.parse(await readFile(manifestFile,'utf8'));
const auth=JSON.parse(await readFile(process.env.GRAFANA_AUTH_FILE,'utf8'));
const report={status:'running',selections:[],frontend:[]};
const browser=await chromium.launch({headless:true});
let page;
try {
 const context=await browser.newContext({viewport:{width:1920,height:1100}});
 assert.equal((await context.request.post(origin+'/login',{data:auth})).status(),200);
 page=await context.newPage();const failures=[],responses=[],pending=new Set();
 page.on('pageerror',e=>failures.push(e.message));
 page.on('response',response=>{
  if(new URL(response.url()).pathname!='/api/ds/query')return;
  const task=(async()=>{
   if(response.status()===499)return; // Grafana cancels obsolete queries on variable changes.
   assert.equal(response.status(),200,'Datasource HTTP failure');
   const input=response.request().postDataJSON();const body=await response.json();
   for(const query of input.queries || []) {
    const result=body.results?.[query.refId];
    assert(result && !result.error,JSON.stringify({ref:query.refId,error:result?.error}));
    responses.push({query,frames:result.frames || []});
   }
  })().catch(error=>failures.push(String(error)));
  pending.add(task);task.finally(()=>pending.delete(task));
 });
 async function settle(check,message){
  const until=Date.now()+30000;
  while(Date.now()<until){await Promise.all([...pending]);if(await check())return;await page.waitForTimeout(200);}
  throw Error(message);
 }
 function variable(label){return page.getByTestId('data-testid template variable').filter({has:page.getByTestId('data-testid Dashboard template variables submenu Label '+label)});}
 async function select(label,text){
  const control=variable(label);await control.getByRole('combobox').click();
  await page.getByRole('option',{name:text,exact:true}).click();
 }
 await page.goto(origin+'/d/'+manifest.dashboard_uid+'?from=now-1h&to=now',{waitUntil:'domcontentloaded'});
 for(const project of manifest.projects){
  await select('Project',project.datasource_name);
  await select('Env',project.environment);
  await select('ServerName',project.node);
  const hostRow=page.getByTestId('data-testid dashboard-row-toggle-for-Basic CPU / Memory / Network / Disk');
  if(await hostRow.getAttribute('aria-expanded')==='false')await hostRow.click();
  const memory=page.getByRole('region',{name:'Host available memory',exact:true});
  await memory.scrollIntoViewIfNeeded();
  await settle(()=>responses.some(({query,frames})=>query.datasource?.uid===project.datasource_uid &&
    query.expr?.includes('node_memory_MemAvailable_bytes') && query.expr.includes('project="'+project.slug+'"') &&
    query.expr.includes('"agent_node","'+project.node+'"') && frames.some(frame=>frame.schema.fields.some(field=>
      field.labels?.project===project.slug && field.labels?.agent_node===project.node))),
    'Memory query did not resolve to the selected project/server');
  const sample=[...responses].reverse().find(({query})=>query.datasource?.uid===project.datasource_uid &&
    query.expr?.includes('node_memory_MemAvailable_bytes') && query.expr.includes('"agent_node","'+project.node+'"'));
  const labels=sample.frames.flatMap(f=>f.schema.fields.filter(x=>x.type==='number').map(x=>x.labels || {}));
  assert(labels.length>0);
  assert(labels.every(l=>l.project===project.slug && l.environment===project.environment && l.agent_node===project.node));
  for(const title of ['CPU Busy','Sys Load','RAM Used','SWAP Used','Root FS Used','CPU Cores','RAM','SWAP','RootFS','Uptime']){
   const panel=page.getByRole('region',{name:title,exact:true});await panel.scrollIntoViewIfNeeded();
   await settle(async()=>!(await panel.innerText()).includes('No data'),title+' has no data');
  }
  for(const panel of await page.getByRole('region').all()){
   if(await panel.isVisible()){await panel.scrollIntoViewIfNeeded();await page.waitForTimeout(80);}
  }
  await Promise.all([...pending]);
  await page.evaluate(()=>window.scrollTo(0,0));
  await page.getByRole('region',{name:'CPU Busy',exact:true}).scrollIntoViewIfNeeded();
  await page.screenshot({path:output+'/'+project.slug+'-overview.png'});
  const jaeger=await page.getByRole('link',{name:'Traces',exact:true}).getAttribute('href');
  assert(jaeger.includes('/jaeger/'+project.traces_uid+'/open?'),jaeger);
  report.selections.push({project:project.slug,environment:project.environment,node:project.node,labels,jaeger});
 }
 const selected=manifest.projects.at(-1);
 await page.getByRole('link',{name:'Frontend',exact:true}).click();
 await page.getByRole('region',{name:'Browser LCP p75 / sampled measurements',exact:true}).waitFor({timeout:30000});
 await settle(()=>responses.some(({query})=>query.datasource?.uid===selected.logs_uid &&
   query.expr?.includes('project:"'+selected.slug+'"') && query.expr.includes('browser.web_vital')),
   'Frontend lost the selected project');
 report.frontend=responses.filter(({query})=>query.datasource?.uid===selected.logs_uid && query.expr?.includes('browser.web_vital'))
   .map(({query})=>({datasource:query.datasource.uid,expression:query.expr}));
 await Promise.all([...pending]);assert.deepEqual(failures,[],'Browser/datasource errors');
 report.status='passed';console.log('PASS Overview dropdowns, project/environment/server queries, gauges and Frontend/Jaeger navigation');
}catch(error){
 report.status='failed';report.error=String(error);
 if(page)await writeFile(output+'/navigation-error.txt',String(error)+'\n'+await page.locator('body').innerText());
 throw error;
}finally{
 await writeFile(output+'/navigation-report.json',JSON.stringify(report,null,2)+'\n');await browser.close();
}

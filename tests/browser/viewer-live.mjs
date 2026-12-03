// Read-only acceptance of all installed project folders; no telemetry is written.
import assert from 'node:assert/strict';
import {readFile,writeFile} from 'node:fs/promises';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE_PATH);
const origin=process.env.GRAFANA_URL || 'http://127.0.0.1:3000';
const auth=JSON.parse(await readFile(process.env.GRAFANA_AUTH_FILE,'utf8'));
const [manifest,output]=process.argv.slice(2);
const projects=JSON.parse(await readFile(manifest,'utf8'));
const report={status:'running',projects:[]};
const browser=await chromium.launch({headless:true});
let page;
try {
  const context=await browser.newContext({viewport:{width:1600,height:1000}});
  assert.equal((await context.request.post(origin+'/login',{data:auth})).status(),200);
  const failures=[];
  context.on('page',p=>p.on('pageerror',error=>failures.push(error.message)));
  page=await context.newPage();
  for(const {project,uid} of projects) {
    const config=await (await context.request.get(`${origin}/api/dashboards/uid/${uid}`)).json();
    assert.equal(config.dashboard.links.filter(l=>l.title==='Logs').length,1);
    assert.equal(config.dashboard.links.filter(l=>l.title==='Traces').length,1);
    assert(!JSON.stringify(config.dashboard).includes('jaegertracing-jaeger-panel'));
    assert(!config.dashboard.panels.some(p=>p.type==='logs'));
    const from=Date.now()-7*86400000,to=Date.now();
    await page.goto(`${origin}/d/${uid}?from=${from}&to=${to}`);
    const logsLink=page.getByRole('link',{name:'Logs',exact:true});
    await logsLink.waitFor({timeout:30000});
    const [logs]=await Promise.all([context.waitForEvent('page'),logsLink.click()]);
    await logs.waitForURL('**/select/vmui/**');
    const state=new URLSearchParams(new URL(logs.url()).hash.slice(2));
    assert(state.get('query').includes(`project:"${project}"`));
    assert.equal(state.get('g0.end_input'),new Date(to).toISOString());
    await logs.getByRole('button',{name:'Execute',exact:true}).waitFor({timeout:30000});
    const path=new URL(logs.url()).pathname.replace('select/vmui/','select/logsql/query');
    const response=await context.request.post(origin+path,{form:{query:state.get('query'),limit:'10',start:String(from/1000),end:String(to/1000)}});
    assert.equal(response.status(),200,await response.text());
    const lines=(await response.text()).trim();
    const rows=lines?lines.split('\n').map(JSON.parse):[];
    assert(rows.every(row=>row.project===project));
    await logs.screenshot({path:`${output}/${project}-logs.png`});
    await logs.reload();
    await logs.getByRole('button',{name:'Execute',exact:true}).waitFor({timeout:30000});
    await logs.close();
    const [traces]=await Promise.all([context.waitForEvent('page'),page.getByRole('link',{name:'Traces',exact:true}).click()]);
    await traces.waitForURL('**/search?**');
    const search=new URL(traces.url());
    assert.equal(search.searchParams.get('service'),project+'-magento');
    assert.equal(search.searchParams.get('start'),String(from*1000));
    await traces.getByRole('button',{name:'Find Traces',exact:true}).waitFor({timeout:30000});
    const api=search.pathname.replace(/search$/,'api/v3/trace-summaries');
    const query=new URLSearchParams({'query.serviceName':project+'-magento','query.searchDepth':'1',
      'query.startTimeMin':new Date(from).toISOString(),'query.startTimeMax':new Date(to).toISOString()});
    // Exercise the actual UI adapter, including bounded memory-error retries.
    const result=await traces.evaluate(async url=>{
      const response=await fetch(url);return {status:response.status,body:await response.json()};
    },origin+api+'?'+query);
    assert.equal(result.status,200,JSON.stringify(result.body));
    const found=result.body.summaries || [];
    if(found.length) {
      await traces.goto(origin+search.pathname.replace(/search$/,'trace/'+found[0].traceId));
      await traces.getByRole('button',{name:/Trace Timeline/}).waitFor({timeout:60000});
    }
    await traces.screenshot({path:`${output}/${project}-traces.png`});
    await traces.close();
    report.projects.push({project,logs:rows.length,traces:found.length,standalone:true});
  }
  const dashboards=await (await context.request.get(origin+'/api/search?type=dash-db')).json();
  assert(!dashboards.some(d=>d.uid.endsWith('-jaeger')),'Embedded Jaeger dashboard still provisioned');
  assert.deepEqual(failures,[]);
  report.status='passed';
  console.log('PASS live project folders: standalone Logs/Jaeger, scoped data, exact time, reload, retired embeds');
} catch(error) {
  report.status='failed';report.error=String(error);
  if(page) await page.screenshot({path:output+'/error.png'});
  throw error;
} finally {
  await writeFile(output+'/report.json',JSON.stringify(report,null,2)+'\n');
  await browser.close();
}

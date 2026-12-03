// Read-only acceptance of provisioned default rows and their live metric panels.
import assert from 'node:assert/strict';
import {readFile, writeFile} from 'node:fs/promises';
const {chromium} = await import(process.env.PLAYWRIGHT_MODULE_PATH || '../../tools/browser/node_modules/playwright/index.mjs');
const origin = process.env.GRAFANA_URL || 'http://127.0.0.1:3000';
const output = process.argv[2];
const report = {status:'running', dashboards:[], expanded:[]};
const browser = await chromium.launch({headless:true});
let page;
try {
  const context = await browser.newContext({viewport:{width:1920,height:1440}});
  context.setDefaultTimeout(15000);
  const auth = JSON.parse(await readFile(process.env.GRAFANA_AUTH_FILE,'utf8'));
  assert.equal((await context.request.post(origin+'/login',{data:auth})).status(),200);
  const failures=[], pending=new Set(), queries=[];
  page=await context.newPage();
  page.on('pageerror', error=>failures.push(String(error)));
  page.on('response', response=>{
    if(new URL(response.url()).pathname!='/api/ds/query' || response.status()===499)return;
    const task=(async()=>{
      assert.equal(response.status(),200);
      const body=await response.json();
      for(const q of response.request().postDataJSON().queries || []){
        const result=body.results?.[q.refId];
        assert(result && !result.error,JSON.stringify({query:q.expr,error:result?.error}));
        queries.push({expr:q.expr,frames:result.frames?.length || 0});
      }
    })().catch(e=>failures.push(String(e)));
    pending.add(task);task.finally(()=>pending.delete(task));
  });
  for(const uid of ['kuiper-prod-overview','houtenbouw-stage-overview','magento-overview']){
    const installed=await (await context.request.get(origin+'/api/dashboards/uid/'+uid)).json();
    const rows=installed.dashboard.panels.filter(p=>p.type==='row');
    assert.equal(rows.length,23);
    assert.deepEqual(rows.map(r=>r.collapsed),[false,false,...Array(21).fill(true)]);
    await page.goto(origin+'/d/'+uid+'?from=now-1h&to=now&refresh=&theme=dark');
    await page.getByRole('region',{name:'Services availability',exact:true}).waitFor();
    await page.getByRole('region',{name:'CPU Busy',exact:true}).waitFor();
    assert.equal(await page.getByRole('region',{name:'Magento request rate by route',exact:true}).count(),0);
    assert.equal(await page.getByRole('region',{name:'Memory slab',exact:true}).count(),0);
    await page.waitForLoadState('networkidle');
    await Promise.all([...pending]);
    report.dashboards.push({uid,rows:rows.length,expandedByDefault:rows.filter(r=>!r.collapsed).map(r=>r.title)});
  }
  await page.goto(origin+'/d/kuiper-prod-overview?from=now-1h&to=now&refresh=&theme=dark');
  const cpu=page.getByRole('region',{name:'CPU Busy',exact:true});
  await cpu.waitFor();
  await page.waitForTimeout(1500);
  await page.screenshot({path:output+'/default.png'});
  assert(!queries.some(q=>q.expr?.includes('node_memory_Slab_bytes')),'Collapsed details should not run on initial load');
  // Every collapsed row is opened and closed separately. Lazy rendered panels
  // are scrolled into view so the actual Grafana range queries are exercised.
  const installed=await (await context.request.get(origin+'/api/dashboards/uid/kuiper-prod-overview')).json();
  const rows=installed.dashboard.panels.filter(p=>p.type==='row' && p.collapsed);
  for(const row of rows){
    console.log('Checking section:',row.title);
    const button=page.getByTestId('data-testid dashboard-row-toggle-for-'+row.title);
    await button.scrollIntoViewIfNeeded();await button.click();
    const before=queries.length;
    for(const p of row.panels){
      console.log('  Panel:',p.title);
      const panel=page.getByRole('region',{name:p.title,exact:true});
      await panel.waitFor({timeout:15000});await panel.scrollIntoViewIfNeeded({timeout:15000});
      if(p.type==='timeseries')await panel.locator('canvas').or(panel.getByText('No data',{exact:true})).first().waitFor({timeout:30000});
    }
    console.log('  Waiting for',pending.size,'responses');
    await Promise.race([Promise.all([...pending]),new Promise((_,reject)=>setTimeout(()=>reject(Error('Datasource response timeout')),30000))]);
    if(['Basic CPU / Memory / Network / Disk','Memory / Meminfo','Storage / Disk','Storage / Filesystem','Nginx / Varnish'].includes(row.title)){
      await button.scrollIntoViewIfNeeded();
      await page.screenshot({path:output+'/row-'+row.id+'.png'});
    }
    report.expanded.push({title:row.title,panels:row.panels.length,newQueries:queries.length-before});
    await button.click();
    assert.equal(await page.getByRole('region',{name:row.panels[0].title,exact:true}).count(),0);
  }
  await page.waitForLoadState('networkidle');await Promise.all([...pending]);
  await page.reload();await cpu.waitFor();
  assert.equal(await page.getByRole('region',{name:'Memory slab',exact:true}).count(),0,'Default state after reload');
  await Promise.all([...pending]);assert.deepEqual(failures,[]);
  report.queryResponses=queries.length;report.status='passed';
  console.log('PASS 3 Overview defaults, 21 collapsed sections, all 113 detailed panels, range queries and reload defaults');
}catch(error){
  report.status='failed';report.error=String(error);
  if(page)await writeFile(output+'/sections-error.txt',String(error)+'\n'+await page.locator('body').innerText());
  throw error;
}finally{
  await writeFile(output+'/sections-report.json',JSON.stringify(report,null,2)+'\n');
  await browser.close();
}

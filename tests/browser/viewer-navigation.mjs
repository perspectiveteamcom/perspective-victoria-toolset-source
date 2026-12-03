import assert from 'node:assert/strict';
import {writeFile} from 'node:fs/promises';
const {chromium} = await import(process.env.PLAYWRIGHT_MODULE_PATH);
const origin = process.env.GRAFANA_URL;
const browser = await chromium.launch({headless:true});
const logState = url => new URLSearchParams(new URL(url).hash.slice(2));
const report = {status:'running', projects:[]};
let page;
try {
  const context = await browser.newContext({viewport:{width:1600,height:1000}});
  for (const path of ['/logs/north-stage-logs/open','/logs/north-stage-logs/select/vmui/',
                      '/logs/north-stage-logs/select/logsql/query?query=*', '/logs/north-stage-logs/select/tenant_ids',
                      '/jaeger/north-stage-traces/search']) {
    assert.equal((await context.request.get(origin+path)).status(),401,path);
  }
  assert.equal((await context.request.post(origin+'/login',{data:{user:'admin',password:'fixture-password'}})).status(),200);
  assert.deepEqual(await (await context.request.get(origin+'/logs/north-stage-logs/select/tenant_ids')).json(),[]);
  assert.equal((await context.request.post(origin+'/logs/north-stage-logs/insert/jsonline',{data:{_msg:'forbidden'}})).status(),404);
  assert.equal((await context.request.delete(origin+'/logs/north-stage-logs/select/logsql/query')).status(),403);
  page = await context.newPage();
  page.setDefaultTimeout(30000);
  page.setDefaultNavigationTimeout(30000);
  const failures=[];
  function observe(viewer) {
    viewer.on('pageerror',error=>failures.push(error.message));
    viewer.on('response',response=>{
      if(response.status()>=400 && /\/(logs|jaeger)\//.test(new URL(response.url()).pathname))
        failures.push(`${response.status()} ${new URL(response.url()).pathname}`);
    });
  }
  observe(page);
  async function openViewer(link) {
    const [viewer] = await Promise.all([context.waitForEvent('page'), link.click()]);
    await page.close();
    page=viewer;
    page.setDefaultTimeout(30000);
    page.setDefaultNavigationTimeout(30000);
    observe(page);
  }
  for (const slug of ['north-stage','south-production']) {
    const from=Date.now()-3600000, to=Date.now()+5000;
    await page.goto(`${origin}/d/${slug}-overview?from=${from}&to=${to}`);
    await page.getByRole('link',{name:'Logs',exact:true}).waitFor();
    assert.equal(await page.locator('iframe').count(),0);
    assert.equal(await page.getByRole('link',{name:/Explore logs|Explore traces|Jaeger UI/}).count(),0);
    await openViewer(page.getByRole('link',{name:'Logs',exact:true}));
    await page.waitForURL('**/select/vmui/**');
    const state=logState(page.url()), query=state.get('query');
    assert(query.includes(`project:"${slug}"`) && query.includes('staging') && query.includes('node-one'),query);
    assert.equal(state.get('g0.end_input'),new Date(to).toISOString());
    await page.getByText(slug+' application error',{exact:false}).first().waitFor({timeout:30000});
    assert(!(await page.locator('body').innerText()).includes('excluded fixture record'),'Native viewer ignored environment, node or time filters');
    assert(!(await page.locator('body').innerText()).includes((slug==='north-stage'?'south-production':'north-stage')+' application error'));
    await page.screenshot({path:`/out/${slug}-logs.png`});
    const all=await context.request.post(`${origin}/logs/${slug}-logs/select/logsql/query`,{form:{query:'*'}});
    assert.equal(all.status(),200);
    const records=(await all.text()).trim().split('\n').map(JSON.parse);
    assert(records.length>=2 && records.every(row=>row.project===slug),'Tenant isolation failed');
    // Even caller-supplied tenancy headers cannot replace secure datasource credentials.
    const spoof=await context.request.get(`${origin}/logs/${slug}-logs/select/logsql/query?query=*`,{headers:{AccountID:'999',ProjectID:'999'}});
    assert.deepEqual((await spoof.text()).trim().split('\n').sort(),(await all.text()).trim().split('\n').sort());
    await page.reload();
    await page.getByText(slug+' application error',{exact:false}).first().waitFor({timeout:30000});
    await page.goto(`${origin}/d/${slug}-overview?from=${from}&to=${to}`);
    await openViewer(page.getByRole('link',{name:'Traces',exact:true}));
    await page.waitForURL('**/search?**');
    const traceURL=new URL(page.url());
    assert.equal(traceURL.searchParams.get('service'),slug+'-magento');
    assert.equal(traceURL.searchParams.get('start'),String(from*1000));
    assert.equal(JSON.parse(traceURL.searchParams.get('tags'))['resource_attr:deployment.environment.name'],'staging');
    const result=page.locator('a[href*="/trace/"]:not([href*="..."])').first();
    await result.waitFor({timeout:30000});
    await result.click();
    await page.getByRole('button',{name:/Trace Timeline/}).waitFor({timeout:30000});
    await page.screenshot({path:`/out/${slug}-trace.png`});
    await page.goto(`${origin}/d/${slug}-frontend?from=${from}&to=${to}`);
    const issue=page.getByRole('link',{name:'Fixture failure',exact:true});
    await issue.waitFor({timeout:30000});
    const href=await issue.getAttribute('href');
    assert(href.includes('&issue=issue-'),href);
    await openViewer(issue);
    await page.waitForURL('**/select/vmui/**');
    assert(logState(page.url()).get('query').includes('filter issue_id:='));
    await page.getByText('Browser runtime: fixture failure',{exact:false}).first().waitFor({timeout:30000});
    report.projects.push(slug);
  }
  assert.deepEqual(failures,[]);
  report.status='passed';
  console.log('PASS standalone Logs and Jaeger: generated links, exact time/scope, issue drilldown, deep-link reload, two tenants, auth and write rejection');
} catch (error) {
  report.status='failed';report.error=String(error);
  if(page) {
    await writeFile('/out/error.txt',await page.locator('body').innerText());
    await page.screenshot({path:'/out/error.png'});
    report.url=page.url();
  }
  throw error;
} finally {
  await writeFile('/out/report.json',JSON.stringify(report,null,2)+'\n');
  await browser.close();
}

// Read-only acceptance against installed dashboards and already collected data.
import assert from 'node:assert/strict';
import {readFile, writeFile} from 'node:fs/promises';
const {chromium} = await import(process.env.PLAYWRIGHT_MODULE_PATH || '../../tools/browser/node_modules/playwright/index.mjs');
const origin=process.env.GRAFANA_URL || 'http://127.0.0.1:3000';
const prefix=process.env.DASHBOARD_PREFIX || 'houtenbouw-stage';
const output=process.env.TEST_OUTPUT || '/out';
const auth=JSON.parse(await readFile(process.env.GRAFANA_AUTH_FILE,'utf8'));
const browser=await chromium.launch({headless:true});
const report={status:'running'};
let page;
try {
 const context=await browser.newContext({viewport:{width:1920,height:1080}});
 assert.equal((await context.request.post(origin+'/login',{data:auth})).status(),200);
 page=await context.newPage();
 const failures=[],responses=[],pending=new Set();
 page.on('pageerror', e=>failures.push(e.message));
 page.on('response', response=>{
  if(new URL(response.url()).pathname!='/api/ds/query' || response.status()===499)return;
  const task=(async()=>{
   assert.equal(response.status(),200);
   const input=response.request().postDataJSON(),body=await response.json();
   for(const q of input.queries || []){
    const result=body.results?.[q.refId];assert(result && !result.error,JSON.stringify(result?.error));
    responses.push({expr:q.expr,uid:q.datasource?.uid,frames:result.frames});
   }
  })().catch(e=>{
   // Navigation can cancel an already-issued response; not a datasource failure.
   if(!String(e).includes('No data found for resource with given identifier'))failures.push(String(e));
  });
  pending.add(task);task.finally(()=>pending.delete(task));
 });
 await page.goto(origin+'/d/'+prefix+'-frontend?from=now-7d&to=now&var-environment=staging');
 const issues=page.getByRole('region',{name:'Browser issues',exact:true});
 await issues.waitFor({timeout:30000});await issues.scrollIntoViewIfNeeded();
 await issues.getByRole('columnheader',{name:'Error',exact:true}).waitFor({timeout:30000});
 const link=issues.getByRole('link').filter({hasText:/Failed to load|Cookiebanner|Error loading/}).first();
 await link.waitFor({timeout:30000});
 const href=await link.getAttribute('href');
 assert(href.includes('&issue=issue-') && href.includes('/logs/') && !href.includes('undefined'),href);
 report.issueLink=href;
 await issues.screenshot({path:output+'/browser-issues.png'});
 const [viewer]=await Promise.all([context.waitForEvent('page'),link.click()]);
 await viewer.waitForURL('**/select/vmui/**');
 const query=new URLSearchParams(new URL(viewer.url()).hash.slice(2)).get('query');
 assert(query.includes('filter issue_id:=') && query.includes('replace_regexp'),query);
 await viewer.getByText(/Browser (resource|console|runtime):/).first().waitFor({timeout:30000});
 await viewer.screenshot({path:output+'/issue-occurrences.png'});
 report.issueQuery=query;
 await viewer.close();
 await page.goto(origin+'/d/'+prefix+'-overview?from=now-7d&to=now');
 const [logs]=await Promise.all([context.waitForEvent('page'),page.getByRole('link',{name:'Logs',exact:true}).click()]);
 await logs.waitForURL('**/select/vmui/**');
 await logs.getByRole('button',{name:/Execute/}).waitFor({timeout:30000});
 await logs.screenshot({path:output+'/logs.png'});
 report.logsUrl=logs.url();
 await logs.close();
 await Promise.all([...pending]);assert.deepEqual(failures,[]);
 report.status='passed';console.log('PASS browser issue grouping, external occurrence drilldown and scoped native Logs navigation');
} catch(e) {
 report.status='failed';report.error=String(e);
 if(page){await writeFile(output+'/log-views-error.txt',await page.locator('body').innerText());await page.screenshot({path:output+'/error.png'});}
 throw e;
} finally {
 await writeFile(output+'/browser-report.json',JSON.stringify(report,null,2)+'\n');
 await browser.close();
}

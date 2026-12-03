import vm from 'node:vm';
import fs from 'node:fs';
import assert from 'node:assert/strict';
const code=fs.readFileSync(new URL('../../tools/central/jaeger/compat.js',import.meta.url),'utf8');
const id='0123456789abcdef0123456789abcdef';
const trace={traceID:id,processes:{p:{serviceName:'shop'}},spans:[
 {spanID:'1111111111111111',traceID:id,operationName:'GET product',processID:'p',startTime:1000,duration:100,tags:[],references:[]},
 {spanID:'2222222222222222',traceID:id,operationName:'PDO execute',processID:'p',startTime:1010,duration:20,tags:[{key:'error',type:'bool',value:true}],references:[{refType:'CHILD_OF',spanID:'1111111111111111',traceID:id}]}
]};
let requests=[], backendTrace=trace, searchReply;
const sandbox={Request,Response,URL,URLSearchParams,MutationObserver:class{observe(){}},requestAnimationFrame:()=>{},
 document:{baseURI:'https://grafana.invalid/jaeger/shop-traces/',addEventListener(){}},
 window:{fetch:async r=>{
  requests.push(r);const u=new URL(r.url);
  if (searchReply && u.pathname.endsWith('/traces')) return searchReply(u);
  if(u.pathname.endsWith('/services')) return Response.json({data:['shop']});
  if(u.pathname.endsWith('/operations')) return Response.json({data:['GET product','PDO execute']});
  return Response.json({data:[backendTrace],errors:null});
 }}};
vm.runInNewContext(code,sandbox);
const get=p=>sandbox.window.fetch('https://grafana.invalid/jaeger/shop-traces/api/'+p);
assert.deepEqual(await(await get('v3/services')).json(),{services:['shop']});
assert.deepEqual(await(await get('v3/operations?service=shop')).json(),{operations:[{name:'GET product',spanKind:''},{name:'PDO execute',spanKind:''}]});
const r=await(await get('v3/trace-summaries?query.serviceName=shop&query.operationName=GET%20product&query.startTimeMin=2026-10-30T00:00:00Z&query.searchDepth=20&query.attributes=%7B%22db.system%22%3A%22mysql%22%7D')).json();
assert.equal(r.summaries[0].spanCount,2);assert.equal(r.summaries[0].errorSpanCount,1);assert.equal(r.summaries[0].orphanSpanCount,0);
assert.equal(r.summaries[0].minStartTimeUnixNano,'1000000');assert.equal(r.summaries[0].maxEndTimeUnixNano,'1100000');
const query=new URL(requests.at(-1).url).searchParams;assert.equal(query.get('operation'),'GET product');assert.equal(query.get('limit'),'20');assert.equal(query.get('tags'),'{"db.system":"mysql"}');
// A distributed request may have an external parent that was not exported by
// the caller. Storage order is not tree order: a SQL child can be first.
backendTrace=structuredClone(trace);
backendTrace.spans[0].references=[{refType:'CHILD_OF',traceID:id,spanID:'9999999999999999'}];
backendTrace.spans.reverse();
const boundary=(await(await get('v3/trace-summaries?query.serviceName=shop')).json()).summaries[0];
assert.equal(boundary.rootOperationName,'GET product','External-parent request was mislabelled as its first stored child');
assert.equal(boundary.orphanSpanCount,1,'External missing parent should still be reported');
backendTrace=trace;
assert.deepEqual((await(await get('traces/'+id)).json()).data[0],trace,'Legacy details must be unchanged');
assert.equal((await(await get('traces?traceID='+id+'&traceID='+id)).json()).data.length,1);
assert.equal((await get('traces?traceID=invalid')).status,400);
// Only memory-limit failures trigger bounded, newest-first time subdivision.
// Search-window spans can be incomplete; summaries must use full ID details.
requests=[];
searchReply=url=>{
 const q=url.searchParams;
 assert.equal(q.get('service'),'shop');
 assert.equal(q.get('tags'),'{"resource_attr:service.instance.id":"node-one"}');
 if(Number(q.get('end'))-Number(q.get('start'))>2000000)
  return new Response('cannot calculate sort, since it requires more than 102MB of memory',{status:400});
 return Response.json({data:[{...trace,spans:trace.spans.slice(1)}]});
};
const retryParams=new URLSearchParams({'query.serviceName':'shop','query.searchDepth':'1',
 'query.startTimeMin':'2026-11-05T00:00:00Z','query.startTimeMax':'2026-11-05T00:00:04Z',
 'query.attributes':JSON.stringify({'resource_attr:service.instance.id':'node-one'})});
const recovered=await(await get('v3/trace-summaries?'+retryParams)).json();
assert.equal(recovered.summaries[0].spanCount,2);
assert.equal(recovered.summaries[0].rootOperationName,'GET product');
assert(requests.some(r=>new URL(r.url).pathname.endsWith('/traces/'+id)));
assert.equal(requests.filter(r=>new URL(r.url).pathname.endsWith('/traces')).length,2,'Older windows must be skipped once the requested limit is satisfied');
requests=[];retryParams.set('query.searchDepth','2');
const deduplicated=await(await get('v3/trace-summaries?'+retryParams)).json();
assert.equal(deduplicated.summaries.length,1,'A boundary trace must not appear twice');
assert.equal(deduplicated.summaries[0].spanCount,2);
assert.equal(requests.filter(r=>new URL(r.url).pathname.endsWith('/traces')).length,3);
requests=[];searchReply=()=>new Response('bad query',{status:400});
assert.equal((await get('v3/trace-summaries?'+retryParams)).status,400);
assert.equal(requests.length,1,'Ordinary errors must not be retried');
requests=[];retryParams.set('query.startTimeMax','2026-11-06T00:00:00Z');
searchReply=url=>Number(url.searchParams.get('end'))-Number(url.searchParams.get('start'))>2000000
 ? new Response('cannot calculate sort, since it requires more than 102MB of memory',{status:400})
 : Response.json({data:[]});
assert.equal((await get('v3/trace-summaries?'+retryParams)).status,502,'Exhaustion must be explicit, not a partial successful search');
assert.equal(requests.length,128,'Search retries must have a finite shared request budget');
searchReply=null;
// Verify the iterative replacement against the original on bounded cases,
// and against known coverage on a trace too wide for recursive JS traversal.
const patch=JSON.parse(fs.readFileSync(new URL('../../tools/central/jaeger/large-traces.json',import.meta.url)));
const last=(map,span,before)=>{let result;for(const id of span.childSpanIDs){const c=map.get(id);if(c&&(!before||c.endTime<before)&&(!result||c.endTime>result.endTime))result=c;}return result;};
const oldCtx={TBe:last},newCtx={TBe:last};vm.runInNewContext(patch.before,oldCtx);vm.runInNewContext(patch.after,newCtx);
function tree(count){const root={spanID:'root',startTime:1,endTime:count*3+3,childSpanIDs:[]};const m=new Map([['root',root]]);for(let i=0;i<count;i++){const c={spanID:String(i),parentSpanID:'root',startTime:i*3+2,endTime:i*3+3,childSpanIDs:[]};root.childSpanIDs.push(c.spanID);m.set(c.spanID,c);}return m;}
for(const n of [0,1,10,100])assert.equal(JSON.stringify(oldCtx.I8(tree(n),'root',[])),JSON.stringify(newCtx.I8(tree(n),'root',[])));
const sections=newCtx.I8(tree(15000),'root',[]);assert.equal(sections.reduce((n,s)=>n+s.sectionEnd-s.sectionStart,0),45002);
console.log('PASS Jaeger discovery, bounded memory retries, full-trace recovery, boundary deduplication, retry budget, errors/counts, comparison and 15,000-span critical path');

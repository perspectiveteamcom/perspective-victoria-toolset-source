// Run in the synthetic image with the current runner mounted at /app/synthetic.mjs.
import assert from 'node:assert/strict';
import {createServer} from 'node:http';
import {mkdtemp, writeFile, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {spawn} from 'node:child_process';

const telemetry = [];
const basic = 'Basic ' + Buffer.from('fixture:PRIVATE_PASSWORD').toString('base64');
const server = createServer(async (req, res) => {
    if (req.url.startsWith('/v1/')) {
        let body = '';
        for await (const chunk of req) body += chunk;
        telemetry.push(JSON.parse(body));
        res.writeHead(200, {'Content-Type': 'application/json'}).end('{}');
        return;
    }
    if (req.url.startsWith('/denied')) return res.writeHead(403).end('Denied');
    if (req.url.startsWith('/limited')) return res.writeHead(429).end('Too many requests');
    if (req.url.startsWith('/unavailable')) return res.writeHead(503).end('Unavailable');
    if (req.url.startsWith('/protected') && req.headers.authorization !== basic) {
        return res.writeHead(401, {'WWW-Authenticate': 'Basic realm="fixture"'}).end('Protected');
    }
    res.writeHead(200, {'Content-Type': 'text/html'}).end('<!doctype html><p id="ready">Ready</p>');
});
await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
const origin = 'http://127.0.0.1:' + server.address().port;
const directory = await mkdtemp(join(tmpdir(), 'synthetic-test-'));
async function run(auth, journeys) {
    const config = join(directory, 'config.json');
    await writeFile(config, JSON.stringify({origin, collector: origin, service: 'fixture-synthetic', intervalSeconds: 60, journeys}));
    const env = {...process.env};
    delete env.SYNTHETIC_HTTP_USERNAME;
    delete env.SYNTHETIC_HTTP_PASSWORD;
    if (auth) Object.assign(env, {SYNTHETIC_HTTP_USERNAME: 'fixture', SYNTHETIC_HTTP_PASSWORD: 'PRIVATE_PASSWORD'});
    const child = spawn(process.execPath, ['/app/synthetic.mjs', '--config', config, '--once'], {env});
    let output = '';
    child.stdout.on('data', data => output += data);
    child.stderr.on('data', data => output += data);
    const timer = setTimeout(() => child.kill('SIGKILL'), 45000);
    const code = await new Promise((resolve, reject) => { child.on('error', reject); child.on('close', resolve); });
    clearTimeout(timer);
    assert(!output.includes('PRIVATE_'), 'Secret leaked into process output');
    return {code, output};
}
try {
    const journeys = ['protected', 'denied', 'limited', 'unavailable'].map(name => ({name, path: '/'+name+'?token=PRIVATE_QUERY', selectors: ['#ready']}));
    const failed = await run(false, journeys);
    assert.equal(failed.code, 1, failed.output);
    const records = telemetry.flatMap(p => p.resourceLogs?.flatMap(r => r.scopeLogs.flatMap(s => s.logRecords)) || []);
    assert.equal(records.length, 4);
    const metrics = telemetry.flatMap(p => p.resourceMetrics?.flatMap(r => r.scopeMetrics.flatMap(s => s.metrics)) || []);
    const statuses = metrics.filter(m => m.name === 'synthetic.browser.http_status_code');
    for (const [i, status] of [401, 403, 429, 503].entries()) {
        assert(statuses.some(m => m.gauge.dataPoints.some(d => d.asDouble === status &&
            d.attributes.some(a => a.key === 'synthetic.journey' && a.value.stringValue === journeys[i].name))));
        const record = records.find(r => r.body.stringValue.includes('http_'+status));
        assert(record, 'Missing HTTP failure status '+status);
        assert(record.attributes.some(a => a.key === 'url.full' && a.value.stringValue.startsWith(origin)));
        assert(record.attributes.some(a => a.key === 'http.response.status_code' && a.value.stringValue === String(status)));
    }
    assert(!JSON.stringify(telemetry).includes('PRIVATE_'), 'Secret leaked into telemetry');
    telemetry.length = 0;
    const success = await run(true, [journeys[0]]);
    assert.equal(success.code, 0, success.output);
    assert(!telemetry.some(p => p.resourceLogs), 'Successful authenticated check emitted failure logs');
    assert(success.output.includes('"success":true'));
    console.log('PASS synthetic: HTTP 401/403 diagnostics, authenticated browser success, no credentials or query strings in logs');
} finally {
    server.closeAllConnections();
    await new Promise(resolve => server.close(resolve));
    await rm(directory, {recursive: true, force: true});
}

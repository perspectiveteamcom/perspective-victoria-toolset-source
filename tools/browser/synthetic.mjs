import {chromium} from 'playwright';
import {readFile} from 'node:fs/promises';
import {setTimeout as delay} from 'node:timers/promises';
import {lookup} from 'node:dns/promises';
import {parseEnv} from 'node:util';

const args = process.argv.slice(2);
const configIndex = args.indexOf('--config');
const input = JSON.parse(await readFile(configIndex < 0 ? '/app/config.json' : args[configIndex + 1], 'utf8'));
const abort = new AbortController();
for (const signal of ['SIGTERM', 'SIGINT']) process.on(signal, () => abort.abort());

function createJob(config, credentials) {
    const origin = new URL(config.origin);
    if (!['http:', 'https:'].includes(origin.protocol) || origin.username || origin.password || origin.pathname !== '/' || origin.search || origin.hash) throw new Error('Invalid synthetic origin');
    if (!Array.isArray(config.journeys) || !config.journeys.length || config.journeys.length > 10) throw new Error('Expected 1 to 10 journeys');
    if (!Number.isInteger(config.intervalSeconds) || config.intervalSeconds < 60) throw new Error('Minimum interval is 60 seconds');
    const names = new Set();
    for (const journey of config.journeys) {
        if (!/^[a-z][a-z0-9_-]{0,47}$/.test(journey.name) || names.has(journey.name)) throw new Error('Invalid or duplicate journey name');
        names.add(journey.name);
        if (new URL(journey.path, origin).origin !== origin.origin || !journey.selectors?.length) throw new Error('Expected same-origin path and required selectors');
    }
    const username = credentials.SYNTHETIC_HTTP_USERNAME;
    const password = credentials.SYNTHETIC_HTTP_PASSWORD;
    if (Boolean(username) !== Boolean(password)) throw new Error('Set both SYNTHETIC_HTTP_USERNAME and SYNTHETIC_HTTP_PASSWORD');
    // Credentials are scoped to this origin and never stored in the public config.
    const httpCredentials = username ? {username, password, origin: origin.origin} : undefined;
    const lastSuccess = new Map();
    const attribute = (key, value) => ({key, value: {stringValue: String(value)}});
    const resource = {attributes: [attribute('service.name', config.service || 'magento-synthetic')]};
    async function emit(signal, payload) {
        const response = await fetch((config.collector || 'http://collector:4318') + '/v1/' + signal, {
            method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(payload),
            signal: AbortSignal.timeout(3000)
        });
        if (!response.ok) throw new Error('Collector rejected synthetic telemetry');
        const result = await response.json();
        if (Number(result.partialSuccess?.rejectedDataPoints || result.partialSuccess?.rejectedLogRecords || 0)) throw new Error('Collector partially rejected synthetic telemetry');
    }
    async function round(browser) {
        const points = [];
        const logs = [];
        let failed = false;
        for (const journey of config.journeys) {
            if (abort.signal.aborted) break;
            let stage = 'browser';
            let success = false;
            let status;
            let reason;
            let selector;
            const target = new URL(journey.path, origin);
            const started = performance.now();
            let context;
            try {
                context = await browser.newContext({ignoreHTTPSErrors: config.ignoreHTTPSErrors === true, httpCredentials});
                // Synthetic traffic is excluded from RUM and cannot visit third-party sites.
                await context.addInitScript(() => Object.defineProperty(navigator, 'doNotTrack', {value: '1'}));
                await context.route('**/*', route => new URL(route.request().url()).origin === origin.origin ? route.continue() : route.abort());
                const page = await context.newPage();
                page.setDefaultTimeout(10000);
                stage = 'navigation';
                const response = await page.goto(target.href, {waitUntil: 'domcontentloaded', timeout: 30000});
                stage = 'http';
                status = response?.status();
                if (!response || response.status() !== 200 || new URL(page.url()).origin !== origin.origin) throw new Error('Unexpected page response');
                stage = 'selector';
                for (selector of journey.selectors) await page.locator(selector).first().waitFor({state: 'visible'});
                selector = undefined;
                stage = 'input';
                for (const input of journey.inputs || []) await page.locator(input.selector).fill(input.value);
                // No form submissions, cart mutations, purchases, or customer logins.
                success = true;
                stage = 'complete';
            } catch (error) {
                failed = true;
                // Do not export raw Playwright errors: they can include credentials,
                // query strings, response bodies or form values.
                reason = stage === 'http' ? 'http_' + (status || 'no_response')
                    : error?.name === 'TimeoutError' ? stage + '_timeout'
                    : /net::ERR_[A-Z_]+/.exec(String(error?.message))?.[0] || stage + '_failed';
            } finally {
                if (context) await context.close();
            }
            const now = Date.now() / 1000;
            const duration = (performance.now() - started) / 1000;
            if (success) lastSuccess.set(journey.name, now);
            const attrs = [attribute('synthetic.journey', journey.name), attribute('synthetic.verification', config.verification === true)];
            const timestamp = String(BigInt(Date.now()) * 1000000n);
            for (const [name, value, unit] of [
                ['synthetic.browser.success', Number(success), '1'], ['synthetic.browser.duration', duration, 's'],
                ['synthetic.browser.last_run', now, 's'], ['synthetic.browser.last_success', lastSuccess.get(journey.name) || 0, 's'],
                ['synthetic.browser.http_status_code', status ?? 0, '']
            ]) points.push({name, unit, gauge: {dataPoints: [{attributes: attrs, timeUnixNano: timestamp, asDouble: value}]}});
            const url = target.origin + target.pathname;
            if (!success) logs.push({timeUnixNano: timestamp, severityNumber: 17,
                body: {stringValue: 'Synthetic journey failed: ' + reason + ' GET ' + url},
                attributes: [...attrs, attribute('synthetic.failure.stage', stage), attribute('synthetic.failure.reason', reason),
                    attribute('url.full', url), ...(status ? [attribute('http.response.status_code', status)] : []),
                    ...(selector ? [attribute('synthetic.failure.selector', selector.slice(0, 256))] : [])]});
            console.log(JSON.stringify({service: config.service, journey: journey.name, success, stage, url, http_status: status,
                reason, duration_seconds: Number(duration.toFixed(3))}));
        }
        if (points.length) await emit('metrics', {resourceMetrics: [{resource, scopeMetrics: [{scope: {name: 'company.synthetic'}, metrics: points}]}]});
        if (logs.length) await emit('logs', {resourceLogs: [{resource, scopeLogs: [{scope: {name: 'company.synthetic'}, logRecords: logs}]}]});
        return !failed;
    }
    return {config, origin, round, next: 0};
}

const shared = Array.isArray(input.projects);
const definitions = shared ? input.projects : [{config: input}];
const jobs = [];
for (const {config, auth} of definitions) {
    try {
        if (shared && config.connectHost) throw new Error('Shared jobs require normal DNS');
        const credentials = shared ? parseEnv(auth || '') : process.env;
        jobs.push(createJob(config, credentials));
    } catch (error) {
        if (!shared) throw error;
        console.error('Invalid shared synthetic job', config?.service);
        process.exitCode = 2;
    }
}
if (!jobs.length) process.exit(2);

let browser;
try {
    const launchArgs = [];
    if (!shared && input.connectHost) {
        if (!/^[a-zA-Z0-9.-]+$/.test(input.connectHost)) throw new Error('Invalid local connection host');
        const address = await lookup(input.connectHost, {family: 4});
        launchArgs.push('--host-resolver-rules=MAP ' + jobs[0].origin.hostname + ' ' + address.address);
    }
    browser = await chromium.launch({headless: true, args: launchArgs});
    browser.on('disconnected', () => abort.abort());
    do {
        for (const job of jobs) {
            if (abort.signal.aborted) break;
            if (job.next > Date.now()) continue;
            try {
                const success = await job.round(browser);
                if (args.includes('--once') && !success) process.exitCode ||= 1;
            } catch (_) {
                console.error('Synthetic telemetry delivery failed', job.config.service);
                if (args.includes('--once')) process.exitCode = 2;
            }
            job.next = Date.now() + job.config.intervalSeconds * 1000;
        }
        if (args.includes('--once')) break;
        const wait = Math.max(0, Math.min(...jobs.map(job => job.next)) - Date.now());
        try { await delay(wait, undefined, {signal: abort.signal}); } catch (_) { break; }
    } while (!abort.signal.aborted);
} finally {
    await browser?.close();
}

// Real navigation and browser measurements against a local HTTP/HTTPS sink.
// Run in the disposable browser image with --network none. No request routing,
// replaced PerformanceObservers, synthetic lifecycle events or metric values.
import {chromium} from 'playwright';
import {createServer as httpServer} from 'node:http';
import {createServer as httpsServer} from 'node:https';
import {readFile} from 'node:fs/promises';
import {createHash, X509Certificate} from 'node:crypto';
import assert from 'node:assert/strict';

const script = await readFile(process.env.RUM_SCRIPT);
const cert = await readFile(process.env.RUM_CERT_FILE);
const key = await readFile(process.env.RUM_KEY_FILE);
const spki = createHash('sha256').update(new X509Certificate(cert).publicKey.export({type:'spki',format:'der'})).digest('base64');
const results = [];
for (const protocol of ['http', 'https']) {
    const received = [];
    const handler = (req, res) => {
        if (req.url === '/rum.js') {
            res.writeHead(200, {'Content-Type':'application/javascript'}); res.end(script); return;
        }
        if (req.url === '/missing.png') { res.writeHead(404); res.end('missing'); return; }
        if (req.url === '/__observability/rum') {
            let body = '';
            req.on('data', data => { body += data; });
            req.on('end', () => {
                assert(Buffer.byteLength(body) <= 4096);
                received.push(JSON.parse(body));
                res.writeHead(202, {'Content-Length':'0'}); res.end();
            });
            return;
        }
        res.writeHead(200, {'Content-Type':'text/html'});
        res.end('<!doctype html><title>RUM lifecycle</title><h1>Visible content</h1><button id="interact">Interact</button>' +
            '<script src="/rum.js" defer data-observability-config=\'{"page":"product","sampleRate":1,"requireConsent":true}\'></script>');
    };
    const server = protocol === 'https' ? httpsServer({cert,key}, handler) : httpServer(handler);
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    const origin = protocol + '://localhost:' + server.address().port;
    const browser = await chromium.launch({headless:true, args:protocol === 'https'
        ? ['--ignore-certificate-errors-spki-list=' + spki] : []});
    try {
        for (let visit = 0; visit < Number(process.env.RUM_REPETITIONS || 3); visit++) {
            const context = await browser.newContext();
            try {
                const page = await context.newPage();
                const offset = received.length;
                const path = '/visit-' + visit;
                await page.goto(origin + path);
                await page.waitForFunction(() => window.__perspectiveRumLoaded &&
                    performance.getEntriesByName('first-contentful-paint').length);
                assert.equal(received.length, offset, 'Report sent before consent');
                await page.evaluate(() => {
                    window.perspectiveObservabilityConsent = true;
                    window.dispatchEvent(new Event('perspective:observability-consent'));
                });
                await page.waitForFunction(() => window.__perspectiveRumStarted);
                await page.waitForTimeout(800);
                await page.evaluate(() => {
                    const banner = document.createElement('div');
                    banner.style.height = '100px'; banner.textContent = 'Layout change'; document.body.prepend(banner);
                    document.querySelector('#interact').onclick = () => {
                        const end = performance.now() + 100; while (performance.now() < end) {}
                    };
                });
                await page.waitForTimeout(400);
                await page.evaluate(() => {
                    console.error('Lifecycle console error');
                    setTimeout(() => { throw new TypeError('Lifecycle runtime error'); }, 0);
                    Promise.reject(new RangeError('Lifecycle rejection'));
                    const image = new Image(); image.id = 'missing';
                    image.onerror = () => { image.dataset.failed = 'yes'; };
                    image.src = '/missing.png'; document.body.append(image);
                });
                await page.waitForFunction(() => document.querySelector('#missing').dataset.failed === 'yes');
                await page.click('#interact');
                await page.waitForTimeout(700);
                await page.goto('about:blank');
                const deadline = Date.now() + 10000;
                let metrics, errors;
                do {
                    const reports = received.slice(offset);
                    metrics = new Set(reports.flatMap(report => report.metrics.map(metric => metric.name)));
                    errors = new Set(reports.flatMap(report => report.errors.map(error => error.kind)));
                    if (['FCP','LCP','INP','CLS','TTFB'].every(name => metrics.has(name)) &&
                        ['runtime','unhandledrejection','console','resource'].every(kind => errors.has(kind))) break;
                    await new Promise(resolve => setTimeout(resolve, 100));
                } while (Date.now() < deadline);
                assert.deepEqual([...metrics].sort(), ['CLS','FCP','INP','LCP','TTFB'], protocol + ' navigation lost vitals');
                assert(['runtime','unhandledrejection','console','resource'].every(kind => errors.has(kind)), 'Navigation lost errors');
                const reports = received.slice(offset);
                assert.equal(reports.filter(report => report.pageView).length, 1);
                assert.equal(new Set(reports.map(report => report.view)).size, 1);
                assert(reports.every(report => report.path === path));
                results.push({protocol,path,reports:reports.length,metrics:[...metrics].sort(),errors:[...errors].sort()});
            } finally { await context.close(); }
        }
    } finally {
        await browser.close(); server.closeAllConnections();
        await new Promise(resolve => server.close(resolve));
    }
}
console.log(JSON.stringify({status:'passed',script_sha256:createHash('sha256').update(script).digest('hex'),
    browser_metrics_mocked:false,certificate_trust:'only the disposable fixture public key',results}));

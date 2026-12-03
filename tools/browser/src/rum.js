import {onCLS, onFCP, onINP, onLCP, onTTFB} from 'web-vitals';
import {message, pagePath, sourceUrl} from './rum-format';

// No persistent visitor identifier, cookies, query strings, request bodies,
// or DOM contents. Each view ID exists only for this document visit.
let sampled;
function initialize(config) {
    if (window.__perspectiveRumStarted || navigator.doNotTrack === '1' || navigator.globalPrivacyControl === true) return;
    if (config.requireConsent && window.perspectiveObservabilityConsent !== true) {
        window.addEventListener('perspective:observability-consent', () => initialize(config), {once: true});
        return;
    }
    sampled ??= Math.random() < Math.max(0, Math.min(1, Number(config.sampleRate)));
    if (!sampled) return;
    const id = () => [...crypto.getRandomValues(new Uint8Array(16))].map(n => n.toString(16).padStart(2, '0')).join('');
    let view = id();
    let path = pagePath(location.pathname);
    let pageView = true;
    const pending = new Map();
    let errors = [];
    let errorCount = 0;
    let revoked = false;
    let scheduled = false;
    const permitted = () => !revoked && navigator.doNotTrack !== '1' && navigator.globalPrivacyControl !== true
        && (!config.requireConsent || window.perspectiveObservabilityConsent === true);
    const delivery = window.__perspectiveRumDelivery = {sent: 0, failed: 0, lastStatus: null};
    const endpoint = new URL('/__observability/rum', location.origin).href;
    const send = window.fetch.bind(window);
    const allowedErrors = new Set(['TypeError', 'ReferenceError', 'SyntaxError', 'RangeError', 'URIError', 'EvalError']);
    const position = error => {
        if (!(error instanceof Error) || typeof error.stack !== 'string') return {};
        const match = error.stack.match(/(https?:\/\/[^\s)]+):(\d+):(\d+)/);
        return match ? {source: match[1], line: Number(match[2]), column: Number(match[3])} : {};
    };
    const flush = () => {
        scheduled = false;
        if (!permitted()) {
            pending.clear(); errors = []; pageView = false;
            return;
        }
        while (pageView || pending.size || errors.length) {
            // One bounded error per batch keeps reports below the existing 4 KiB limit.
            const payload = {version: 2, page: config.page, path, view, pageView,
                metrics: [...pending.values()], errors: errors.splice(0, 1)};
            pageView = false; pending.clear();
            const body = JSON.stringify(payload);
            if (new TextEncoder().encode(body).length > 4096) { delivery.failed++; continue; }
            try {
                send(endpoint, {method: 'POST', credentials: 'omit', mode: 'same-origin', keepalive: true,
                    headers: {'Content-Type': 'application/json'}, body}).then(response => {
                    delivery.lastStatus = response.status;
                    if (response.status === 202) delivery.sent++; else delivery.failed++;
                }).catch(() => { delivery.failed++; delivery.lastStatus = 0; });
            } catch (_) { delivery.failed++; delivery.lastStatus = 0; }
        }
    };
    const soon = () => {
        if (scheduled) return;
        scheduled = true;
        queueMicrotask(flush);
    };
    const save = metric => {
        if (!permitted() || !Number.isFinite(metric.value) || metric.value < 0) return;
        pending.set(metric.name, {name: metric.name, value: metric.value});
        // Buffered observers may run AFTER visibilitychange/pagehide listeners.
        if (document.visibilityState === 'hidden') soon();
    };
    const saveError = (kind, error = {}) => {
        if (!permitted() || errorCount >= 10) return;
        errorCount++;
        errors.push({kind, type: allowedErrors.has(error.name) ? error.name : 'Error',
            message: message(error.message), source: sourceUrl(error.source || ''),
            line: Number.isSafeInteger(error.line) && error.line > 0 ? Math.min(error.line, 10000000) : 0,
            column: Number.isSafeInteger(error.column) && error.column > 0 ? Math.min(error.column, 10000000) : 0});
        if (document.visibilityState === 'hidden') soon();
    };
    window.addEventListener('perspective:observability-consent', () => {
        if (!permitted()) { revoked = true; pending.clear(); errors = []; pageView = false; }
    });
    window.addEventListener('error', event => {
        if (event instanceof ErrorEvent) {
            saveError('runtime', {name: event.error?.name, message: event.message,
                source: event.filename, line: event.lineno, column: event.colno});
        } else if (event.target instanceof Element) {
            const element = event.target;
            saveError('resource', {message: 'Failed to load ' + element.tagName.toLowerCase(),
                source: element.getAttribute('src') || element.getAttribute('href') || ''});
        }
    }, true);
    window.addEventListener('unhandledrejection', event => saveError('unhandledrejection', {
        name: event.reason?.name, message: typeof event.reason === 'string' ? event.reason : event.reason?.message,
        ...position(event.reason),
    }));
    document.addEventListener('securitypolicyviolation', event => saveError('csp', {
        message: event.disposition + ': ' + event.effectiveDirective, source: event.blockedURI,
        line: event.lineNumber, column: event.columnNumber,
    }));
    // Capture caught errors sent only to console; preserve any existing wrapper.
    try {
        const originalError = console.error;
        console.error = function (...args) {
            try {
                const error = args.find(value => value instanceof Error);
                const text = args.filter(value => typeof value === 'string' || value instanceof Error)
                    .slice(0, 2).map(value => typeof value === 'string' ? value : value.message).join(' ');
                saveError('console', {name: error?.name, message: text, ...position(error)});
            } catch (_) { /* Do not change console behavior. */ }
            return Reflect.apply(originalError, this, args);
        };
    } catch (_) { /* A read-only console must not stop web-vitals collection. */ }
    window.addEventListener('pageshow', event => {
        if (event.persisted && permitted()) {
            view = id(); path = pagePath(location.pathname); pageView = true;
            errorCount = 0; pending.clear(); errors = []; soon();
        }
    });
    onCLS(save); onFCP(save);
    // Event Timing entries can arrive after the hidden-page callback. Report
    // those updates too; default final-only reporting can omit a real INP.
    // URL tables retain the latest measurement per view; graphs count reports.
    onINP(save, {reportAllChanges: true});
    onLCP(save); onTTFB(save);
    document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'hidden') soon(); });
    window.addEventListener('pagehide', soon);
    setInterval(flush, 5000);
    window.__perspectiveRumStarted = true;
    soon();
}
window.__perspectiveRumLoaded = true;
window.__perspectiveRumVersion = 2;
const config = document.currentScript?.dataset.observabilityConfig;
if (config) {
    try { initialize(JSON.parse(config)); } catch (_) { /* Never break the storefront. */ }
}

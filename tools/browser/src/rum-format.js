// Paths are log event fields, never metric labels. Intake repeats sanitization.
export function bounded(value, bytes) {
    let result = '';
    let size = 0;
    for (const char of String(value)) {
        const length = new TextEncoder().encode(char).length;
        if (size + length > bytes) break;
        result += char; size += length;
    }
    return result;
}
export function pagePath(value) {
    let path = String(value).split(/[?#]/, 1)[0];
    try { path = decodeURIComponent(path); } catch (_) { /* Bound malformed escapes. */ }
    path = path.replace(/[\x00-\x20\x7f\\?#]/g, '_')
        .replace(/[A-Z0-9._%+-]+@[A-Z0-9.-]+\.[A-Z]{2,}/gi, '[email]')
        .replace(/\/(token|key|sid|session|password|secret|authorization)\/[^/]+/gi, '/$1/[redacted]')
        .replace(/\/[a-f0-9-]{32,}(?=\/|$)/gi, '/[id]');
    return bounded(path.startsWith('/') && !path.startsWith('//') ? path : '/', 512);
}
export function sourceUrl(value) {
    if (!value) return '';
    try {
        const url = new URL(value, location.origin);
        if (!['http:', 'https:'].includes(url.protocol)) return '';
        return bounded(url.origin + pagePath(url.pathname), 256);
    } catch (_) { return ''; }
}
export function message(value) {
    // Do not serialize objects (request bodies, customer data, DOM).
    if (typeof value !== 'string') return '';
    return bounded(value.replace(/https?:\/\/[^\s"'<>]+/gi, sourceUrl)
        .replace(/\b(Bearer|Basic)\s+[a-z0-9+/_=.-]+/gi, '$1 [redacted]')
        .replace(/[A-Z0-9._%+-]+@[A-Z0-9.-]+\.[A-Z]{2,}/gi, '[email]')
        .replace(/\b(password|authorization|token|secret|cookie)\s*[=:]\s*(?:"[^"]*"|'[^']*'|[^\s,;]+)/gi, '$1=[redacted]')
        .replace(/[\x00-\x1f\x7f]/g, ' '), 256);
}

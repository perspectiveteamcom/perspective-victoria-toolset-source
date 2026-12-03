// Convert Grafana selections into the dedicated viewers' native deep links.
// URLSearchParams and JSON quoting keep project/field values out of query syntax.
export function viewerURL(href) {
  const source = new URL(href);
  const match = source.pathname.match(/^\/(logs|jaeger)\/([A-Za-z0-9_-]+)\/open$/);
  if (!match) throw new Error('Invalid viewer route');
  const [, kind, uid] = match;
  const params = source.searchParams;
  const project = params.get('project');
  const selected = name => {
    const value = params.get(name);
    return value && !['.*', '$__all', 'All'].includes(value) ? value : null;
  };
  const from = Number(params.get('from'));
  const to = Number(params.get('to'));
  const timed = from > 0 && to >= from && Number.isFinite(to);
  if (kind === 'jaeger') {
    const target = new URL(`/jaeger/${uid}/search`, source.origin);
    const service = selected('service') || (project ? `${project}-magento` : null);
    if (service) target.searchParams.set('service', service);
    const tags = {};
    // VictoriaTraces requires the resource_attr prefix for process attributes.
    if (selected('environment')) tags['resource_attr:deployment.environment.name'] = selected('environment');
    if (selected('server') && selected('server') !== 'unassigned') tags['resource_attr:service.instance.id'] = selected('server');
    if (Object.keys(tags).length) target.searchParams.set('tags', JSON.stringify(tags));
    if (timed) {
      target.searchParams.set('start', String(from * 1000));
      target.searchParams.set('end', String(to * 1000));
      target.searchParams.set('lookback', 'custom');
    }
    target.searchParams.set('limit', '20');
    return target;
  }
  let query = project ? `project:${JSON.stringify(project)}` : '*';
  if (selected('environment')) query += ` "deployment.environment.name":=${JSON.stringify(selected('environment'))}`;
  if (params.get('view') === 'browser') {
    query += ` "service.name":${JSON.stringify(`${project}-browser`)} "event.name":=browser.error`;
    if (params.get('path')) query += ` "url.path":~${JSON.stringify(params.get('path'))}`;
  }
  if (params.get('trace')) query += ` trace_id:=${JSON.stringify(params.get('trace'))}`;
  if (selected('server')) {
    query += ' | coalesce("service.instance.id", "host.name") default "unassigned" as log_node';
    query += ` | filter log_node:=${JSON.stringify(selected('server'))}`;
  }
  // The generated issue pipeline computes the same stable identity as the
  // aggregate table. It is a LogsQL query, never executable browser code.
  if (params.get('pipeline')) query += params.get('pipeline');
  if (selected('issue')) query += ` | filter issue_id:=${JSON.stringify(selected('issue'))}`;
  const target = new URL(`/logs/${uid}/select/vmui/`, source.origin);
  // VictoriaLogs uses a hash router; ordinary URL query parameters are ignored.
  const state = new URLSearchParams({query});
  if (timed) {
    state.set('g0.end_input', new Date(to).toISOString());
    state.set('g0.range_input', `${(to - from) / 1000}s`);
    state.set('g0.relative_time', 'none');
  }
  target.hash = '/?' + state;
  return target;
}

if (typeof window !== 'undefined') {
  try { window.location.replace(viewerURL(window.location.href)); }
  catch (error) { document.getElementById('status').textContent = error.message; }
}

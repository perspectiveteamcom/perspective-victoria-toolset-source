<?php
declare(strict_types=1);

// Standalone SDK fixture. It never loads Magento, its configuration or its database.
putenv('OTEL_PHP_AUTOLOAD_ENABLED=false');
putenv('OBSERVABILITY_COMPAT_ENABLED=true');
putenv('OTEL_SDK_DISABLED=false');
putenv('OBSERVABILITY_PROFILING_ENABLED=false');
putenv('OTEL_TRACES_SAMPLER_ARG=1');
putenv('OTEL_SERVICE_NAME=isolated-magento');
putenv('OTEL_RESOURCE_ATTRIBUTES=project=isolated,service.instance.id=test-node');
$vendor = getenv('TELEMETRY_VENDOR');
if (!$vendor) { throw new RuntimeException('Set TELEMETRY_VENDOR to isolated SDK dependencies'); }
$loader = require $vendor . '/autoload.php';
$modules = require __DIR__ . '/module-paths.php';
foreach ($modules as $name => $path) { $loader->addPsr4('Perspective\\' . $name . '\\', $path . '/'); }
function check($ok, $message) { if (!$ok) { throw new RuntimeException($message); } }
class FixtureSender extends Perspective\ObservabilityCompat\Model\HttpSender {
    public array $spans = [];
    public array $signals = [];
    public function post(string $endpoint, string $body): bool {
        if (getenv('COMPAT_WIRE_EXPORT') === 'true' && !parent::post($endpoint, $body)) {
            throw new RuntimeException('Collector rejected test telemetry');
        }
        $data = json_decode($body, true, 512, JSON_THROW_ON_ERROR);
        if (substr($endpoint, -13) === '/api/v2/spans') { $this->spans = array_merge($this->spans, $data); }
        else { $this->signals[] = $data; }
        return true;
    }
}
class StrictTelemetry extends Perspective\ObservabilityCompat\Model\Telemetry {
    public function guard(Closure $callback) { return $callback(); }
}
$sender = new FixtureSender();
$telemetry = new StrictTelemetry($sender, new Perspective\ObservabilityCompat\Model\Signals($sender));
$parent = '00-' . str_repeat('1', 32) . '-' . str_repeat('2', 16) . '-01';
$frame = $telemetry->startRequest(['traceparent' => $parent]);
check($frame->span !== null, 'SDK did not initialize');
$rootContext = $frame->span->getContext();
check($rootContext->getTraceId() === str_repeat('1', 32), 'Remote parent was lost');
$expected = new stdClass();
$result = (new Perspective\ObservabilityCompat\Plugin\Database($telemetry))->aroundQuery(new stdClass(), static function () use ($expected) { return $expected; }, 'SELECT private_value');
check($result === $expected, 'SQL result changed');
$telemetry->log(400, 'sanitized error', new class { public function getName() { return 'fixture'; } });
$telemetry->route(new class {
    public function getFullActionName() { return 'catalog_product_view'; }
    public function getMethod() { return 'GET'; }
});
$response = new class {
    public function getHttpResponseCode() { return 503; }
    public function sendResponse() { return $this; }
};
$telemetry->response($frame, $response, null);
check(!OpenTelemetry\API\Trace\Span::getCurrent()->getContext()->isValid(), 'Request scope leaked after launch');
$telemetry->sent($response, null);
$message = new class($parent) {
    public array $properties;
    public function __construct($parent) { $this->properties = ['topic_name' => 'catalog.changed', 'application_headers' => ['traceparent' => $parent]]; }
    public function getProperties() { return $this->properties; }
};
$original = $message->properties;
(new Perspective\ObservabilityCompat\Plugin\Publisher($telemetry))->aroundEnqueue(new stdClass(), static function ($topic, $message) { return $message; }, 'catalog.changed', $message);
$telemetry->consume($message);
$telemetry->consumed($message, false, null);
check($message->properties === $original, 'Message properties changed');
check(!OpenTelemetry\API\Trace\Span::getCurrent()->getContext()->isValid(), 'Consumer scope leaked');
$telemetry->startCron('cron/default/indexer_update_all_views');
$telemetry->savedSchedule(new class {
    public function getJobCode() { return 'indexer_update_all_views'; }
    public function getStatus() { return 'success'; }
});
check(!OpenTelemetry\API\Trace\Span::getCurrent()->getContext()->isValid(), 'Cron scope leaked');
$telemetry->shutdown();
check(count($sender->spans) === 5, 'Expected five spans; got ' . count($sender->spans));
$spans = array_column($sender->spans, null, 'name');
check($spans['GET catalog_product_view']['kind'] === 'SERVER', 'HTTP span kind wrong');
check($spans['database query']['kind'] === 'CLIENT', 'SQL span kind wrong');
check($spans['publish catalog.changed']['kind'] === 'PRODUCER', 'Producer span kind wrong');
check($spans['consume catalog.changed']['kind'] === 'CONSUMER', 'Consumer span kind wrong');
check($spans['database query']['parentId'] === $rootContext->getSpanId(), 'SQL parent lost');
check($spans['GET catalog_product_view']['parentId'] === str_repeat('2', 16), 'Incoming parent lost at export');
check($spans['GET catalog_product_view']['tags']['http.response.status_code'] === '503', 'Final HTTP status lost');
check(strpos(json_encode($sender->spans), 'private_value') === false, 'SQL text leaked');
$logs = array_values(array_filter($sender->signals, static function ($signal) { return isset($signal['resourceLogs']); }));
$log = $logs[0]['resourceLogs'][0]['scopeLogs'][0]['logRecords'][0];
check($log['traceId'] === $rootContext->getTraceId() && $log['spanId'] === $rootContext->getSpanId(), 'Log correlation lost');
echo 'PASS compat SDK on PHP ' . PHP_VERSION . ": span kinds, hierarchy, response status, queue, cron, log correlation and scope cleanup\n";

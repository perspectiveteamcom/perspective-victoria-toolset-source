<?php
declare(strict_types=1);

use Perspective\ObservabilityCompat\Model\HttpSender;
use Perspective\ObservabilityCompat\Model\Signals;
use Perspective\ObservabilityCompat\Model\Telemetry;

$modules = require __DIR__ . '/module-paths.php';
spl_autoload_register(static function ($name) use ($modules): void {
    foreach ($modules as $module => $path) {
        $prefix = 'Perspective\\' . $module . '\\';
        if (strpos($name, $prefix) === 0) {
            $file = $path . '/' . str_replace('\\', '/', substr($name, strlen($prefix))) . '.php';
            if (is_file($file)) { require $file; }
        }
    }
});
function check($value, string $message): void { if (!$value) { throw new RuntimeException($message); } }
class RecordingSender extends HttpSender {
    public array $sent = [];
    public function post(string $endpoint, string $body): bool {
        $this->sent[] = [$endpoint, json_decode($body, true, 512, JSON_THROW_ON_ERROR)];
        return true;
    }
}
class BrokenTelemetry extends Telemetry {
    public function begin(string $name, int $kind = self::INTERNAL, array $attributes = [], array $headers = []) { throw new RuntimeException('start'); }
    public function complete($frame, ?Throwable $error, ?string $job): void { throw new RuntimeException('end'); }
    public function startRequest(array $headers = []) { throw new RuntimeException('request'); }
    public function response($frame, $response, ?Throwable $error): void { throw new RuntimeException('response'); }
    public function route($request): void { throw new RuntimeException('route'); }
    public function sent($response, ?Throwable $error): void { throw new RuntimeException('send'); }
    public function consume($message): void { throw new RuntimeException('consume'); }
    public function consumed($message, bool $rejected, ?Throwable $error): void { throw new RuntimeException('ack'); }
    public function savedSchedule($schedule): void { throw new RuntimeException('schedule'); }
    public function log($level, $message, $logger): void { throw new RuntimeException('log'); }
    public function closeCron(): void { throw new RuntimeException('cron'); }
    public function closeMessages(): void { throw new RuntimeException('consumer'); }
}
$sender = new RecordingSender();
$broken = new BrokenTelemetry($sender, new Signals($sender));
$methods = ['Http' => ['aroundLaunch'], 'FrontController' => ['aroundDispatch'], 'Response' => ['aroundSendResponse'],
    'Database' => ['aroundQuery'], 'HttpClient' => ['aroundGet', 'aroundPost'], 'Template' => ['aroundFetchView'],
    'Publisher' => ['aroundEnqueue'], 'Queue' => ['aroundAcknowledge', 'aroundReject'],
    'Consumer' => ['aroundProcess'], 'CronRunner' => ['aroundExecute']];
$cases = 0;
foreach ($methods as $name => $entries) {
    $class = 'Perspective\\ObservabilityCompat\\Plugin\\' . $name;
    $plugin = new $class($broken);
    foreach ($entries as $method) {
        foreach ([null, false, 42, 'body', new stdClass()] as $expected) {
            $subject = new stdClass();
            $arguments = [new stdClass(), ['unchanged' => new stdClass()], null];
            $count = 0;
            $result = $plugin->$method($subject, static function (...$received) use (&$count, $arguments, $expected) {
                $count++;
                check($received === $arguments, 'Arguments changed');
                return $expected;
            }, ...$arguments);
            check($result === $expected && $count === 1, $name . ' result/call count changed');
            $original = new LogicException('Business failure');
            $count = 0;
            try {
                $plugin->$method($subject, static function (...$received) use (&$count, $original, $arguments) {
                    $count++;
                    check($received === $arguments, 'Exception-path arguments changed');
                    throw $original;
                }, ...$arguments);
                throw new RuntimeException('Business failure swallowed');
            } catch (LogicException $caught) { check($caught === $original && $count === 1, 'Exception replaced or business retried'); }
            $cases++;
        }
    }
}
$subject = new stdClass(); $result = new stdClass();
check((new Perspective\ObservabilityCompat\Plugin\MessageLock($broken))->afterLock($subject, $result, $subject) === $result, 'Lock result changed');
check((new Perspective\ObservabilityCompat\Plugin\Schedule($broken))->afterSave($subject, $result) === $result, 'Save result changed');
check((new Perspective\ObservabilityCompat\Plugin\Logger($broken))->beforeAddRecord($subject, 400, 'original', ['token' => 'private']) === null, 'Logger arguments replaced');
check(!$sender->sent, 'Failure boundary exported unexpected data');

putenv('OBSERVABILITY_COMPAT_ENABLED=true'); putenv('OTEL_SDK_DISABLED=false');
putenv('OBSERVABILITY_PROFILING_ENABLED=false');
$signals = new Signals($sender);
$telemetry = new Telemetry($sender, $signals);
$response = new class {
    public int $status = 200;
    public function getHttpResponseCode() { return $this->status; }
    public function sendResponse() { return $this; }
};
$frame = $telemetry->startRequest();
$telemetry->route(new class {
    public function getFullActionName() { return 'catalog_product_view'; }
    public function getMethod() { return 'GET'; }
});
$telemetry->response($frame, $response, null);
check(!$sender->sent && !$frame->closed, 'HTTP finalized before sendResponse');
$response->status = 503;
(new Perspective\ObservabilityCompat\Plugin\Response($telemetry))->aroundSendResponse($response, static function () use ($response) { return $response; });
check($frame->closed && $response->status === 503, 'Final response changed or not observed');
$metrics = $sender->sent[0][1]['resourceMetrics'][0]['scopeMetrics'][0]['metrics'];
$point = $metrics[0]['histogram']['dataPoints'][0];
$labels = array_column($point['attributes'], 'value', 'key');
check($labels['http.response.status_code']['intValue'] === '503' && $labels['magento.route']['stringValue'] === 'catalog_product_view', 'HTTP metric lost route/final status');
$telemetry->sent($response, null);
check(count($sender->sent) === 1, 'Response counted twice');

$sender->sent = [];
foreach (['success', 'error'] as $status) {
    $telemetry->startCron('cron/default/catalog_reindex');
    $schedule = new class($status) {
        private string $status;
        public function __construct($status) { $this->status = $status; }
        public function getJobCode() { return 'catalog_reindex'; }
        public function getStatus() { return $this->status; }
    };
    $telemetry->savedSchedule($schedule);
}
check(count($sender->sent) === 2, 'Cron jobs not flushed independently');
$telemetry->startCron('cron/default/interrupted');
$telemetry->closeCron();
check(count($sender->sent) === 3, 'Interrupted cron not closed');
$properties = ['topic_name' => 'catalog.updated', 'application_headers' => ['private' => 'original']];
$message = new class($properties) {
    public array $properties;
    public function __construct($properties) { $this->properties = $properties; }
    public function getProperties() { return $this->properties; }
};
$telemetry->consume($message); $telemetry->consumed($message, false, null);
check($message->properties === $properties, 'Envelope properties mutated');
$telemetry->consume($message); $telemetry->closeMessages();
check(count($sender->sent) === 5, 'Consumer completion/interruption not flushed');

$sender->sent = [];
$signals->record('example', 'sum', 1, ['state' => 'ok']);
$signals->record('example', 'sum', 2, ['state' => 'error']);
$signals->log(400, 'user@example.org password=secret', 'test');
$signals->flush();
$metrics = $sender->sent[0][1]['resourceMetrics'][0]['scopeMetrics'][0]['metrics'];
check(count($metrics) === 1 && count($metrics[0]['sum']['dataPoints']) === 2, 'Metric series not grouped');
$body = $sender->sent[1][1]['resourceLogs'][0]['scopeLogs'][0]['logRecords'][0]['body']['stringValue'];
check(strpos($body, 'user@example.org') === false && strpos($body, 'secret') === false, 'Log redaction failed');
$sender->sent = [];
putenv('OTEL_METRICS_EXPORTER=none');
$signals->record('disabled', 'sum', 1); $signals->flush();
check(!$sender->sent, 'Metric kill switch ignored');
putenv('OTEL_METRICS_EXPORTER');
putenv('OTEL_SDK_DISABLED=true');
check($telemetry->begin('disabled') === null, 'SDK kill switch ignored');
$telemetry->shutdown();
echo 'PASS compat: ' . $cases . " result/exception pairs, response status, cron, queue, grouped metrics, redaction and kill switches\n";

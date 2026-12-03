<?php
declare(strict_types=1);
require '/var/www/html/vendor/autoload.php';

$tracer = \OpenTelemetry\API\Globals::tracerProvider()->getTracer('perspective.verification');
$span = $tracer->spanBuilder('magento verification')->startSpan();
$scope = $span->activate();
$logger = new \Monolog\Logger('observability-verification');
$logger->info('Magento observability verification');
$pdo = new \PDO('sqlite::memory:');
$pdo->query('SELECT 1')->fetchAll();
$traceId = $span->getContext()->getTraceId();
$scope->detach();
$span->end();
\OpenTelemetry\API\Globals::tracerProvider()->forceFlush();
\OpenTelemetry\API\Globals::loggerProvider()->forceFlush();
echo json_encode(['trace_id' => $traceId, 'sampled' => $span->getContext()->isSampled(), 'php' => PHP_VERSION, 'extension' => phpversion('opentelemetry'), 'protobuf' => phpversion('protobuf') ?: 'pure PHP']), PHP_EOL;

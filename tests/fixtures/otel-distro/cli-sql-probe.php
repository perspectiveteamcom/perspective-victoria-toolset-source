<?php
/** Disposable acceptance fixture; never installed in a Magento project. */
use Magento\Framework\App\Bootstrap;
use Magento\Framework\App\ResourceConnection;
use Magento\Framework\App\State;
use OpenTelemetry\API\Globals;
use OpenTelemetry\Context\Context;

require '/app/app/bootstrap.php';

$bootstrap = Bootstrap::create(BP, $_SERVER);
$objects = $bootstrap->getObjectManager();
$objects->get(State::class)->setAreaCode('frontend');
$connection = $objects->get(ResourceConnection::class)->getConnection();
$tracer = Globals::tracerProvider()->getTracer('otel-fork-test-cli');
$traceIds = [];
$fiberTraceIds = [];

for ($request = 0; $request < 2; ++$request) {
    $span = $tracer->spanBuilder('Fixture CLI root')->startSpan();
    $traceIds[] = $span->getContext()->getTraceId();
    $scope = Context::storage()->attach($span->storeInContext(Context::getCurrent()));
    try {
        for ($i = 0; $i < 6007; ++$i) {
            $connection->query('SELECT 900004');
        }
    } finally {
        $scope->detach();
        $span->end();
    }
}

$fibers = [];
foreach ([900005, 900006] as $marker) {
    $fibers[] = new Fiber(static function () use ($connection, $tracer, $marker, &$fiberTraceIds) {
        $span = $tracer->spanBuilder('Fixture Fiber root')->startSpan();
        $fiberTraceIds[] = $span->getContext()->getTraceId();
        $scope = Context::storage()->attach($span->storeInContext(Context::getCurrent()));
        try {
            $connection->query('SELECT ' . $marker);
        } finally {
            $scope->detach();
            $span->end();
        }
    });
}
foreach ($fibers as $fiber) { $fiber->start(); }
foreach ($fibers as $fiber) { $fiber->resume(); }
echo json_encode(['trace_ids' => $traceIds, 'fiber_trace_ids' => $fiberTraceIds], JSON_THROW_ON_ERROR), "\n";

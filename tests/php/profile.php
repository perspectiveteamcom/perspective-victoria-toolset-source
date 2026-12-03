<?php
declare(strict_types=1);
// Run via Warden only. This exercises the profiler, not a business transaction.
if (!extension_loaded('excimer')) {
    throw new RuntimeException('Excimer extension is missing');
}
function observabilityCpuProbe(): void {
    $until = microtime(true) + 1.0;
    while (microtime(true) < $until) {
        hash('sha256', str_repeat('observability-profile-verification', 100));
    }
}
$profiler = new ExcimerProfiler();
$profiler->setEventType(EXCIMER_CPU);
$profiler->setPeriod(0.01);
$profiler->setMaxDepth(128);
$from = microtime(true);
$profiler->start();
observabilityCpuProbe();
$profiler->stop();
$log = $profiler->getLog();
$folded = $log->formatCollapsed();
if ($log->getEventCount() < 10 || !str_contains($folded, 'observabilityCpuProbe')) {
    throw new RuntimeException('CPU sample collection failed');
}
echo json_encode(['from' => $from, 'until' => microtime(true), 'sample_rate' => 100,
    'samples' => $log->getEventCount(), 'folded' => $folded, 'extension' => phpversion('excimer')], JSON_THROW_ON_ERROR), PHP_EOL;

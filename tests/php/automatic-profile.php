<?php
declare(strict_types=1);
// An isolated CPU workload: no Magento writes, transactions or customer data.
require (require __DIR__ . '/module-paths.php')['Observability'] . '/Profiler.php';
putenv('OBSERVABILITY_PROFILING_ENABLED=true');
\Perspective\Observability\Profiler::register();
function observabilityAutomaticCpuProbe(float $seconds): void
{
    $until = microtime(true) + $seconds;
    while (microtime(true) < $until) {
        hash('sha256', 'observability-profile-verification');
    }
}
$start = microtime(true);
observabilityAutomaticCpuProbe(1.0);
if (in_array('--periodic', $argv, true)) {
    // Model a consumer waiting between jobs, keeping the PHP VM interruptible.
    while (microtime(true) < $start + 30) usleep(100000);
    observabilityAutomaticCpuProbe(1.0);
}
echo json_encode(['from'=>$start, 'until'=>microtime(true), 'function'=>'observabilityAutomaticCpuProbe']), "\n";

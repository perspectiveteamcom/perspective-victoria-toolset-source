<?php
declare(strict_types=1);

// External Composer packages or separate checkouts named like Composer package directories.
$moduleRoot = getenv('OBSERVABILITY_MODULES');
if (!$moduleRoot && getenv('MAGENTO_VENDOR')) {
    $moduleRoot = rtrim(getenv('MAGENTO_VENDOR'), '/') . '/perspective';
}
if (!$moduleRoot || !is_dir($moduleRoot)) {
    throw new RuntimeException('Set OBSERVABILITY_MODULES to an external vendor/perspective directory (or set MAGENTO_VENDOR).');
}
return [
    'Observability' => rtrim($moduleRoot, '/') . '/module-observability',
    'ObservabilityCompat' => rtrim($moduleRoot, '/') . '/module-observability-compat',
    'ObservabilityOtel' => rtrim($moduleRoot, '/') . '/module-observability-otel',
];

<?php
declare(strict_types=1);

// Use a Magento vendor directory supplied by the test environment; no Magento boot.
putenv('OTEL_PHP_AUTOLOAD_ENABLED=false');
$vendor = getenv('MAGENTO_VENDOR') ?: '/var/www/html/vendor';
$loader = require $vendor . '/autoload.php';
$module = getenv('OBSERVABILITY_OTEL_MODULE') ?: (require __DIR__ . '/module-paths.php')['ObservabilityOtel'];
$loader->addPsr4('Perspective\\ObservabilityOtel\\', $module, true);
$manifest = json_decode(file_get_contents($module . '/patches/manifest.json'), true, 512, JSON_THROW_ON_ERROR);
foreach ($manifest['files'] as $file => $hash) {
    if (hash_file('sha256', $vendor . '/' . $manifest['package'] . '/' . $file) !== $hash) {
        throw new RuntimeException('Unverified Magento REST instrumentation patch: ' . $file);
    }
}
\OpenTelemetry\SDK\Registry::registerTransportFactory('http', \Perspective\ObservabilityOtel\LocalTransportFactory::class, true);
\Perspective\ObservabilityOtel\Instrumentation::register();

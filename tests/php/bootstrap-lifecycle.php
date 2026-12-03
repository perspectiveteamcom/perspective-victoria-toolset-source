<?php
declare(strict_types=1);

putenv('OTEL_PHP_AUTOLOAD_ENABLED=false');
putenv('OBSERVABILITY_PROFILING_ENABLED=false');
$root = sys_get_temp_dir() . '/observability-bootstrap-' . bin2hex(random_bytes(6));
mkdir($root . '/app/etc', 0700, true);
define('BP', $root);
$vendor = getenv('MAGENTO_VENDOR') ?: '/var/www/html/vendor';
$loader = require $vendor . '/autoload.php';
$loader->addPsr4('Perspective\\ObservabilityOtel\\', (require __DIR__ . '/module-paths.php')['ObservabilityOtel'], true);
$loader->addPsr4('Perspective\\Observability\\', (require __DIR__ . '/module-paths.php')['Observability'], true);
$registered = new ReflectionProperty(\Perspective\ObservabilityOtel\Bootstrap::class, 'registered');
try {
    // Use BP rather than the physical module location, as in symlinked releases.
    $config = $root . '/app/etc/config.php';
    file_put_contents($config, '<?php return ["modules"=>["Perspective_ObservabilityOtel"=>0]];');
    putenv('OTEL_PHP_AUTOLOAD_ENABLED=true');
    \Perspective\ObservabilityOtel\Bootstrap::register();
    if ($registered->getValue()) { throw new RuntimeException('Disabled module initialized'); }
    file_put_contents($config, '<?php return ["modules"=>["Perspective_ObservabilityOtel"=>1]];');
    putenv('OTEL_SDK_DISABLED=true');
    \Perspective\ObservabilityOtel\Bootstrap::register();
    if ($registered->getValue()) { throw new RuntimeException('SDK kill switch ignored'); }
    putenv('OTEL_SDK_DISABLED=false');
    \Perspective\ObservabilityOtel\Bootstrap::register();
    if (!$registered->getValue()) { throw new RuntimeException('Enabled module did not initialize through BP'); }
    $factory = \OpenTelemetry\SDK\Registry::transportFactory('http/protobuf');
    if (!$factory instanceof \Perspective\ObservabilityOtel\LocalTransportFactory) {
        throw new RuntimeException('Bounded local transport not registered');
    }
    $exporterFactory = \OpenTelemetry\SDK\Registry::spanExporterFactory('otlp');
    if (!$exporterFactory instanceof \Perspective\ObservabilityOtel\SqlSpanExporterFactory
        || !$exporterFactory->create() instanceof \Perspective\ObservabilityOtel\SqlSpanExporter) {
        throw new RuntimeException('SQL-normalizing OTLP exporter not registered');
    }
    \Perspective\ObservabilityOtel\Bootstrap::register();
    echo "PASS optional bootstrap: module state, SDK kill switch, release root and bounded transport\n";
} finally {
    unlink($root . '/app/etc/config.php');
    rmdir($root . '/app/etc');
    rmdir($root . '/app');
    rmdir($root);
}

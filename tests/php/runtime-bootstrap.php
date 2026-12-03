<?php
declare(strict_types=1);

// Provider-independent startup; all optional extension functions are test doubles.
namespace Perspective\Observability {
    function extension_loaded($name) { return true; }
    function register_shutdown_function($callback) {}
}
namespace {
    final class ExcimerProfiler {
        public static $starts = 0;
        public function setEventType($value) {}
        public function setPeriod($value) {}
        public function setMaxDepth($value) {}
        public function setFlushCallback($callback, $count) {}
        public function start() { self::$starts++; }
        public function stop() {}
    }
    final class ExcimerTimer {
        public function setPeriod($value) {}
        public function setCallback($callback) {}
        public function start() {}
        public function stop() {}
    }
    function check($ok, $message) { if (!$ok) { throw new RuntimeException($message); } }
    define('EXCIMER_CPU', 1);
    $root = sys_get_temp_dir() . '/observability-runtime-' . bin2hex(random_bytes(8));
    mkdir($root . '/app/etc', 0700, true);
    define('BP', $root);
    $config = $root . '/app/etc/config.php';
    try {
        $module = (require __DIR__ . '/module-paths.php')['Observability'];
        require $module . '/Runtime.php';
        putenv('OTEL_PHP_AUTOLOAD_ENABLED=false');
        putenv('OTEL_SDK_DISABLED=true');
        putenv('OBSERVABILITY_COMPAT_ENABLED=false');
        putenv('OBSERVABILITY_PROFILING_ENABLED=false');
        \Perspective\Observability\Runtime::register();
        check(!class_exists(\Perspective\Observability\Profiler::class, false), 'Disabled profiler loaded runtime code');
        putenv('OBSERVABILITY_PROFILING_ENABLED=true');
        file_put_contents($config, '<?php return ["modules"=>["Perspective_Observability"=>0]];');
        \Perspective\Observability\Runtime::register();
        check(ExcimerProfiler::$starts === 0, 'Disabled Magento module started profiler');
        file_put_contents($config, '<?php throw new RuntimeException("broken config");');
        \Perspective\Observability\Runtime::register();
        check(ExcimerProfiler::$starts === 0, 'Configuration error started profiler');
        file_put_contents($config, '<?php return ["modules"=>["Perspective_Observability"=>1]];');
        \Perspective\Observability\Runtime::register();
        \Perspective\Observability\Runtime::register();
        // Old adapters still call this on installations using an earlier release.
        \Perspective\Observability\Profiler::register();
        check(ExcimerProfiler::$starts === 1, 'Profiling missing or started twice without Otel');
        check(!class_exists('OpenTelemetry\\API\\Globals', false), 'Base runtime loaded a tracing SDK');
        echo "PASS base runtime: disabled/config failure/one profiler without a tracing SDK\n";
    } finally {
        if (is_file($config)) { unlink($config); }
        rmdir($root . '/app/etc'); rmdir($root . '/app'); rmdir($root);
    }
}

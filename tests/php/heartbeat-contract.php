<?php
declare(strict_types=1);

namespace Magento\Framework\App {
    class ResourceConnection {
        public $queries = [];
        public $fail = false;
        public function getConnection() { return $this; }
        public function getTableName($name) { return 'store_' . $name; }
        public function quoteIdentifier($name) { return '`' . $name . '`'; }
        public function fetchPairs($sql) {
            $this->queries[] = $sql;
            if ($this->fail) { throw new \RuntimeException('Database unavailable'); }
            return ['success'=>17, 'error'=>2];
        }
    }
}
namespace OpenTelemetry\API {
    class Globals { public static function meterProvider() { return $GLOBALS['meter']; } }
}
namespace Perspective\ObservabilityOtel\Cron {
    function class_exists($name) {
        if (!empty($GLOBALS['autoload_failure'])) { throw new \RuntimeException('Broken optional dependency'); }
        return \class_exists($name);
    }
    function error_log($message) { throw new \RuntimeException('Application error handler failed'); }
}
namespace {
    function check($condition, $message) { if (!$condition) { throw new \RuntimeException($message); } }
    class TestMeter {
        public $values = [];
        public $flushes = 0;
        public function getMeter(...$args) { return $this; }
        public function createGauge($name, ...$args) { return new class($this, $name) {
            public function __construct(public $meter, public $name) {}
            public function record($value, $labels = []) { $this->meter->values[$this->name][$labels['status'] ?? ''] = $value; }
        }; }
        public function forceFlush() { $this->flushes++; }
    }
    require (require __DIR__ . '/module-paths.php')['ObservabilityOtel'] . '/Cron/Heartbeat.php';
    $GLOBALS['meter'] = new TestMeter();
    $resource = new \Magento\Framework\App\ResourceConnection();
    $heartbeat = new \Perspective\ObservabilityOtel\Cron\Heartbeat($resource);
    putenv('OTEL_PHP_AUTOLOAD_ENABLED=true');
    putenv('OTEL_SDK_DISABLED=false');
    $heartbeat->execute();
    check(count($resource->queries) === 1, 'Heartbeat issued unexpected DB queries');
    check(strpos($resource->queries[0], 'SELECT status,COUNT(*) FROM `store_cron_schedule`') === 0, 'Heartbeat must use read-only aggregation and table prefix');
    check($GLOBALS['meter']->values['magento.cron.jobs'] === ['pending'=>0, 'running'=>0, 'success'=>17, 'missed'=>0, 'error'=>2], 'Cron statuses were not measured');
    check(abs($GLOBALS['meter']->values['magento.cron.heartbeat'][''] - time()) <= 1, 'Heartbeat timestamp missing');
    check($GLOBALS['meter']->flushes === 1, 'Completed heartbeat not exported');
    putenv('OTEL_SDK_DISABLED=true');
    $heartbeat->execute();
    check(count($resource->queries) === 1, 'Disabled telemetry touched the database');
    putenv('OTEL_SDK_DISABLED=false');
    putenv('OTEL_PHP_AUTOLOAD_ENABLED=false');
    $heartbeat->execute();
    check(count($resource->queries) === 1, 'Disabled autoload touched the database');
    putenv('OTEL_PHP_AUTOLOAD_ENABLED=true');
    $resource->fail = true;
    $heartbeat->execute();
    check(count($resource->queries) === 2 && $GLOBALS['meter']->flushes === 1, 'Failed DB query continued export');
    $GLOBALS['autoload_failure'] = true;
    $heartbeat->execute();
    check(count($resource->queries) === 2, 'Dependency failure reached database');
    echo 'PASS heartbeat: prefixed read-only query, bounded statuses, kill switches and DB/autoload/logging failure isolation', PHP_EOL;
}

<?php
// Standalone hook probe: no Magento installation or services are modified.
namespace Magento\Framework\DB\Adapter\Pdo {
    class Mysql
    {
        public function query($sql) {
            if ($sql === 'FAIL') {
                throw new \RuntimeException('fixture-query-failure');
            }
            return new \FixtureThrowingStatement();
        }
    }
}
namespace {
    class FixtureThrowingStatement
    {
        public function rowCount() { throw new \RuntimeException('fixture-rowcount-failure'); }
    }
    require '/app/vendor/autoload.php';
    \Mumzworld\OpenTelemetry\Instrumentation\Database\SqlInstrumentation::register();
    $result = (new \Magento\Framework\DB\Adapter\Pdo\Mysql())->query('SELECT 1');
    echo get_class($result), "\n";
    try {
        (new \Magento\Framework\DB\Adapter\Pdo\Mysql())->query('FAIL');
        throw new \LogicException('Expected query to fail');
    } catch (\RuntimeException $exception) {
        echo $exception->getMessage(), "\n";
    }
}

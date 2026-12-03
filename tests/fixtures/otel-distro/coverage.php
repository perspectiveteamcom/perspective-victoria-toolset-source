<?php
declare(strict_types=1);

// Disposable test application only. No tracing APIs, hooks, annotations or SDK.
namespace CoverageFixture;

final class CustomService
{
    public function shortCall(): int { return 42; }

    public function calculate(): string
    {
        $until = microtime(true) + 0.15;
        $value = 'fixture';
        do {
            $value = hash('sha256', $value);
        } while (microtime(true) < $until);
        return $value;
    }

    public function database(): int
    {
        $db = new \PDO('mysql:host=db;dbname=magento', 'magento', 'fixture-db');
        $db->query('SELECT SLEEP(0.1)')->fetchColumn();
        return (int) $db->query('SELECT 42')->fetchColumn();
    }

    public function cache(): string
    {
        $redis = new \Redis();
        $redis->connect('redis', 6379, 1.0);
        $redis->set('coverage-fixture', 'ok');
        $value = $redis->get('coverage-fixture');
        $redis->close();
        return $value;
    }
}

final class CustomBlock
{
    public function render(): array
    {
        $service = new CustomService();
        return [
            'short' => $service->shortCall(),
            'compute' => strlen($service->calculate()),
            'sql' => $service->database(),
            'redis' => $service->cache(),
        ];
    }
}

function request(): array { return (new CustomBlock())->render(); }
header('Content-Type: application/json');
echo json_encode(request());

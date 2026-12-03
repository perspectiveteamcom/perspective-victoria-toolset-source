<?php
namespace Fixture\RouterProbe\Queue;

/** Disposable fixture only; it does not add tracing instrumentation. */
class Probe
{
    public function __construct(private \Magento\Framework\App\ResourceConnection $resource) {}

    public function process(string $message): void
    {
        $marker = match ($message) { 'first' => 900011, 'second' => 900012 };
        $connection = $this->resource->getConnection();
        for ($i = 0; $i < 2055; ++$i) {
            $connection->query('SELECT ' . $marker);
        }
        file_put_contents(BP . '/var/otel-queue-fixture.jsonl', json_encode([
            'message' => $message, 'pid' => getmypid(),
        ], JSON_THROW_ON_ERROR) . "\n", FILE_APPEND | LOCK_EX);
        if ($message === 'first' && getenv('OTEL_FIXTURE_FAIL_FIRST') === 'connection') {
            throw new \Magento\Framework\MessageQueue\ConnectionLostException('Synthetic queue connection loss');
        }
        if ($message === 'first' && getenv('OTEL_FIXTURE_FAIL_FIRST') === '1') {
            throw new \RuntimeException('Synthetic queue fixture failure');
        }
    }
}

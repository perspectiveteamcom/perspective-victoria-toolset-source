<?php
namespace Fixture\RouterProbe\Cron;

/** Disposable Magento cron fixture; contains no instrumentation. */
class Probe
{
    public function __construct(private \Magento\Framework\App\ResourceConnection $resource) {}
    public function execute(): void
    {
        $this->resource->getConnection()->query('SELECT 900030');
        file_put_contents(BP . '/var/otel-cron-fixture.txt', 'completed');
    }
}

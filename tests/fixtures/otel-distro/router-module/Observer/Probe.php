<?php
namespace Fixture\RouterProbe\Observer;

/** Disposable custom observer; it does not implement tracing. */
class Probe implements \Magento\Framework\Event\ObserverInterface
{
    public function __construct(private \Magento\Framework\App\ResourceConnection $resource) {}

    public function execute(\Magento\Framework\Event\Observer $observer)
    {
        $action = $observer->getEvent()->getControllerAction();
        if ($action && $action->getRequest()->getParam('otel_fixture_observer')) {
            $this->resource->getConnection()->query('SELECT 900040');
            $this->resource->getConnection()->query('SELECT ' . str_repeat('1 AS repeated_field, ', 180) . '1 AS final_query_marker');
        }
    }
}

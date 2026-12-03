<?php
namespace Fixture\RouterProbe\Controller\Queue;

/** Disposable fixture only; it does not add tracing instrumentation. */
class Publish implements \Magento\Framework\App\Action\HttpGetActionInterface
{
    public function __construct(
        private \Magento\Framework\MessageQueue\PublisherInterface $publisher,
        private \Magento\Framework\Controller\Result\JsonFactory $results
    ) {}

    public function execute()
    {
        $this->publisher->publish('fixture.otel.message', 'first');
        $this->publisher->publish('fixture.otel.message', 'second');
        return $this->results->create()->setData(['published' => 2]);
    }
}

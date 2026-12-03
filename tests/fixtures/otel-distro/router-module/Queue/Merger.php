<?php
namespace Fixture\RouterProbe\Queue;

/** Fixture-only identity merger; each batch contains one message. */
class Merger implements \Magento\Framework\MessageQueue\MergerInterface
{
    public function merge(array $messages)
    {
        return $messages;
    }
}

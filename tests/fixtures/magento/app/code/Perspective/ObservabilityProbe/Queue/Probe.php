<?php
declare(strict_types=1);
namespace Perspective\ObservabilityProbe\Queue;

final class Probe
{
    public function __construct(private \Psr\Log\LoggerInterface $logger) {}
    public function process(string $message): void
    {
        if (!preg_match('/^observability-[a-f0-9]{32}$/', $message)) {
            throw new \InvalidArgumentException('Invalid observability probe');
        }
        $this->logger->info('Queue observability verification ' . $message);
    }
}

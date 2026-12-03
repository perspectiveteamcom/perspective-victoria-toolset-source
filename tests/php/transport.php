<?php
declare(strict_types=1);
require __DIR__ . '/bootstrap.php';

use Perspective\ObservabilityOtel\LocalTransport;
use Perspective\ObservabilityOtel\LocalTransportFactory;
use OpenTelemetry\SDK\Common\Export\TransportInterface;
use OpenTelemetry\SDK\Common\Future\CancellationInterface;
use OpenTelemetry\SDK\Common\Future\ErrorFuture;
use OpenTelemetry\SDK\Common\Future\CompletedFuture;
use OpenTelemetry\SDK\Common\Future\FutureInterface;

assert(\OpenTelemetry\SDK\Registry::transportFactory('http/protobuf') instanceof LocalTransportFactory);
$fake = new class implements TransportInterface {
    public int $calls = 0;
    public bool $available = false;
    public bool $throwSynchronously = false;
    public function contentType(): string { return 'application/x-protobuf'; }
    public function send(string $payload, ?CancellationInterface $cancellation = null): FutureInterface {
        $this->calls++;
        if ($this->throwSynchronously) { throw new RuntimeException('synchronous transport failure'); }
        if ($this->available) { return new CompletedFuture('ok'); }
        return new ErrorFuture(new RuntimeException('simulated connection failure'));
    }
    public function shutdown(?CancellationInterface $cancellation = null): bool { return true; }
    public function forceFlush(?CancellationInterface $cancellation = null): bool { return true; }
};
// Separate exporter objects share the circuit for one endpoint origin.
$trace = new LocalTransport($fake, 'http://verification.invalid:4318');
$logs = new LocalTransport($fake, 'http://verification.invalid:4318');
foreach ([$trace, $logs, $trace] as $transport) {
    try {
        $transport->send('test')->await();
        throw new LogicException('Expected a failed export');
    } catch (RuntimeException $error) {}
}
if ($fake->calls !== 1) {
    throw new RuntimeException('Repeated calls escaped the cross-signal circuit');
}
$fake->available = true;
$other = new LocalTransport($fake, 'http://other-collector.invalid:4318');
if ($other->send('test')->await() !== 'ok' || $fake->calls !== 2) {
    throw new RuntimeException('A different Collector should have its own circuit');
}
$sync = clone $fake;
$sync->calls = 0;
$sync->throwSynchronously = true;
$transport = new LocalTransport($sync, 'http://synchronous.invalid:4318');
for ($attempt = 0; $attempt < 2; $attempt++) {
    $future = $transport->send('test');
    try {
        $future->await();
        throw new LogicException('Expected transport failure');
    } catch (RuntimeException $error) {}
}
if ($sync->calls !== 1) { throw new RuntimeException('Synchronous failures bypassed the circuit'); }
usleep(5100000);
if ($trace->send('test')->await() !== 'ok' || $fake->calls !== 3) {
    throw new RuntimeException('Long-lived process did not recover after circuit cooldown');
}
echo "PASS local transport registration, synchronous/asynchronous failures, shared circuit, endpoint isolation, and recovery\n";

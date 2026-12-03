<?php
declare(strict_types=1);
require '/var/www/html/app/bootstrap.php';
$bootstrap = \Magento\Framework\App\Bootstrap::create(BP, $_SERVER);
$om = $bootstrap->getObjectManager();
$om->get(\Magento\Framework\App\State::class)->setAreaCode('crontab');
// Declare only our dedicated diagnostic exchange/queue; leave business topology alone.
$channel = $om->get(\Magento\Framework\Amqp\Config::class)->getChannel();
$channel->exchange_declare('perspective.observability', 'topic', false, true, false);
$channel->queue_declare('perspective.observability.verify', false, true, false, false);
$channel->queue_bind('perspective.observability.verify', 'perspective.observability', 'perspective.observability.ping');
$span = \OpenTelemetry\API\Globals::tracerProvider()->getTracer('perspective.verification')->spanBuilder('observability queue verification')->startSpan();
$scope = $span->activate();
$id = $span->getContext()->getTraceId();
$om->get(\Magento\Framework\MessageQueue\PublisherInterface::class)->publish('perspective.observability.ping', 'observability-' . $id);
$scope->detach();
$span->end();
\OpenTelemetry\API\Globals::tracerProvider()->forceFlush();
echo json_encode(['trace_id' => $id]), PHP_EOL;

<?php
declare(strict_types=1);
namespace Magento\Framework\Component {
    class ComponentRegistrar { const MODULE='module'; public static function register(...$args): void {} }
}
namespace Magento\Framework\Event {
    class Manager { public function dispatch($name, $data=[]) { return $data; } }
    interface InvokerInterface { public function dispatch($config,$observer); }
    class Invoker implements InvokerInterface { public function dispatch($config,$observer) { return $observer; } }
}
namespace Magento\Framework\Event\Manager {
    class Interceptor extends \Magento\Framework\Event\Manager { public function dispatch($name,$data=[]) { return parent::dispatch($name,$data); } }
    class Proxy extends Interceptor { public function dispatch($name,$data=[]) { return parent::dispatch($name,$data); } }
}
namespace Magento\Framework\View\Element {
    class Template { public function fetchView($path) { return 'original HTML'; } }
}
namespace Magento\Framework\View\Element\Template {
    class Interceptor extends \Magento\Framework\View\Element\Template { public function fetchView($path) { return parent::fetchView($path); } }
}
namespace {
    putenv('OTEL_PHP_AUTOLOAD_ENABLED=false');
    $loader=require getenv('TELEMETRY_VENDOR').'/autoload.php';
    $exporter=new \OpenTelemetry\SDK\Trace\SpanExporter\InMemoryExporter();
    $provider=\OpenTelemetry\SDK\Trace\TracerProvider::builder()->addSpanProcessor(new \OpenTelemetry\SDK\Trace\SpanProcessor\SimpleSpanProcessor($exporter))->build();
    $globals=\OpenTelemetry\SDK\Sdk::builder()->setTracerProvider($provider)->setAutoShutdown(false)->buildAndRegisterGlobal();
    $root=$provider->getTracer('verification')->spanBuilder('request')->startSpan();$scope=$root->activate();
    $payload=new \stdClass();
    if((new \Magento\Framework\Event\Manager\Proxy())->dispatch('view_block_abstract_to_html_before',$payload)!==$payload)throw new \RuntimeException('Event result changed');
    if((new \Magento\Framework\Event\Invoker())->dispatch(['name'=>'observer_name'],$payload)!==$payload)throw new \RuntimeException('Observer result changed');
    if((new \Magento\Framework\View\Element\Template\Interceptor())->fetchView('/test/template.phtml')!=='original HTML')throw new \RuntimeException('Template result changed');
    if(\OpenTelemetry\API\Trace\Span::getCurrent()->getContext()->getSpanId()!==$root->getContext()->getSpanId())throw new \RuntimeException('Detail hooks leaked or detached request scope');
    $scope->detach();$root->end();$provider->forceFlush();
    $names=array_map(fn($s)=>$s->getName(),$exporter->getSpans());
    $enabled=filter_var(getenv('OBSERVABILITY_TRACE_EVENTS'),FILTER_VALIDATE_BOOLEAN);
    if(count($names)!==($enabled?4:1))throw new \RuntimeException('Unexpected detail span count: '.json_encode($names));
    $globals->detach();$provider->shutdown();
    echo 'PASS optional Magento details and single span through Proxy/Interceptor/implementation, enabled=',(int)$enabled,PHP_EOL;
}
